package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/submit"
)

// maxRequestBody bounds a POST body.
const maxRequestBody = 1 << 20

// recentErrors is how many errors GET /crawls/{id} embeds; the rest are
// paged with GET /crawls/{id}/errors.
const recentErrors = 10

// createCrawlRequest is the body of POST /crawls.
type createCrawlRequest struct {
	URLs []string `json:"urls"`
	// Mode is "full" (default) or "incremental".
	Mode string `json:"mode"`
	// MaxPages and MaxDepth default to the site's limits.
	MaxPages *int `json:"max_pages"`
	MaxDepth *int `json:"max_depth"`
	// RecheckKnown (incremental only, default false): also request every
	// page the site already has a document for (D-73).
	RecheckKnown bool `json:"recheck_known"`
}

// crawlResponse is a crawl run with its progress.
type crawlResponse struct {
	ID             int64      `json:"id"`
	Site           string     `json:"site"`
	Status         string     `json:"status"`
	Mode           string     `json:"mode"`
	RecheckKnown   bool       `json:"recheck_known"`
	MaxPages       int        `json:"max_pages"`
	MaxDepth       int        `json:"max_depth"`
	CreatedAt      time.Time  `json:"created_at"`
	LastActivityAt *time.Time `json:"last_activity_at"`
	Progress       progress   `json:"progress"`
	// SiteStop is the crawl's site's active stop (D-51); while it lasts
	// the crawl's pending URLs wait. Only in GET /crawls/{id}.
	SiteStop *siteStop `json:"site_stop,omitempty"`
	// Errors are the first recentErrors crawl URLs with an error. Only in
	// GET /crawls/{id}.
	Errors *crawlErrors `json:"errors,omitempty"`
}

// progress counts a crawl's URLs by state.
type progress struct {
	Total   int `json:"total"`
	Pending int `json:"pending"`
	Queued  int `json:"queued"`
	Done    int `json:"done"`
	Failed  int `json:"failed"`
	// Finished is Done + Failed.
	Finished int `json:"finished"`
}

type siteStop struct {
	Kind       string    `json:"kind"`
	Reason     string    `json:"reason"`
	URL        string    `json:"url,omitempty"`
	StatusCode int       `json:"status_code,omitempty"`
	StoppedAt  time.Time `json:"stopped_at"`
}

type crawlErrors struct {
	pageMeta
	Items []crawlError `json:"items"`
}

type crawlError struct {
	CrawlURLID int64     `json:"crawl_url_id"`
	URL        string    `json:"url"`
	Depth      int       `json:"depth"`
	State      string    `json:"state"`
	Error      string    `json:"error"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type crawlList struct {
	pageMeta
	Items []crawlResponse `json:"items"`
}

func toCrawl(c store.CrawlSummary) crawlResponse {
	p := progress{Pending: c.States[store.StatePending], Queued: c.States[store.StateQueued],
		Done: c.States[store.StateDone], Failed: c.States[store.StateFailed]}
	p.Finished = p.Done + p.Failed
	p.Total = p.Pending + p.Queued + p.Finished
	resp := crawlResponse{ID: c.ID, Site: c.Site, Status: c.Status, Mode: c.Options.Mode, RecheckKnown: c.Options.RecheckKnown,
		MaxPages: c.Options.MaxPages, MaxDepth: c.Options.MaxDepth, CreatedAt: c.CreatedAt, Progress: p}
	if !c.LastActivityAt.IsZero() {
		t := c.LastActivityAt
		resp.LastActivityAt = &t
	}
	return resp
}

func toCrawlErrors(list []store.CrawlURLError) []crawlError {
	out := make([]crawlError, len(list))
	for i, e := range list {
		out[i] = crawlError{CrawlURLID: e.ID, URL: e.URL, Depth: e.Depth, State: e.State, Error: e.Error, UpdatedAt: e.UpdatedAt}
	}
	return out
}

// createCrawl is POST /crawls (API-1, admin). It reuses the submission
// path of crawlctl (internal/submit: validation and the one-transaction
// insert, D-41), but accepts only LOCAL sites: an admin login is not an
// authorization to crawl a real website, so every real site, bips.dev
// included, is refused before anything is written (D-68). The API itself
// never fetches anything; the workers do, with every existing gate.
func (s *server) createCrawl(w http.ResponseWriter, r *http.Request) {
	var req createCrawlRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		badRequest(w, r, "invalid JSON body: "+err.Error())
		return
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		badRequest(w, r, "the body must hold one JSON object")
		return
	}
	opts := submit.Defaults()
	if req.Mode != "" {
		opts.Mode = req.Mode
	}
	opts.RecheckKnown = req.RecheckKnown
	if req.MaxPages != nil {
		opts.MaxPages = *req.MaxPages
	}
	if req.MaxDepth != nil {
		opts.MaxDepth = *req.MaxDepth
	}
	if (req.MaxPages != nil && *req.MaxPages < 1) || (req.MaxDepth != nil && *req.MaxDepth < 0) {
		badRequest(w, r, "max_pages must be at least 1 and max_depth at least 0")
		return
	}

	// Neither check touches the database or the network. First refuse any
	// URL of a real site (enabled or not, alone or among local URLs), then
	// validate the submission as crawlctl does.
	for _, raw := range req.URLs {
		if site, _, err := s.Registry.ForURL(raw); err == nil && !site.Local {
			s.Logger.Warn("crawl submission refused: real site", "user", principalName(r), "site", site.Name)
			writeError(w, r, http.StatusForbidden, "real_site_refused", fmt.Sprintf(
				"site %q is a real website: API crawl submission is limited to approved local fixture sites; "+
					"an admin login does not authorize crawling a real site", site.Name))
			return
		}
	}
	site, urls, err := submit.Validate(s.Registry, req.URLs)
	if err != nil {
		badRequest(w, r, err.Error())
		return
	}
	if !site.Local { // unreachable after the loop above; kept as a second gate
		writeError(w, r, http.StatusForbidden, "real_site_refused", fmt.Sprintf("site %q is a real website", site.Name))
		return
	}
	if _, err := opts.Resolve(site, len(urls)); err != nil {
		badRequest(w, r, err.Error())
		return
	}
	crawlID, ids, _, _, err := submit.Crawl(r.Context(), s.Store, s.Registry, urls, opts)
	switch {
	case errors.Is(err, submit.ErrSiteStopped):
		writeError(w, r, http.StatusConflict, "site_stopped", err.Error())
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	s.Logger.Info("crawl submitted", "user", principalName(r), "crawl_id", crawlID, "site", site.Name, "seeds", len(ids))
	sum, err := s.Store.GetCrawlSummary(r.Context(), crawlID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	w.Header().Set("Location", "/crawls/"+strconv.FormatInt(crawlID, 10))
	writeJSON(w, r, http.StatusCreated, toCrawl(sum))
}

// listCrawls is GET /crawls (viewer): crawl runs, newest first.
func (s *server) listCrawls(w http.ResponseWriter, r *http.Request) {
	p, err := parsePagination(r)
	if err != nil {
		badRequest(w, r, err.Error())
		return
	}
	list, total, err := s.Store.ListCrawls(r.Context(), p.limit(), p.offset())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	resp := crawlList{pageMeta: p.meta(total), Items: make([]crawlResponse, len(list))}
	for i, c := range list {
		resp.Items[i] = toCrawl(c)
	}
	writeJSON(w, r, http.StatusOK, resp)
}

// getCrawl is GET /crawls/{id} (API-2, viewer): status, progress, the
// site's stop and the first errors.
func (s *server) getCrawl(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		badRequest(w, r, err.Error())
		return
	}
	sum, err := s.Store.GetCrawlSummary(r.Context(), id)
	if err != nil {
		s.notFoundOr(w, r, err, "crawl")
		return
	}
	resp := toCrawl(sum)
	stop, stopped, err := s.Store.ActiveSiteStop(r.Context(), sum.Site)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if stopped {
		resp.SiteStop = &siteStop{Kind: stop.Kind, Reason: stop.Reason, URL: stop.URL, StatusCode: stop.StatusCode, StoppedAt: stop.StoppedAt}
	}
	errs, total, err := s.Store.CrawlErrors(r.Context(), id, recentErrors, 0)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	resp.Errors = &crawlErrors{pageMeta: pageMeta{Page: 1, PageSize: recentErrors, Total: total}, Items: toCrawlErrors(errs)}
	writeJSON(w, r, http.StatusOK, resp)
}

// listCrawlErrors is GET /crawls/{id}/errors (viewer): every crawl URL of
// the crawl with an error, failed ones first.
func (s *server) listCrawlErrors(w http.ResponseWriter, r *http.Request) {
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
	if _, err := s.Store.GetCrawlSummary(r.Context(), id); err != nil {
		s.notFoundOr(w, r, err, "crawl")
		return
	}
	errs, total, err := s.Store.CrawlErrors(r.Context(), id, p.limit(), p.offset())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, crawlErrors{pageMeta: p.meta(total), Items: toCrawlErrors(errs)})
}

func principalName(r *http.Request) string {
	if p, ok := PrincipalFrom(r.Context()); ok {
		return p.User
	}
	return ""
}
