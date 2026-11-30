package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

// documentSummary is a document in listings: its latest version (or, in a
// version history, one version) without the content blocks.
type documentSummary struct {
	// ID is the document ID (the page ID), stable across crawl runs.
	ID      int64  `json:"id"`
	URL     string `json:"url"`
	Site    string `json:"site"`
	Title   string `json:"title"`
	Version int    `json:"version"`
	// VersionCount is the document's number of versions (its latest
	// version number).
	VersionCount int             `json:"version_count"`
	IsLatest     bool            `json:"is_latest"`
	ContentHash  string          `json:"content_hash"`
	CrawledAt    time.Time       `json:"crawled_at"`
	FetchID      int64           `json:"fetch_id"`
	Fields       json.RawMessage `json:"fields"`
	// Removed is true while the page is marked removed (T4-10, D-73): its
	// URL answered 404 or 410 on a later crawl. Every version stays
	// readable. RemovedAt and RemovedFetchID are that fetch's time and ID.
	Removed        bool       `json:"removed"`
	RemovedAt      *time.Time `json:"removed_at"`
	RemovedFetchID *int64     `json:"removed_fetch_id"`
}

// documentResponse is one full version of a document (T4-6): ID, URL,
// site, title, content blocks, content hash, crawl time and version, plus
// the site-specific fields.
type documentResponse struct {
	documentSummary
	Blocks        json.RawMessage `json:"blocks"`
	FirstSeenAt   time.Time       `json:"first_seen_at"`
	LastCrawledAt time.Time       `json:"last_crawled_at"`
	CreatedAt     time.Time       `json:"created_at"`
}

type documentList struct {
	pageMeta
	Site  string            `json:"site,omitempty"`
	Items []documentSummary `json:"items"`
}

type versionList struct {
	pageMeta
	DocumentID int64             `json:"document_id"`
	URL        string            `json:"url"`
	Site       string            `json:"site"`
	Items      []documentSummary `json:"items"`
}

func toSummary(d store.DocumentVersion) documentSummary {
	fields := d.Fields
	if len(fields) == 0 {
		fields = json.RawMessage(`{}`)
	}
	return documentSummary{ID: d.PageID, URL: d.URL, Site: d.Site, Title: d.Title, Version: d.Version,
		VersionCount: d.LatestVersion, IsLatest: d.Version == d.LatestVersion, ContentHash: d.ContentHash,
		CrawledAt: d.CrawledAt, FetchID: d.FetchID, Fields: fields,
		Removed: d.RemovedAt != nil, RemovedAt: d.RemovedAt, RemovedFetchID: d.RemovedFetchID}
}

func toDocument(d store.DocumentVersion) documentResponse {
	return documentResponse{documentSummary: toSummary(d), Blocks: d.Blocks,
		FirstSeenAt: d.FirstSeenAt, LastCrawledAt: d.LastCrawledAt, CreatedAt: d.CreatedAt}
}

// listDocuments is GET /documents (API-4, viewer): the latest version of
// each document, by document ID, optionally of one site.
func (s *server) listDocuments(w http.ResponseWriter, r *http.Request) {
	p, err := parsePagination(r)
	if err != nil {
		badRequest(w, r, err.Error())
		return
	}
	site, err := s.siteFilter(r)
	if err != nil {
		badRequest(w, r, err.Error())
		return
	}
	list, total, err := s.Store.ListDocuments(r.Context(), store.DocumentFilter{Site: site}, p.limit(), p.offset())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	resp := documentList{pageMeta: p.meta(total), Site: site, Items: make([]documentSummary, len(list))}
	for i, d := range list {
		resp.Items[i] = toSummary(d)
	}
	writeJSON(w, r, http.StatusOK, resp)
}

// getDocument is GET /documents/{id} (API-4, viewer): the latest version.
func (s *server) getDocument(w http.ResponseWriter, r *http.Request) {
	s.writeVersion(w, r, 0)
}

// getVersion is GET /documents/{id}/versions/{version} (API-5, viewer):
// one stored version, so historical content is read from the database,
// never fetched again.
func (s *server) getVersion(w http.ResponseWriter, r *http.Request) {
	v, err := strconv.Atoi(chi.URLParam(r, "version"))
	if err != nil || v < 1 {
		badRequest(w, r, "version must be a positive whole number")
		return
	}
	s.writeVersion(w, r, v)
}

func (s *server) writeVersion(w http.ResponseWriter, r *http.Request, version int) {
	id, err := pathID(r, "id")
	if err != nil {
		badRequest(w, r, err.Error())
		return
	}
	d, err := s.Store.GetDocument(r.Context(), id, version)
	if err != nil {
		s.notFoundOr(w, r, err, "document or version")
		return
	}
	writeJSON(w, r, http.StatusOK, toDocument(d))
}

// listVersions is GET /documents/{id}/versions (API-5, viewer): the
// version history, oldest first.
func (s *server) listVersions(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		badRequest(w, r, err.Error())
		return
	}
	p, err := parsePagination(r)
	if err != nil {
		badRequest(w, r, err.Error())
		return
	}
	list, total, err := s.Store.ListVersions(r.Context(), id, p.limit(), p.offset())
	if err != nil {
		s.notFoundOr(w, r, err, "document")
		return
	}
	resp := versionList{pageMeta: p.meta(total), DocumentID: id, Items: make([]documentSummary, len(list))}
	for i, d := range list {
		resp.URL, resp.Site = d.URL, d.Site
		resp.Items[i] = toSummary(d)
	}
	if len(list) == 0 { // a page past the end: name the document anyway
		if d, err := s.Store.GetDocument(r.Context(), id, 0); err == nil {
			resp.URL, resp.Site = d.URL, d.Site
		}
	}
	writeJSON(w, r, http.StatusOK, resp)
}
