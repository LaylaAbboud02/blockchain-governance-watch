package store

// Read-only queries for the REST API (Milestone 6): crawl progress and
// errors, raw fetches, documents and their versions, full-text search and
// the health check's backlog. None of them writes.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Ping checks that PostgreSQL answers.
func (s *Store) Ping(ctx context.Context) error {
	if err := s.pool.Ping(ctx); err != nil {
		return fmt.Errorf("pinging PostgreSQL: %w", err)
	}
	return nil
}

// Backlog counts the crawl URLs that are not finished: pending (waiting for
// the dispatcher, including those of a stopped site) and queued (handed to
// the queue, waiting or running).
type Backlog struct {
	Pending int
	Queued  int
}

// GetBacklog returns the crawl URLs that are pending or queued, over all crawls.
func (s *Store) GetBacklog(ctx context.Context) (Backlog, error) {
	var b Backlog
	err := s.pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE state = 'pending'), count(*) FILTER (WHERE state = 'queued')
		FROM crawl_urls WHERE state IN ('pending', 'queued')`).Scan(&b.Pending, &b.Queued)
	if err != nil {
		return Backlog{}, fmt.Errorf("counting the crawl backlog: %w", err)
	}
	return b, nil
}

// ListCrawls returns crawl runs, newest first, with their URL counts, and
// the total number of crawl runs.
func (s *Store) ListCrawls(ctx context.Context, limit, offset int) ([]CrawlSummary, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM crawls`).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("counting crawls: %w", err)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, site, status, created_at, mode, max_pages, max_depth, recheck_known
		FROM crawls ORDER BY id DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("listing crawls: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (CrawlSummary, error) {
		c := CrawlSummary{States: map[string]int{}}
		err := row.Scan(&c.ID, &c.Site, &c.Status, &c.CreatedAt, &c.Options.Mode, &c.Options.MaxPages, &c.Options.MaxDepth, &c.Options.RecheckKnown)
		return c, err
	})
	if err != nil {
		return nil, 0, fmt.Errorf("listing crawls: %w", err)
	}
	if len(list) == 0 {
		return list, total, nil
	}
	ids := make([]int64, len(list))
	byID := make(map[int64]*CrawlSummary, len(list))
	for i := range list {
		ids[i] = list[i].ID
		byID[list[i].ID] = &list[i]
	}
	if err := s.countStates(ctx, ids, byID); err != nil {
		return nil, 0, err
	}
	return list, total, nil
}

// countStates fills in the URL counts and last activity of crawls.
func (s *Store) countStates(ctx context.Context, ids []int64, byID map[int64]*CrawlSummary) error {
	rows, err := s.pool.Query(ctx, `
		SELECT crawl_id, state, count(*), max(updated_at) FROM crawl_urls
		WHERE crawl_id = ANY($1) GROUP BY crawl_id, state`, ids)
	if err != nil {
		return fmt.Errorf("counting crawl URLs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var state string
		var n int
		var updated time.Time
		if err := rows.Scan(&id, &state, &n, &updated); err != nil {
			return fmt.Errorf("counting crawl URLs: %w", err)
		}
		c := byID[id]
		c.States[state] = n
		if updated.After(c.LastActivityAt) {
			c.LastActivityAt = updated
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("counting crawl URLs: %w", err)
	}
	return nil
}

// CrawlURLError is a crawl URL with an error: a failed URL, or one whose
// last attempt failed and will be retried.
type CrawlURLError struct {
	ID        int64
	URL       string
	Depth     int
	State     string
	Error     string
	UpdatedAt time.Time
}

// CrawlErrors returns the crawl URLs of a crawl that have an error, failed
// ones first, then by ID, and how many there are. It does not check that
// the crawl exists.
func (s *Store) CrawlErrors(ctx context.Context, crawlID int64, limit, offset int) ([]CrawlURLError, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM crawl_urls WHERE crawl_id = $1 AND last_error IS NOT NULL`, crawlID,
	).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("counting the errors of crawl %d: %w", crawlID, err)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, url, depth, state, last_error, updated_at FROM crawl_urls
		WHERE crawl_id = $1 AND last_error IS NOT NULL
		ORDER BY (state = 'failed') DESC, id LIMIT $2 OFFSET $3`, crawlID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("listing the errors of crawl %d: %w", crawlID, err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (CrawlURLError, error) {
		var e CrawlURLError
		err := row.Scan(&e.ID, &e.URL, &e.Depth, &e.State, &e.Error, &e.UpdatedAt)
		return e, err
	})
	if err != nil {
		return nil, 0, fmt.Errorf("listing the errors of crawl %d: %w", crawlID, err)
	}
	return list, total, nil
}

// StoredFetch is one stored raw response (T4-1) with its page.
type StoredFetch struct {
	ID           int64
	PageID       int64
	PageURL      string
	Site         string
	CrawlURLID   int64
	CrawlID      int64
	StatusCode   int
	FetchedAt    time.Time
	ContentType  string
	ETag         string
	LastModified string
	// Body is the response body; for a browser site, the rendered DOM.
	// Empty for a 304 and for a response stored without a body.
	Body []byte
	// InitialBody is the page as served before rendering (browser sites,
	// D-63); nil when not stored.
	InitialBody []byte
	// Fetches is the number of fetches stored for the page.
	Fetches int
	// BodyFetchID is the fetch holding the HTML this fetch stands for, 0 if
	// none: this fetch when it has a body; for a 304, the representation it
	// confirmed, which is the newest successful 200 fetch of the page stored
	// before it (the worker accepts a 304 only against the page's latest
	// successful fetch, D-48), never a fetch made afterwards.
	BodyFetchID int64
}

// GetFetch returns a stored fetch of a page: fetchID, or the newest one
// when fetchID is 0. It returns ErrNotFound if the page does not exist, has
// no fetch, or fetchID is not one of its fetches.
func (s *Store) GetFetch(ctx context.Context, pageID, fetchID int64) (StoredFetch, error) {
	var f StoredFetch
	err := s.pool.QueryRow(ctx, `
		SELECT f.id, p.id, p.url, p.site, f.crawl_url_id, cu.crawl_id, f.status_code, f.fetched_at,
		       COALESCE(f.content_type, ''), COALESCE(f.etag, ''), COALESCE(f.last_modified, ''),
		       f.body, f.initial_body,
		       (SELECT count(*) FROM fetches a WHERE a.page_id = p.id),
		       COALESCE(CASE
		           WHEN octet_length(f.body) > 0 THEN f.id
		           WHEN f.status_code = 304 THEN (
		               SELECT max(b.id) FROM fetches b JOIN crawl_urls bc ON bc.id = b.crawl_url_id
		               WHERE b.page_id = p.id AND b.id < f.id AND b.status_code = 200 AND bc.state = 'done'
		                 AND octet_length(b.body) > 0)
		       END, 0)
		FROM pages p
		JOIN fetches f ON f.page_id = p.id
		JOIN crawl_urls cu ON cu.id = f.crawl_url_id
		WHERE p.id = $1 AND ($2 = 0 OR f.id = $2)
		ORDER BY f.id DESC LIMIT 1`, pageID, fetchID,
	).Scan(&f.ID, &f.PageID, &f.PageURL, &f.Site, &f.CrawlURLID, &f.CrawlID, &f.StatusCode, &f.FetchedAt,
		&f.ContentType, &f.ETag, &f.LastModified, &f.Body, &f.InitialBody, &f.Fetches, &f.BodyFetchID)
	if errors.Is(err, pgx.ErrNoRows) {
		if fetchID != 0 {
			return StoredFetch{}, fmt.Errorf("fetch %d of page %d: %w", fetchID, pageID, ErrNotFound)
		}
		return StoredFetch{}, fmt.Errorf("fetches of page %d: %w", pageID, ErrNotFound)
	}
	if err != nil {
		return StoredFetch{}, fmt.Errorf("loading a fetch of page %d: %w", pageID, err)
	}
	return f, nil
}

// DocumentVersion is one stored version of a document. The document ID is
// the page ID: a page's identity is stable across crawl runs (D-22).
type DocumentVersion struct {
	PageID        int64
	URL           string
	Site          string
	FirstSeenAt   time.Time
	LastCrawledAt time.Time
	Version       int
	LatestVersion int // the document's newest version number = its number of versions
	Title         string
	// Blocks is the version's content blocks as stored (a JSON array of
	// document.Block); nil in listings.
	Blocks      json.RawMessage
	Fields      json.RawMessage // site-specific fields (a JSON object)
	ContentHash string
	FetchID     int64 // the raw fetch the version was extracted from
	CrawledAt   time.Time
	CreatedAt   time.Time
	// RemovedAt is set while the page is marked removed (D-73): the time of
	// the 404 or 410 fetch RemovedFetchID that showed it was gone. A page's
	// removal applies to the document, not to one version.
	RemovedAt      *time.Time
	RemovedFetchID *int64
}

// DocumentFilter selects documents. An empty Site means every site.
type DocumentFilter struct {
	Site string
}

// documentColumns are the columns a DocumentVersion is scanned from, with
// p = pages, dv = document_versions and latest = the page's newest version
// number. blocks is selected separately.
const documentColumns = `p.id, p.url, p.site, p.first_seen_at, p.last_crawled_at,
	dv.version, latest.version, dv.title, dv.fields, dv.content_hash, dv.fetch_id, dv.crawled_at, dv.created_at,
	p.removed_at, p.removed_fetch_id`

func scanDocument(row pgx.Row, d *DocumentVersion, extra ...any) error {
	return row.Scan(append([]any{&d.PageID, &d.URL, &d.Site, &d.FirstSeenAt, &d.LastCrawledAt,
		&d.Version, &d.LatestVersion, &d.Title, &d.Fields, &d.ContentHash, &d.FetchID, &d.CrawledAt, &d.CreatedAt,
		&d.RemovedAt, &d.RemovedFetchID},
		extra...)...)
}

// ListDocuments returns the latest version of each document (without its
// blocks), ordered by document ID, and the number of documents. Pages
// without a version (listing pages, failed fetches) are not documents.
func (s *Store) ListDocuments(ctx context.Context, f DocumentFilter, limit, offset int) ([]DocumentVersion, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM pages p
		WHERE ($1 = '' OR p.site = $1) AND EXISTS (SELECT 1 FROM document_versions dv WHERE dv.page_id = p.id)`,
		f.Site).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("counting documents: %w", err)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+documentColumns+`
		FROM pages p
		JOIN LATERAL (SELECT * FROM document_versions v WHERE v.page_id = p.id ORDER BY v.version DESC LIMIT 1) dv ON true
		CROSS JOIN LATERAL (SELECT dv.version) AS latest(version)
		WHERE ($1 = '' OR p.site = $1)
		ORDER BY p.id LIMIT $2 OFFSET $3`, f.Site, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("listing documents: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (DocumentVersion, error) {
		var d DocumentVersion
		err := scanDocument(row, &d)
		return d, err
	})
	if err != nil {
		return nil, 0, fmt.Errorf("listing documents: %w", err)
	}
	return list, total, nil
}

// GetDocument returns one version of a document with its blocks: version,
// or the latest when version is 0. It returns ErrNotFound if the document
// or the version does not exist.
func (s *Store) GetDocument(ctx context.Context, pageID int64, version int) (DocumentVersion, error) {
	var d DocumentVersion
	err := scanDocument(s.pool.QueryRow(ctx, `
		SELECT `+documentColumns+`, dv.blocks
		FROM pages p
		JOIN document_versions dv ON dv.page_id = p.id
		CROSS JOIN LATERAL (SELECT max(v.version) FROM document_versions v WHERE v.page_id = p.id) AS latest(version)
		WHERE p.id = $1 AND dv.version = CASE WHEN $2 = 0 THEN latest.version ELSE $2 END`, pageID, version),
		&d, &d.Blocks)
	if errors.Is(err, pgx.ErrNoRows) {
		if version != 0 {
			return DocumentVersion{}, fmt.Errorf("version %d of document %d: %w", version, pageID, ErrNotFound)
		}
		return DocumentVersion{}, fmt.Errorf("document %d: %w", pageID, ErrNotFound)
	}
	if err != nil {
		return DocumentVersion{}, fmt.Errorf("loading document %d: %w", pageID, err)
	}
	return d, nil
}

// ListVersions returns a document's versions (without blocks), oldest
// first, and how many there are. It returns ErrNotFound if the document
// has no version.
func (s *Store) ListVersions(ctx context.Context, pageID int64, limit, offset int) ([]DocumentVersion, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM document_versions WHERE page_id = $1`, pageID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("counting the versions of document %d: %w", pageID, err)
	}
	if total == 0 {
		return nil, 0, fmt.Errorf("document %d: %w", pageID, ErrNotFound)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+documentColumns+`
		FROM pages p
		JOIN document_versions dv ON dv.page_id = p.id
		CROSS JOIN LATERAL (SELECT max(v.version) FROM document_versions v WHERE v.page_id = p.id) AS latest(version)
		WHERE p.id = $1
		ORDER BY dv.version LIMIT $2 OFFSET $3`, pageID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("listing the versions of document %d: %w", pageID, err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (DocumentVersion, error) {
		var d DocumentVersion
		err := scanDocument(row, &d)
		return d, err
	})
	if err != nil {
		return nil, 0, fmt.Errorf("listing the versions of document %d: %w", pageID, err)
	}
	return list, total, nil
}

// Highlight markers in search headlines. They are Unicode private-use
// characters, removed from the indexed text before the headline is built,
// so a marker in a result always comes from PostgreSQL, never from a page.
const (
	HighlightStart = ""
	HighlightStop  = ""
)

// SearchQuery is a full-text search. Text is the user's query in web
// search syntax (words, "quoted phrases", OR, -excluded); it never causes
// a syntax error. An empty Site means every site. Without AllVersions only
// each document's latest version is searched.
type SearchQuery struct {
	Text        string
	Site        string
	AllVersions bool
	Limit       int
	Offset      int
}

// SearchHit is one matching document version.
type SearchHit struct {
	PageID        int64
	URL           string
	Site          string
	Version       int
	LatestVersion int
	Title         string
	CrawledAt     time.Time
	Rank          float64
	// TitleHeadline and Headline are the title and a content excerpt with
	// each matching word between HighlightStart and HighlightStop. They are
	// plain text from the cleaned document, not HTML.
	TitleHeadline string
	Headline      string
}

// searchMatches selects the matching versions of $1 (the query) in site $2
// (” = all), only latest versions unless $3, from the GIN-indexed
// search_vector (migration 00006).
const searchMatches = `
	WITH q AS (SELECT websearch_to_tsquery('english', $1) AS query)
	SELECT dv.id, dv.page_id, dv.version, ts_rank_cd(dv.search_vector, q.query) AS rank
	FROM document_versions dv
	JOIN pages p ON p.id = dv.page_id
	CROSS JOIN q
	WHERE dv.search_vector @@ q.query
	  AND ($2 = '' OR p.site = $2)
	  AND ($3 OR NOT EXISTS (SELECT 1 FROM document_versions n WHERE n.page_id = dv.page_id AND n.version > dv.version))`

// Search runs a full-text search and returns one page of hits, best first
// (rank, then document ID, then newest version), and the number of hits.
// A query of only stop words or punctuation matches nothing.
func (s *Store) Search(ctx context.Context, q SearchQuery) ([]SearchHit, int, error) {
	if strings.TrimSpace(q.Text) == "" {
		return nil, 0, errors.New("empty search query")
	}
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM (`+searchMatches+`) m`,
		q.Text, q.Site, q.AllVersions).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("counting search results: %w", err)
	}
	if total == 0 || q.Offset >= total {
		return nil, total, nil
	}
	// Headlines are built for the returned page only. The markers are
	// stripped from the text first (translate), and the text is the same
	// one search_vector was built from.
	rows, err := s.pool.Query(ctx, `
		WITH matches AS (`+searchMatches+`),
		hits AS (SELECT * FROM matches ORDER BY rank DESC, page_id, version DESC LIMIT $4 OFFSET $5),
		q AS (SELECT websearch_to_tsquery('english', $1) AS query)
		SELECT h.page_id, p.url, p.site, h.version,
		       (SELECT max(v.version) FROM document_versions v WHERE v.page_id = h.page_id),
		       dv.title, dv.crawled_at, h.rank,
		       ts_headline('english', translate(dv.title, $6, ''), q.query, $7),
		       ts_headline('english', translate(left(bgw_blocks_text(dv.blocks), 500000), $6, ''), q.query, $8)
		FROM hits h
		JOIN document_versions dv ON dv.id = h.id
		JOIN pages p ON p.id = h.page_id
		CROSS JOIN q
		ORDER BY h.rank DESC, h.page_id, h.version DESC`,
		q.Text, q.Site, q.AllVersions, q.Limit, q.Offset,
		HighlightStart+HighlightStop,
		"HighlightAll=true, StartSel="+HighlightStart+", StopSel="+HighlightStop,
		"MaxFragments=2, MaxWords=30, MinWords=12, FragmentDelimiter=\" … \", StartSel="+HighlightStart+", StopSel="+HighlightStop)
	if err != nil {
		return nil, 0, fmt.Errorf("searching: %w", err)
	}
	hits, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (SearchHit, error) {
		var h SearchHit
		err := row.Scan(&h.PageID, &h.URL, &h.Site, &h.Version, &h.LatestVersion, &h.Title, &h.CrawledAt, &h.Rank,
			&h.TitleHeadline, &h.Headline)
		return h, err
	})
	if err != nil {
		return nil, 0, fmt.Errorf("searching: %w", err)
	}
	return hits, total, nil
}
