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
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
)

// Crawl URL states. Allowed transitions:
//
//	pending -> queued -> done | failed
//	pending -> done | failed            (a worker may finish a row before it is marked queued)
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

// CreateCrawl starts a crawl run for site with one seed URL and returns the
// IDs of the crawl and of its crawl URL. url must already be normalized.
func (s *Store) CreateCrawl(ctx context.Context, site, url string) (crawlID, crawlURLID int64, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx,
			`INSERT INTO crawls (site) VALUES ($1) RETURNING id`, site,
		).Scan(&crawlID); err != nil {
			return fmt.Errorf("inserting crawl: %w", err)
		}
		if err := tx.QueryRow(ctx,
			`INSERT INTO crawl_urls (crawl_id, url) VALUES ($1, $2) RETURNING id`, crawlID, url,
		).Scan(&crawlURLID); err != nil {
			return fmt.Errorf("inserting crawl URL: %w", err)
		}
		return nil
	})
	return crawlID, crawlURLID, err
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

// Outcome is the terminal result of processing a crawl URL. Exactly one of
// Document and FailureReason must be set: a valid Document completes the URL,
// a FailureReason (for example HTTP 404 or a schema validation error) fails it.
type Outcome struct {
	CrawlURLID    int64
	Fetch         Fetch
	Document      *document.Document
	FailureReason string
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
)

// Completion describes what CompleteCrawlURL wrote.
type Completion struct {
	Result  Result
	PageID  int64 // 0 if ResultAlreadyTerminal
	FetchID int64 // 0 if ResultAlreadyTerminal
	Version int   // latest version number; 0 if none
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
//  4. Insert version n+1 only if the content hash differs from version n.
//  5. Mark the crawl URL done (or failed).
func (s *Store) CompleteCrawlURL(ctx context.Context, o Outcome) (Completion, error) {
	if (o.Document == nil) == (o.FailureReason == "") {
		return Completion{}, errors.New("outcome needs exactly one of Document and FailureReason")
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
		err := tx.QueryRow(ctx, `
			SELECT cu.state, c.site, cu.url
			FROM crawl_urls cu JOIN crawls c ON c.id = cu.crawl_id
			WHERE cu.id = $1
			FOR UPDATE OF cu`, o.CrawlURLID,
		).Scan(&state, &site, &url)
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

		if o.Document == nil {
			c.Result = ResultFailed
			return setTerminalState(ctx, tx, o.CrawlURLID, StateFailed, o.FailureReason)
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
		return setTerminalState(ctx, tx, o.CrawlURLID, StateDone, "")
	})
	if err != nil {
		return Completion{}, err
	}
	return c, nil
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
