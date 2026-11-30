package api

import (
	"encoding/base64"
	"net/http"
	"strconv"
	"time"
	"unicode/utf8"
)

// rawPageResponse is the body of GET /pages/{id}/raw (API-3): one stored
// fetch of a page with its raw HTML. The HTML is untrusted, scraped data:
// it is returned inside JSON (never as text/html in the API's origin), and
// the API never runs it or loads anything it references.
type rawPageResponse struct {
	PageID       int64     `json:"page_id"`
	URL          string    `json:"url"`
	Site         string    `json:"site"`
	FetchID      int64     `json:"fetch_id"`
	CrawlID      int64     `json:"crawl_id"`
	CrawlURLID   int64     `json:"crawl_url_id"`
	StatusCode   int       `json:"status_code"`
	FetchedAt    time.Time `json:"fetched_at"`
	ContentType  string    `json:"content_type"`
	ETag         string    `json:"etag"`
	LastModified string    `json:"last_modified"`
	// NotModified is true for a 304 answer to a conditional request: no
	// body was received, and the page was unchanged (D-48).
	NotModified bool `json:"not_modified"`
	// Body is the stored response body (for a browser site, the rendered
	// DOM the document was extracted from); null when the fetch has none.
	Body *rawBody `json:"body"`
	// InitialBody is the page as served before rendering (browser sites
	// only, D-63); null otherwise.
	InitialBody *rawBody `json:"initial_body"`
	// FetchCount is the number of stored fetches of the page; any of them
	// can be read with ?fetch_id=.
	FetchCount int `json:"fetch_count"`
	// BodyFetchID is the fetch holding the HTML this fetch stands for:
	// this fetch when it has a body; for a 304, the earlier 200 response it
	// confirmed (never a later fetch); null otherwise.
	BodyFetchID *int64 `json:"body_fetch_id"`
}

// rawBody is stored bytes: as text when they are valid UTF-8, otherwise
// base64 (for example a page in ISO-8859-1), so no byte is lost or altered.
type rawBody struct {
	Encoding string `json:"encoding"` // "utf-8" or "base64"
	Size     int    `json:"size"`     // bytes
	Content  string `json:"content"`
}

func toRawBody(b []byte) *rawBody {
	if len(b) == 0 {
		return nil
	}
	if utf8.Valid(b) {
		return &rawBody{Encoding: "utf-8", Size: len(b), Content: string(b)}
	}
	return &rawBody{Encoding: "base64", Size: len(b), Content: base64.StdEncoding.EncodeToString(b)}
}

// getRawPage is GET /pages/{id}/raw (viewer). The page ID is the document
// ID. Without fetch_id it returns the page's newest fetch.
func (s *server) getRawPage(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		badRequest(w, r, err.Error())
		return
	}
	var fetchID int64
	if v := r.URL.Query().Get("fetch_id"); v != "" {
		if fetchID, err = strconv.ParseInt(v, 10, 64); err != nil || fetchID < 1 {
			badRequest(w, r, "fetch_id must be a positive whole number")
			return
		}
	}
	f, err := s.Store.GetFetch(r.Context(), id, fetchID)
	if err != nil {
		s.notFoundOr(w, r, err, "page or fetch")
		return
	}
	resp := rawPageResponse{PageID: f.PageID, URL: f.PageURL, Site: f.Site, FetchID: f.ID, CrawlID: f.CrawlID,
		CrawlURLID: f.CrawlURLID, StatusCode: f.StatusCode, FetchedAt: f.FetchedAt, ContentType: f.ContentType,
		ETag: f.ETag, LastModified: f.LastModified, NotModified: f.StatusCode == http.StatusNotModified,
		Body: toRawBody(f.Body), InitialBody: toRawBody(f.InitialBody), FetchCount: f.Fetches}
	if f.BodyFetchID > 0 {
		v := f.BodyFetchID
		resp.BodyFetchID = &v
	}
	writeJSON(w, r, http.StatusOK, resp)
}
