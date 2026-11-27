// Package store is the PostgreSQL data access layer: hand-written SQL with pgx.
//
// PostgreSQL is the source of truth for crawl state (D-5). Writes are
// idempotent so that at-least-once job delivery never creates duplicate or
// incorrect versions (D-23, D-25).
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
)

// Crawl URL states. Allowed transitions:
//
//	pending -> queued -> done | failed
//	pending -> done | failed            (a worker may finish a row before it is marked queued)
//	queued  -> queued                   (the dispatcher refreshes or re-enqueues a stale row)
//
// done and failed are terminal: nothing in the crawler moves a row out of
// them. Admin retry of failed rows arrives with the dead-letter queue in
// Milestone 4, as its own guarded failed -> pending transition (D-31).
const (
	StatePending = "pending"
	StateQueued  = "queued"
	StateDone    = "done"
	StateFailed  = "failed"
)

// ErrNotFound is returned when a requested row does not exist.
var ErrNotFound = errors.New("not found")

// Store runs queries against PostgreSQL.
type Store struct {
	pool *pgxpool.Pool
}

// New returns a Store that uses pool.
func New(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// Crawl modes (D-48). Incremental crawls send conditional requests
// (Milestone 3, Checkpoint C); until then both modes fetch unconditionally.
const (
	ModeFull        = "full"
	ModeIncremental = "incremental"
)

// CrawlOptions are a crawl run's mode and limits (T2-9, T2-10).
type CrawlOptions struct {
	Mode     string
	MaxPages int // most crawl URLs in the run, seeds included
	MaxDepth int // deepest link level followed; seeds are depth 0
}

// SeedOnly crawls exactly the given URLs and follows no links.
func SeedOnly(urls int) CrawlOptions {
	return CrawlOptions{Mode: ModeFull, MaxPages: max(urls, 1), MaxDepth: 0}
}

// Validate checks the options for a crawl with the given number of seeds.
func (o CrawlOptions) Validate(seeds int) error {
	if o.Mode != ModeFull && o.Mode != ModeIncremental {
		return fmt.Errorf("mode %q must be %q or %q", o.Mode, ModeFull, ModeIncremental)
	}
	if o.MaxPages < seeds {
		return fmt.Errorf("max pages %d is less than the %d seed URL(s)", o.MaxPages, seeds)
	}
	if o.MaxDepth < 0 {
		return fmt.Errorf("max depth %d must not be negative", o.MaxDepth)
	}
	return nil
}

// CreateCrawl starts a crawl run for site with one seed URL and no link
// following, and returns the IDs of the crawl and of its crawl URL. url must
// already be normalized.
func (s *Store) CreateCrawl(ctx context.Context, site, url string) (crawlID, crawlURLID int64, err error) {
	crawlID, ids, err := s.CreateCrawlWithURLs(ctx, site, []string{url}, SeedOnly(1))
	if err != nil {
		return 0, 0, err
	}
	return crawlID, ids[0], nil
}

// CreateCrawlWithURLs starts a crawl run for site with one or more seed URLs
// and returns the crawl ID and the crawl URL IDs in input order. The crawl and
// all its URLs are inserted in one transaction, so the dispatcher can never
// see (or finish) a partially submitted crawl. URLs must already be
// normalized, belong to site, and be distinct.
func (s *Store) CreateCrawlWithURLs(ctx context.Context, site string, urls []string, opts CrawlOptions) (crawlID int64, ids []int64, err error) {
	if len(urls) == 0 {
		return 0, nil, errors.New("a crawl needs at least one URL")
	}
	if err := opts.Validate(len(urls)); err != nil {
		return 0, nil, err
	}
	seen := make(map[string]bool, len(urls))
	for _, u := range urls {
		if seen[u] {
			return 0, nil, fmt.Errorf("duplicate URL %q", u)
		}
		seen[u] = true
	}

	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx,
			`INSERT INTO crawls (site, mode, max_pages, max_depth) VALUES ($1, $2, $3, $4) RETURNING id`,
			site, opts.Mode, opts.MaxPages, opts.MaxDepth,
		).Scan(&crawlID); err != nil {
			return fmt.Errorf("inserting crawl: %w", err)
		}
		ids = make([]int64, len(urls))
		for i, u := range urls {
			if err := tx.QueryRow(ctx,
				`INSERT INTO crawl_urls (crawl_id, url) VALUES ($1, $2) RETURNING id`, crawlID, u,
			).Scan(&ids[i]); err != nil {
				return fmt.Errorf("inserting crawl URL %q: %w", u, err)
			}
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return crawlID, ids, nil
}

// ClaimPending moves up to limit pending crawl URLs to queued and returns
// their IDs in ascending order (D-24). The claim is a single statement with
// FOR UPDATE SKIP LOCKED, so concurrent dispatchers never claim the same row
// and a batch never exceeds limit.
// The caller enqueues a task for each claimed row after this returns.
func (s *Store) ClaimPending(ctx context.Context, limit int) ([]int64, error) {
	// The MATERIALIZED CTE runs the locking SELECT exactly once; a plain
	// "id IN (SELECT ... LIMIT n)" may be re-evaluated and claim more than n rows.
	rows, err := s.pool.Query(ctx, `
		WITH claimed AS MATERIALIZED (
			SELECT id FROM crawl_urls WHERE state = 'pending'
			ORDER BY id LIMIT $1
			FOR UPDATE SKIP LOCKED)
		UPDATE crawl_urls cu SET state = 'queued', enqueued_at = now(), updated_at = now()
		FROM claimed WHERE cu.id = claimed.id
		RETURNING cu.id`, limit)
	if err != nil {
		return nil, fmt.Errorf("claiming pending crawl URLs: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, fmt.Errorf("claiming pending crawl URLs: %w", err)
	}
	slices.Sort(ids)
	return ids, nil
}

// StaleQueued returns up to limit crawl URLs that have been queued for longer
// than olderThan, oldest first. Their tasks are checked in the queue by the
// dispatcher's reconciliation.
func (s *Store) StaleQueued(ctx context.Context, olderThan time.Duration, limit int) ([]int64, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id FROM crawl_urls
		WHERE state = 'queued' AND enqueued_at < now() - ($1 * interval '1 millisecond')
		ORDER BY enqueued_at, id LIMIT $2`, olderThan.Milliseconds(), limit)
	if err != nil {
		return nil, fmt.Errorf("listing stale queued crawl URLs: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, fmt.Errorf("listing stale queued crawl URLs: %w", err)
	}
	return ids, nil
}

// RefreshQueued resets enqueued_at of a queued crawl URL whose task exists or
// was just re-enqueued. It returns false, changing nothing, if the row is no
// longer queued (for example a worker completed it meanwhile).
func (s *Store) RefreshQueued(ctx context.Context, id int64) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE crawl_urls SET enqueued_at = now(), updated_at = now()
		WHERE id = $1 AND state = 'queued'`, id)
	if err != nil {
		return false, fmt.Errorf("refreshing crawl URL %d: %w", id, err)
	}
	return tag.RowsAffected() == 1, nil
}

// FailQueued marks a queued crawl URL failed without storing a fetch, for a
// task the queue archived (D-24). It returns false, changing nothing, unless
// the row is still queued.
func (s *Store) FailQueued(ctx context.Context, id int64, reason string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE crawl_urls SET state = 'failed', last_error = $2, updated_at = now()
		WHERE id = $1 AND state = 'queued'`, id, reason)
	if err != nil {
		return false, fmt.Errorf("failing queued crawl URL %d: %w", id, err)
	}
	return tag.RowsAffected() == 1, nil
}

// FinishCrawls marks running crawls finished once none of their URLs is
// pending or queued, and returns how many it marked. A crawl is never
// finished before all its URLs exist: seeds are created with the crawl in
// one transaction (D-41), and discovered URLs in the transaction that
// completes their parent (D-42), so until then the parent itself is still
// queued in any snapshot this statement can see.
func (s *Store) FinishCrawls(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE crawls c SET status = 'finished'
		WHERE c.status = 'running' AND NOT EXISTS (
			SELECT 1 FROM crawl_urls cu
			WHERE cu.crawl_id = c.id AND cu.state IN ('pending', 'queued'))`)
	if err != nil {
		return 0, fmt.Errorf("finishing crawls: %w", err)
	}
	return tag.RowsAffected(), nil
}

// CrawlSummary is a crawl run's status and how many of its URLs are in each state.
type CrawlSummary struct {
	ID        int64
	Site      string
	Status    string
	CreatedAt time.Time
	Options   CrawlOptions
	States    map[string]int
}

// GetCrawlSummary returns the summary of a crawl run, or ErrNotFound.
func (s *Store) GetCrawlSummary(ctx context.Context, crawlID int64) (CrawlSummary, error) {
	sum := CrawlSummary{ID: crawlID, States: map[string]int{}}
	err := s.pool.QueryRow(ctx,
		`SELECT site, status, created_at, mode, max_pages, max_depth FROM crawls WHERE id = $1`, crawlID,
	).Scan(&sum.Site, &sum.Status, &sum.CreatedAt, &sum.Options.Mode, &sum.Options.MaxPages, &sum.Options.MaxDepth)
	if errors.Is(err, pgx.ErrNoRows) {
		return CrawlSummary{}, fmt.Errorf("crawl %d: %w", crawlID, ErrNotFound)
	}
	if err != nil {
		return CrawlSummary{}, fmt.Errorf("loading crawl %d: %w", crawlID, err)
	}
	rows, err := s.pool.Query(ctx,
		`SELECT state, count(*) FROM crawl_urls WHERE crawl_id = $1 GROUP BY state`, crawlID)
	if err != nil {
		return CrawlSummary{}, fmt.Errorf("counting crawl %d URLs: %w", crawlID, err)
	}
	defer rows.Close()
	for rows.Next() {
		var state string
		var n int
		if err := rows.Scan(&state, &n); err != nil {
			return CrawlSummary{}, fmt.Errorf("counting crawl %d URLs: %w", crawlID, err)
		}
		sum.States[state] = n
	}
	if err := rows.Err(); err != nil {
		return CrawlSummary{}, fmt.Errorf("counting crawl %d URLs: %w", crawlID, err)
	}
	return sum, nil
}

// AddCrawlURL adds url to a crawl run unless the run has already seen it
// (the shared seen set, D-13). It reports whether a new row was inserted.
// url must already be normalized.
func (s *Store) AddCrawlURL(ctx context.Context, crawlID int64, url string, depth int) (id int64, inserted bool, err error) {
	err = s.pool.QueryRow(ctx, `
		INSERT INTO crawl_urls (crawl_id, url, depth) VALUES ($1, $2, $3)
		ON CONFLICT (crawl_id, url) DO NOTHING
		RETURNING id`, crawlID, url, depth,
	).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("inserting crawl URL: %w", err)
	}
	return id, true, nil
}

// CrawlURL is a URL to process in a crawl run, with its crawl's site.
type CrawlURL struct {
	ID        int64
	CrawlID   int64
	Site      string
	URL       string
	Depth     int
	State     string
	LastError string
}

// GetCrawlURL returns the crawl URL with the given ID, or ErrNotFound.
func (s *Store) GetCrawlURL(ctx context.Context, id int64) (CrawlURL, error) {
	var cu CrawlURL
	err := s.pool.QueryRow(ctx, `
		SELECT cu.id, cu.crawl_id, c.site, cu.url, cu.depth, cu.state, COALESCE(cu.last_error, '')
		FROM crawl_urls cu JOIN crawls c ON c.id = cu.crawl_id
		WHERE cu.id = $1`, id,
	).Scan(&cu.ID, &cu.CrawlID, &cu.Site, &cu.URL, &cu.Depth, &cu.State, &cu.LastError)
	if errors.Is(err, pgx.ErrNoRows) {
		return CrawlURL{}, fmt.Errorf("crawl URL %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return CrawlURL{}, fmt.Errorf("loading crawl URL %d: %w", id, err)
	}
	return cu, nil
}

// RecordAttemptError stores the error of a failed attempt that will be
// retried. Rows that are already done or failed are not touched.
func (s *Store) RecordAttemptError(ctx context.Context, id int64, reason string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE crawl_urls SET last_error = $2, updated_at = now()
		WHERE id = $1 AND state IN ('pending', 'queued')`, id, reason)
	if err != nil {
		return fmt.Errorf("recording attempt error for crawl URL %d: %w", id, err)
	}
	return nil
}

// Fail marks a crawl URL failed without storing a fetch (for example after
// exhausting retries on network errors). It returns false if the row was
// already done or failed, which leaves it unchanged.
func (s *Store) Fail(ctx context.Context, id int64, reason string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE crawl_urls SET state = 'failed', last_error = $2, updated_at = now()
		WHERE id = $1 AND state IN ('pending', 'queued')`, id, reason)
	if err != nil {
		return false, fmt.Errorf("failing crawl URL %d: %w", id, err)
	}
	return tag.RowsAffected() == 1, nil
}

// Fetch is the raw response to store for a crawl URL.
type Fetch struct {
	StatusCode   int
	FetchedAt    time.Time
	ContentType  string
	ETag         string
	LastModified string
	Body         []byte
}

// Link is a link found on a page, stored in page_links (T4-11).
type Link struct {
	TargetURL string // normalized
	Text      string
	Internal  bool
}

// Child is a discovered URL to add to the crawl run (D-42). URL must be
// normalized and belong to the crawl's site; the worker checks that.
type Child struct {
	URL   string
	Depth int
}

// Outcome is the terminal result of processing a crawl URL. Exactly one of
// Document, Listing and FailureReason must be set: a valid Document or a
// listing page (links only, no document, D-44) completes the URL; a
// FailureReason (for example HTTP 404 or a schema validation error) fails
// it. Links and Children are only stored for successful outcomes.
type Outcome struct {
	CrawlURLID    int64
	Fetch         Fetch
	Document      *document.Document
	Listing       bool
	FailureReason string
	Links         []Link
	Children      []Child
}

// Result says what CompleteCrawlURL did.
type Result string

// Results of CompleteCrawlURL.
const (
	// ResultAlreadyTerminal: the row was already done or failed (a duplicate
	// or late job). Nothing was written.
	ResultAlreadyTerminal Result = "already_terminal"
	// ResultNewVersion: a new document version was stored.
	ResultNewVersion Result = "new_version"
	// ResultUnchanged: content matched the latest version; only the fetch was stored.
	ResultUnchanged Result = "unchanged"
	// ResultFailed: the row was marked failed; the fetch was stored.
	ResultFailed Result = "failed"
	// ResultListing: a listing page was stored with its fetch and links,
	// without a document version.
	ResultListing Result = "listing"
)

// Completion describes what CompleteCrawlURL wrote.
type Completion struct {
	Result  Result
	PageID  int64 // 0 if ResultAlreadyTerminal
	FetchID int64 // 0 if ResultAlreadyTerminal
	Version int   // latest version number; 0 if none

	LinksStored       int // distinct links written to page_links
	ChildrenAdded     int // discovered URLs new to this crawl run
	ChildrenTooDeep   int // skipped: deeper than the crawl's max_depth
	ChildrenOverLimit int // skipped: the crawl already holds max_pages URLs
}

// CompleteCrawlURL records the terminal outcome of a crawl URL in a single
// transaction (D-23, D-25):
//
//  1. Lock the crawl_urls row and recheck its state. If it is already done or
//     failed, a duplicate job got there first: write nothing.
//  2. Upsert the page. ON CONFLICT DO UPDATE locks the page row until commit,
//     so concurrent crawl runs version the same page one at a time.
//  3. Insert the fetch. Fetch rows are never updated, so raw HTML referenced by
//     a version cannot change.
//  4. Insert version n+1 only if the content hash differs from version n
//     (documents only; a listing page has no version).
//  5. On success, store the page's links and add the discovered URLs that
//     are new to the crawl run, within its depth and page limits (D-42,
//     D-43). The crawl row is locked, so concurrent completions in one crawl
//     add children one at a time and never exceed max_pages.
//  6. Mark the crawl URL done (or failed).
//
// Because children are added in the same transaction that completes their
// parent, a crawl always has a pending or queued URL until its last
// discovered URLs exist, so the dispatcher cannot finish it early.
func (s *Store) CompleteCrawlURL(ctx context.Context, o Outcome) (Completion, error) {
	kinds := 0
	for _, set := range []bool{o.Document != nil, o.Listing, o.FailureReason != ""} {
		if set {
			kinds++
		}
	}
	if kinds != 1 {
		return Completion{}, errors.New("outcome needs exactly one of Document, Listing and FailureReason")
	}
	if o.FailureReason != "" && (len(o.Links) > 0 || len(o.Children) > 0) {
		return Completion{}, errors.New("a failed outcome has no links or children")
	}
	for _, l := range o.Links {
		if l.TargetURL == "" {
			return Completion{}, errors.New("link without a target URL")
		}
	}
	for _, ch := range o.Children {
		if ch.URL == "" || ch.Depth < 0 {
			return Completion{}, fmt.Errorf("invalid child %+v", ch)
		}
	}
	var hash string
	var blocks, fields []byte
	if o.Document != nil {
		if err := o.Document.Validate(); err != nil {
			return Completion{}, fmt.Errorf("invalid document: %w", err)
		}
		var err error
		if hash, err = o.Document.Hash(); err != nil {
			return Completion{}, err
		}
		if blocks, fields, err = encodeContent(*o.Document); err != nil {
			return Completion{}, err
		}
	}

	var c Completion
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var state, site, url string
		var crawlID int64
		err := tx.QueryRow(ctx, `
			SELECT cu.state, c.site, cu.url, cu.crawl_id
			FROM crawl_urls cu JOIN crawls c ON c.id = cu.crawl_id
			WHERE cu.id = $1
			FOR UPDATE OF cu`, o.CrawlURLID,
		).Scan(&state, &site, &url, &crawlID)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("crawl URL %d: %w", o.CrawlURLID, ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("locking crawl URL: %w", err)
		}
		if state == StateDone || state == StateFailed {
			c = Completion{Result: ResultAlreadyTerminal}
			return nil
		}

		if err := tx.QueryRow(ctx, `
			INSERT INTO pages (site, url) VALUES ($1, $2)
			ON CONFLICT (url) DO UPDATE SET last_crawled_at = now()
			RETURNING id`, site, url,
		).Scan(&c.PageID); err != nil {
			return fmt.Errorf("upserting page: %w", err)
		}

		f := o.Fetch
		if err := tx.QueryRow(ctx, `
			INSERT INTO fetches (crawl_url_id, page_id, status_code, fetched_at, content_type, etag, last_modified, body)
			VALUES ($1, $2, $3, $4, NULLIF($5, ''), NULLIF($6, ''), NULLIF($7, ''), $8)
			RETURNING id`,
			o.CrawlURLID, c.PageID, f.StatusCode, f.FetchedAt, f.ContentType, f.ETag, f.LastModified, f.Body,
		).Scan(&c.FetchID); err != nil {
			return fmt.Errorf("inserting fetch: %w", err)
		}

		if err := tx.QueryRow(ctx,
			`SELECT COALESCE(MAX(version), 0) FROM document_versions WHERE page_id = $1`, c.PageID,
		).Scan(&c.Version); err != nil {
			return fmt.Errorf("reading latest version: %w", err)
		}

		if o.FailureReason != "" {
			c.Result = ResultFailed
			return setTerminalState(ctx, tx, o.CrawlURLID, StateFailed, o.FailureReason)
		}
		if o.Listing {
			c.Result = ResultListing
			if err := discover(ctx, tx, &c, crawlID, o); err != nil {
				return err
			}
			return setTerminalState(ctx, tx, o.CrawlURLID, StateDone, "")
		}

		var latestHash string
		if c.Version > 0 {
			if err := tx.QueryRow(ctx,
				`SELECT content_hash FROM document_versions WHERE page_id = $1 AND version = $2`, c.PageID, c.Version,
			).Scan(&latestHash); err != nil {
				return fmt.Errorf("reading latest content hash: %w", err)
			}
		}
		if latestHash == hash {
			c.Result = ResultUnchanged
		} else {
			c.Version++
			c.Result = ResultNewVersion
			if _, err := tx.Exec(ctx, `
				INSERT INTO document_versions (page_id, version, title, blocks, fields, content_hash, fetch_id, crawled_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
				c.PageID, c.Version, o.Document.Title, blocks, fields, hash, c.FetchID, f.FetchedAt,
			); err != nil {
				return fmt.Errorf("inserting document version: %w", err)
			}
		}
		if err := discover(ctx, tx, &c, crawlID, o); err != nil {
			return err
		}
		return setTerminalState(ctx, tx, o.CrawlURLID, StateDone, "")
	})
	if err != nil {
		return Completion{}, err
	}
	return c, nil
}

// discover stores the page's links and adds its discovered URLs to the crawl
// run, inside CompleteCrawlURL's transaction.
func discover(ctx context.Context, tx pgx.Tx, c *Completion, crawlID int64, o Outcome) error {
	if len(o.Links) > 0 {
		batch := &pgx.Batch{}
		seen := make(map[Link]bool, len(o.Links))
		for _, l := range o.Links {
			if seen[l] {
				continue
			}
			seen[l] = true
			// Re-crawls only move last_seen_fetch_id: a repeated job never adds rows.
			batch.Queue(`
				INSERT INTO page_links (source_page_id, target_url, link_text, internal, first_seen_fetch_id, last_seen_fetch_id)
				VALUES ($1, $2, $3, $4, $5, $5)
				ON CONFLICT (source_page_id, target_url, link_text)
				DO UPDATE SET last_seen_fetch_id = EXCLUDED.last_seen_fetch_id, internal = EXCLUDED.internal`,
				c.PageID, l.TargetURL, l.Text, l.Internal, c.FetchID)
		}
		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return fmt.Errorf("storing links: %w", err)
		}
		c.LinksStored = len(seen)
	}
	if len(o.Children) == 0 {
		return nil
	}

	// Lock the crawl: completions in the same crawl add children one at a time.
	var maxPages, maxDepth, total int
	if err := tx.QueryRow(ctx,
		`SELECT max_pages, max_depth FROM crawls WHERE id = $1 FOR UPDATE`, crawlID,
	).Scan(&maxPages, &maxDepth); err != nil {
		return fmt.Errorf("locking crawl %d: %w", crawlID, err)
	}
	if err := tx.QueryRow(ctx,
		`SELECT count(*) FROM crawl_urls WHERE crawl_id = $1`, crawlID,
	).Scan(&total); err != nil {
		return fmt.Errorf("counting crawl %d URLs: %w", crawlID, err)
	}
	seen := make(map[string]bool, len(o.Children))
	for _, ch := range o.Children {
		if seen[ch.URL] {
			continue
		}
		seen[ch.URL] = true
		if ch.Depth > maxDepth {
			c.ChildrenTooDeep++
			continue
		}
		if total >= maxPages {
			c.ChildrenOverLimit++
			continue
		}
		// The (crawl_id, url) constraint is the shared seen set (D-13).
		tag, err := tx.Exec(ctx, `
			INSERT INTO crawl_urls (crawl_id, url, depth, parent_id) VALUES ($1, $2, $3, $4)
			ON CONFLICT (crawl_id, url) DO NOTHING`, crawlID, ch.URL, ch.Depth, o.CrawlURLID)
		if err != nil {
			return fmt.Errorf("adding discovered URL %q: %w", ch.URL, err)
		}
		if tag.RowsAffected() == 1 {
			total++
			c.ChildrenAdded++
		}
	}
	return nil
}

// setTerminalState moves a locked, non-terminal crawl URL to done or failed.
func setTerminalState(ctx context.Context, tx pgx.Tx, id int64, state, reason string) error {
	tag, err := tx.Exec(ctx, `
		UPDATE crawl_urls SET state = $2, last_error = NULLIF($3, ''), updated_at = now()
		WHERE id = $1 AND state IN ('pending', 'queued')`, id, state, reason)
	if err != nil {
		return fmt.Errorf("setting crawl URL state: %w", err)
	}
	if tag.RowsAffected() != 1 {
		// Impossible while the row lock is held; fail loudly rather than commit a partial result.
		return fmt.Errorf("crawl URL %d changed state during completion", id)
	}
	return nil
}

// encodeContent returns the JSONB values for a version's blocks and fields.
func encodeContent(d document.Document) (blocks, fields []byte, err error) {
	if d.Fields == nil {
		d.Fields = map[string]any{}
	}
	if blocks, err = json.Marshal(d.Blocks); err != nil {
		return nil, nil, fmt.Errorf("encoding blocks: %w", err)
	}
	if fields, err = json.Marshal(d.Fields); err != nil {
		return nil, nil, fmt.Errorf("encoding fields: %w", err)
	}
	return blocks, fields, nil
}
