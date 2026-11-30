package webui

import (
	"encoding/json"
	"time"
)

// The REST API's JSON (internal/api/openapi.json), as the web UI reads it.
// Pointers are values the API may report as null (unknown): the UI shows
// them as unavailable, never as zero.

type dependency struct {
	Status string `json:"status"`
	Error  string `json:"error"`
}

type queueStats struct {
	Waiting   int `json:"waiting"`
	Pending   int `json:"pending"`
	Scheduled int `json:"scheduled"`
	Retry     int `json:"retry"`
	Active    int `json:"active"`
	Archived  int `json:"archived"`
}

type workerStats struct {
	Processes        int                    `json:"processes"`
	ConcurrencySlots int                    `json:"concurrency_slots"`
	ActiveTasks      int                    `json:"active_tasks"`
	ByQueue          map[string]workerStats `json:"by_queue"`
}

type backlog struct {
	Pending int `json:"pending"`
	Queued  int `json:"queued"`
}

type healthData struct {
	Status        string                `json:"status"`
	API           string                `json:"api"`
	Postgres      dependency            `json:"postgres"`
	Redis         dependency            `json:"redis"`
	QueueLength   *int                  `json:"queue_length"`
	Queues        map[string]queueStats `json:"queues"`
	ActiveWorkers *int                  `json:"active_workers"`
	Workers       *workerStats          `json:"workers"`
	CrawlBacklog  *backlog              `json:"crawl_backlog"`
}

type progress struct {
	Total    int `json:"total"`
	Pending  int `json:"pending"`
	Queued   int `json:"queued"`
	Done     int `json:"done"`
	Failed   int `json:"failed"`
	Finished int `json:"finished"`
}

// Percent is the share of finished URLs, 0-100.
func (p progress) Percent() int {
	if p.Total == 0 {
		return 0
	}
	return p.Finished * 100 / p.Total
}

type siteStop struct {
	Kind       string    `json:"kind"`
	Reason     string    `json:"reason"`
	URL        string    `json:"url"`
	StatusCode int       `json:"status_code"`
	StoppedAt  time.Time `json:"stopped_at"`
}

type crawlError struct {
	CrawlURLID int64     `json:"crawl_url_id"`
	URL        string    `json:"url"`
	Depth      int       `json:"depth"`
	State      string    `json:"state"`
	Error      string    `json:"error"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type crawlErrors struct {
	Page     int          `json:"page"`
	PageSize int          `json:"page_size"`
	Total    int          `json:"total"`
	Items    []crawlError `json:"items"`
}

type crawl struct {
	ID             int64        `json:"id"`
	Site           string       `json:"site"`
	Status         string       `json:"status"`
	Mode           string       `json:"mode"`
	RecheckKnown   bool         `json:"recheck_known"`
	MaxPages       int          `json:"max_pages"`
	MaxDepth       int          `json:"max_depth"`
	CreatedAt      time.Time    `json:"created_at"`
	LastActivityAt *time.Time   `json:"last_activity_at"`
	Progress       progress     `json:"progress"`
	SiteStop       *siteStop    `json:"site_stop"`
	Errors         *crawlErrors `json:"errors"`
}

type crawlList struct {
	Page     int     `json:"page"`
	PageSize int     `json:"page_size"`
	Total    int     `json:"total"`
	Items    []crawl `json:"items"`
}

type siteInfo struct {
	Name            string    `json:"name"`
	BaseURL         string    `json:"base_url"`
	Local           bool      `json:"local"`
	FetchEnabled    bool      `json:"fetch_enabled"`
	Method          string    `json:"method"`
	APICrawls       bool      `json:"api_crawls"`
	DefaultMaxPages int       `json:"default_max_pages"`
	DefaultMaxDepth int       `json:"default_max_depth"`
	SiteStop        *siteStop `json:"site_stop"`
}

type siteList struct {
	Items    []siteInfo `json:"items"`
	MaxPages int        `json:"max_pages"`
	MaxDepth int        `json:"max_depth"`
	MaxURLs  int        `json:"max_urls"`
}

type me struct {
	User string `json:"user"`
	Role Role   `json:"role"`
}

type segment struct {
	Text  string `json:"text"`
	Match bool   `json:"match"`
}

type searchHit struct {
	DocumentID      int64     `json:"document_id"`
	URL             string    `json:"url"`
	Site            string    `json:"site"`
	Version         int       `json:"version"`
	LatestVersion   int       `json:"latest_version"`
	Title           string    `json:"title"`
	CrawledAt       time.Time `json:"crawled_at"`
	TitleSegments   []segment `json:"title_segments"`
	SnippetSegments []segment `json:"snippet_segments"`
}

type searchResponse struct {
	Page        int         `json:"page"`
	PageSize    int         `json:"page_size"`
	Total       int         `json:"total"`
	Query       string      `json:"query"`
	Site        string      `json:"site"`
	AllVersions bool        `json:"all_versions"`
	Items       []searchHit `json:"items"`
}

type block struct {
	Type    string     `json:"type"`
	Level   int        `json:"level"`
	Text    string     `json:"text"`
	Ordered bool       `json:"ordered"`
	Items   []string   `json:"items"`
	Header  []string   `json:"header"`
	Rows    [][]string `json:"rows"`
}

type documentSummary struct {
	ID           int64           `json:"id"`
	URL          string          `json:"url"`
	Site         string          `json:"site"`
	Title        string          `json:"title"`
	Version      int             `json:"version"`
	VersionCount int             `json:"version_count"`
	IsLatest     bool            `json:"is_latest"`
	ContentHash  string          `json:"content_hash"`
	CrawledAt    time.Time       `json:"crawled_at"`
	FetchID      int64           `json:"fetch_id"`
	Fields       json.RawMessage `json:"fields"`
	// Removed: the page's URL answered 404 or 410 on a later crawl (D-73).
	Removed        bool       `json:"removed"`
	RemovedAt      *time.Time `json:"removed_at"`
	RemovedFetchID *int64     `json:"removed_fetch_id"`
}

type document struct {
	documentSummary
	Blocks        []block   `json:"blocks"`
	FirstSeenAt   time.Time `json:"first_seen_at"`
	LastCrawledAt time.Time `json:"last_crawled_at"`
}

type versionList struct {
	Page     int               `json:"page"`
	PageSize int               `json:"page_size"`
	Total    int               `json:"total"`
	Items    []documentSummary `json:"items"`
}

type rawBody struct {
	Encoding string `json:"encoding"`
	Size     int    `json:"size"`
	Content  string `json:"content"`
}

type rawPage struct {
	PageID       int64     `json:"page_id"`
	URL          string    `json:"url"`
	Site         string    `json:"site"`
	FetchID      int64     `json:"fetch_id"`
	CrawlID      int64     `json:"crawl_id"`
	StatusCode   int       `json:"status_code"`
	FetchedAt    time.Time `json:"fetched_at"`
	ContentType  string    `json:"content_type"`
	ETag         string    `json:"etag"`
	LastModified string    `json:"last_modified"`
	NotModified  bool      `json:"not_modified"`
	Body         *rawBody  `json:"body"`
	InitialBody  *rawBody  `json:"initial_body"`
	FetchCount   int       `json:"fetch_count"`
	BodyFetchID  *int64    `json:"body_fetch_id"`
}

type dlqCrawlURL struct {
	CrawlID   int64  `json:"crawl_id"`
	Site      string `json:"site"`
	URL       string `json:"url"`
	State     string `json:"state"`
	LastError string `json:"last_error"`
}

type dlqEntry struct {
	Queue       string       `json:"queue"`
	TaskID      string       `json:"task_id"`
	CrawlURLID  int64        `json:"crawl_url_id"`
	Attempts    int          `json:"attempts"`
	MaxAttempts int          `json:"max_attempts"`
	LastError   string       `json:"last_error"`
	ArchivedAt  *time.Time   `json:"archived_at"`
	Status      string       `json:"status"`
	Note        string       `json:"note"`
	CrawlURL    *dlqCrawlURL `json:"crawl_url"`
}

type dlqResponse struct {
	Page     int        `json:"page"`
	PageSize int        `json:"page_size"`
	Total    int        `json:"total"`
	Items    []dlqEntry `json:"items"`
}

type retryResponse struct {
	CrawlURLID int64  `json:"crawl_url_id"`
	CrawlID    int64  `json:"crawl_id"`
	URL        string `json:"url"`
	Site       string `json:"site"`
	State      string `json:"state"`
}

type createCrawlRequest struct {
	URLs     []string `json:"urls"`
	Mode     string   `json:"mode,omitempty"`
	MaxPages *int     `json:"max_pages,omitempty"`
	MaxDepth *int     `json:"max_depth,omitempty"`
	// RecheckKnown: incremental only, explicit opt-in (D-73).
	RecheckKnown bool `json:"recheck_known,omitempty"`
}
