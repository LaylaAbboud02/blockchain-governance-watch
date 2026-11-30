package webui

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
)

const (
	dlqPageSize      = 20
	searchPageSize   = 10
	versionsPageSize = 20
	// maxQueryLength matches the API's search limit.
	maxQueryLength = 500
)

// localSites returns the set of local fixture sites, or nil when the site
// list is unavailable.
func (s *Server) localSites(r *http.Request) (map[string]bool, []siteInfo) {
	var l siteList
	if err := s.api.get(r.Context(), cred(r), "/sites", nil, &l); err != nil {
		s.logger.Warn("site list unavailable", "error", err)
		return nil, nil
	}
	local := map[string]bool{}
	for _, site := range l.Items {
		local[site.Name] = site.Local
	}
	return local, l.Items
}

type dlqRow struct {
	dlqEntry
	Site      string
	URL       string
	Retryable bool
	Why       string
}

type dlqData struct {
	Rows  []dlqRow
	Pager pager
	CSRF  string
}

// dlqPage is GET /dlq (admin): failed jobs with their last error and
// attempts. Retry is offered only where the API would accept it: a
// consistent entry of a local fixture site (D-58); the API checks again.
func (s *Server) dlqPage(w http.ResponseWriter, r *http.Request) {
	pg := pageParam(r.URL.Query(), "page")
	var l dlqResponse
	q := url.Values{"page": {strconv.Itoa(pg)}, "page_size": {strconv.Itoa(dlqPageSize)}}
	if err := s.api.get(r.Context(), cred(r), "/dlq", q, &l); err != nil {
		s.apiFailed(w, r, err)
		return
	}
	local, _ := s.localSites(r)
	d := dlqData{Pager: newPager("/dlq", nil, "page", pg, dlqPageSize, l.Total), CSRF: sessionFrom(r).CSRF}
	for _, e := range l.Items {
		row := dlqRow{dlqEntry: e}
		if e.CrawlURL != nil {
			row.Site, row.URL = e.CrawlURL.Site, e.CrawlURL.URL
		}
		switch {
		case e.Status != "consistent":
			row.Why = e.Note
		case local == nil:
			row.Why = "Site list unavailable; reload to retry."
		case !local[row.Site]:
			row.Why = "Real website: a retry is a live request and needs separate authorization."
		default:
			row.Retryable = true
		}
		d.Rows = append(d.Rows, row)
	}
	s.render(w, r, http.StatusOK, "dlq", "Dead-letter queue", "dlq", d)
}

// retryDLQ is POST /dlq/{id}/retry (admin).
func (s *Server) retryDLQ(w http.ResponseWriter, r *http.Request) {
	if !s.checkCSRF(w, r) {
		return
	}
	sess := sessionFrom(r)
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id < 1 {
		s.renderError(w, r, http.StatusBadRequest, "Invalid job", "The job ID is not valid.")
		return
	}
	var res retryResponse
	err = s.api.post(r.Context(), cred(r), fmt.Sprintf("/dlq/%d/retry", id), nil, &res)
	var e *apiError
	switch {
	case err == nil:
		s.logger.Info("DLQ retry from the web UI", "user", sess.User, "crawl_url_id", id, "crawl_id", res.CrawlID)
		s.sessions.setFlash(sess.ID, "success", fmt.Sprintf("Job %d queued again (crawl %d): %s", id, res.CrawlID, res.URL))
	case errors.As(err, &e) && (e.Status == http.StatusConflict || e.Status == http.StatusNotFound):
		s.sessions.setFlash(sess.ID, "error", "Not retried: "+e.Message)
	case errors.As(err, &e) && e.Code == "retry_incomplete":
		s.sessions.setFlash(sess.ID, "error", "Retry incomplete: "+e.Message)
	default:
		s.apiFailed(w, r, err)
		return
	}
	http.Redirect(w, r, "/dlq", http.StatusSeeOther)
}

type searchData struct {
	Query       string
	Site        string
	AllVersions bool
	Sites       []siteInfo
	Searched    bool
	Error       string
	Result      *searchResponse
	Pager       pager
	Local       map[string]bool
}

// searchPage is GET /search (both roles): full-text search through the
// API with highlighted titles and snippets, a site filter and pagination
// that keeps the query and the filter.
func (s *Server) searchPage(w http.ResponseWriter, r *http.Request) {
	qs := r.URL.Query()
	d := searchData{Query: strings.TrimSpace(qs.Get("q")), Site: qs.Get("site"), AllVersions: qs.Get("all_versions") == "1"}
	d.Local, d.Sites = s.localSites(r)
	if d.Query == "" {
		s.render(w, r, http.StatusOK, "search", "Search", "search", d)
		return
	}
	d.Searched = true
	if len(d.Query) > maxQueryLength {
		d.Error = fmt.Sprintf("The search text is too long (at most %d characters).", maxQueryLength)
		s.render(w, r, http.StatusBadRequest, "search", "Search", "search", d)
		return
	}
	pg := pageParam(qs, "page")
	q := url.Values{"q": {d.Query}, "page": {strconv.Itoa(pg)}, "page_size": {strconv.Itoa(searchPageSize)}}
	keep := url.Values{"q": {d.Query}}
	if d.Site != "" {
		q.Set("site", d.Site)
		keep.Set("site", d.Site)
	}
	if d.AllVersions {
		q.Set("all_versions", "true")
		keep.Set("all_versions", "1")
	}
	var res searchResponse
	err := s.api.get(r.Context(), cred(r), "/search", q, &res)
	var e *apiError
	switch {
	case err == nil:
		d.Result = &res
		d.Pager = newPager("/search", keep, "page", pg, searchPageSize, res.Total)
	case errors.As(err, &e) && e.Status == http.StatusBadRequest:
		d.Error = e.Message
		s.render(w, r, http.StatusBadRequest, "search", "Search", "search", d)
		return
	default:
		s.apiFailed(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "search", "Search: "+truncate(d.Query, 60), "search", d)
}

type documentData struct {
	Doc      document
	Local    bool
	Versions versionList
	Pager    pager
	Latest   int
}

// documentPage is GET /documents/{id} (latest version) and
// GET /documents/{id}/versions/{version}: the stored content blocks with
// their structure, metadata and version history. Historical versions are
// read from the database through the API; nothing is fetched again.
func (s *Server) documentPage(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id < 1 {
		s.renderError(w, r, http.StatusNotFound, "Not found", "There is no such document.")
		return
	}
	path := fmt.Sprintf("/documents/%d", id)
	if v := chi.URLParam(r, "version"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			s.renderError(w, r, http.StatusNotFound, "Not found", "There is no such version.")
			return
		}
		path += "/versions/" + strconv.Itoa(n)
	}
	var d documentData
	if err := s.api.get(r.Context(), cred(r), path, nil, &d.Doc); err != nil {
		s.apiFailed(w, r, err)
		return
	}
	pg := pageParam(r.URL.Query(), "versions_page")
	q := url.Values{"page": {strconv.Itoa(pg)}, "page_size": {strconv.Itoa(versionsPageSize)}}
	if err := s.api.get(r.Context(), cred(r), fmt.Sprintf("/documents/%d/versions", id), q, &d.Versions); err != nil {
		s.apiFailed(w, r, err)
		return
	}
	d.Pager = newPager(r.URL.Path, nil, "versions_page", pg, versionsPageSize, d.Versions.Total)
	d.Latest = d.Doc.VersionCount
	local, _ := s.localSites(r)
	d.Local = local[d.Doc.Site]
	s.render(w, r, http.StatusOK, "document", d.Doc.Title, "search", d)
}

type rawData struct {
	Raw   rawPage
	Local bool
}

// rawPage is GET /pages/{id}/raw: a stored fetch, its HTML shown only as
// escaped text (never rendered or run).
func (s *Server) rawPage(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id < 1 {
		s.renderError(w, r, http.StatusNotFound, "Not found", "There is no such page.")
		return
	}
	var q url.Values
	if f := r.URL.Query().Get("fetch_id"); f != "" {
		n, err := strconv.ParseInt(f, 10, 64)
		if err != nil || n < 1 {
			s.renderError(w, r, http.StatusBadRequest, "Invalid fetch", "The fetch ID is not valid.")
			return
		}
		q = url.Values{"fetch_id": {strconv.FormatInt(n, 10)}}
	}
	var d rawData
	if err := s.api.get(r.Context(), cred(r), fmt.Sprintf("/pages/%d/raw", id), q, &d.Raw); err != nil {
		s.apiFailed(w, r, err)
		return
	}
	local, _ := s.localSites(r)
	d.Local = local[d.Raw.Site]
	s.render(w, r, http.StatusOK, "raw", fmt.Sprintf("Raw fetch %d", d.Raw.FetchID), "search", d)
}
