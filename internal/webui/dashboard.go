package webui

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
)

// dashboardCrawls is how many crawls the dashboard lists per page.
const dashboardCrawls = 10

// pollInterval is how often the dashboard and crawl pages refresh (UI-2).
const pollInterval = 4 * time.Second

// dashboardData is the live part of the dashboard. A section whose API
// call failed carries its error text and is shown as unavailable: no value
// is ever invented (shown as 0) for an unknown metric.
type dashboardData struct {
	Health     *healthData
	HealthErr  string
	QueueNames []string
	WorkerQs   []string
	Crawls     *crawlList
	CrawlsErr  string
	CrawlPager pager
	Sites      *siteList
	SitesErr   string
	Stops      []siteInfo
	DLQTotal   *int
	DLQErr     string
	IsAdmin    bool
	UpdatedAt  time.Time
}

// dashboardPage is the full page: the live part plus the admin crawl form.
type dashboardPage struct {
	Live          dashboardData
	LiveSrc       string
	PollMillis    int
	PollSeconds   int
	CrawlSites    []siteInfo
	DefaultURLs   string
	MaxPages      int
	MaxDepth      int
	MaxURLs       int
	CSRF          string
	SitesAreKnown bool
}

// loadDashboard calls the API concurrently: health, crawls, sites and, for
// admins, the size of the dead-letter queue. It returns an error only when
// the API refuses the session (401) or its accounts are not configured, so
// the caller can end the session or show the setup message.
func (s *Server) loadDashboard(r *http.Request, crawlsPage int) (dashboardData, error) {
	c := cred(r)
	d := dashboardData{IsAdmin: sessionFrom(r).IsAdmin(), UpdatedAt: time.Now().UTC()}
	var (
		wg                                   sync.WaitGroup
		health                               healthData
		crawls                               crawlList
		sites                                siteList
		dlq                                  dlqResponse
		healthErr, crawlErr, siteErr, dlqErr error
	)
	q := url.Values{"page": {strconv.Itoa(crawlsPage)}, "page_size": {strconv.Itoa(dashboardCrawls)}}
	wg.Go(func() { health, healthErr = s.api.health(r.Context()) })
	wg.Go(func() { crawlErr = s.api.get(r.Context(), c, "/crawls", q, &crawls) })
	wg.Go(func() { siteErr = s.api.get(r.Context(), c, "/sites", nil, &sites) })
	if d.IsAdmin {
		wg.Go(func() {
			dlqErr = s.api.get(r.Context(), c, "/dlq", url.Values{"page_size": {"1"}}, &dlq)
		})
	}
	wg.Wait()

	for _, err := range []error{crawlErr, siteErr, dlqErr} {
		if isAPIError(err, http.StatusUnauthorized, "") || isAPIError(err, http.StatusServiceUnavailable, "auth_not_configured") {
			return d, err
		}
	}
	if healthErr != nil {
		s.logger.Warn("dashboard: health unavailable", "error", healthErr)
		d.HealthErr = "The REST API is not reachable."
	} else {
		d.Health = &health
		for name := range health.Queues {
			d.QueueNames = append(d.QueueNames, name)
		}
		sort.Strings(d.QueueNames)
		if health.Workers != nil {
			for name := range health.Workers.ByQueue {
				d.WorkerQs = append(d.WorkerQs, name)
			}
			sort.Strings(d.WorkerQs)
		}
	}
	if crawlErr != nil {
		s.logger.Warn("dashboard: crawls unavailable", "error", crawlErr)
		d.CrawlsErr = sectionError(crawlErr)
	} else {
		d.Crawls = &crawls
		d.CrawlPager = newPager("/", nil, "crawls_page", crawlsPage, dashboardCrawls, crawls.Total)
	}
	if siteErr != nil {
		s.logger.Warn("dashboard: sites unavailable", "error", siteErr)
		d.SitesErr = sectionError(siteErr)
	} else {
		d.Sites = &sites
		for _, site := range sites.Items {
			if site.SiteStop != nil {
				d.Stops = append(d.Stops, site)
			}
		}
	}
	if d.IsAdmin {
		if dlqErr != nil {
			s.logger.Warn("dashboard: DLQ unavailable", "error", dlqErr)
			d.DLQErr = sectionError(dlqErr)
		} else {
			d.DLQTotal = &dlq.Total
		}
	}
	return d, nil
}

// sectionError is the text shown in a dashboard section whose data is
// unavailable.
func sectionError(err error) string {
	if errors.Is(err, errAPIUnavailable) {
		return "The REST API is not reachable."
	}
	var e *apiError
	if errors.As(err, &e) && e.Status == http.StatusInternalServerError {
		return "The API could not load this (PostgreSQL or Redis may be down)."
	}
	return "Unavailable."
}

// dashboard is GET / (both roles).
func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	crawlsPage := pageParam(r.URL.Query(), "crawls_page")
	live, err := s.loadDashboard(r, crawlsPage)
	if err != nil {
		s.apiFailed(w, r, err)
		return
	}
	src := "/live/dashboard"
	if crawlsPage > 1 {
		src += "?crawls_page=" + strconv.Itoa(crawlsPage)
	}
	p := dashboardPage{Live: live, LiveSrc: src, PollMillis: int(pollInterval.Milliseconds()),
		PollSeconds: int(pollInterval.Seconds()), CSRF: sessionFrom(r).CSRF}
	if live.Sites != nil {
		p.SitesAreKnown = true
		p.MaxPages, p.MaxDepth, p.MaxURLs = live.Sites.MaxPages, live.Sites.MaxDepth, live.Sites.MaxURLs
		for _, site := range live.Sites.Items {
			if site.APICrawls {
				p.CrawlSites = append(p.CrawlSites, site)
			}
		}
		if len(p.CrawlSites) > 0 {
			p.DefaultURLs = p.CrawlSites[0].BaseURL
		}
	}
	s.render(w, r, http.StatusOK, "dashboard", "Dashboard", "dashboard", p)
}

// dashboardLive is GET /live/dashboard: the live part as an HTML fragment
// for the page's polling script (rendered by the same escaped templates).
func (s *Server) dashboardLive(w http.ResponseWriter, r *http.Request) {
	live, err := s.loadDashboard(r, pageParam(r.URL.Query(), "crawls_page"))
	if err != nil {
		s.liveFailed(w, r, err)
		return
	}
	s.execute(w, r, http.StatusOK, "dashboard", "dashboard-live", live)
}

// liveFailed answers a polling request whose API call failed: 401 ends the
// session (the script then shows "session expired"); other failures 502.
func (s *Server) liveFailed(w http.ResponseWriter, r *http.Request, err error) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if isAPIError(err, http.StatusUnauthorized, "") {
		s.sessions.destroy(sessionFrom(r).ID)
		s.clearCookie(w, sessionCookieName, "/")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("session expired\n"))
		return
	}
	s.logger.Warn("live update failed", "path", r.URL.Path, "error", err)
	w.WriteHeader(http.StatusBadGateway)
	_, _ = w.Write([]byte("API unavailable\n"))
}

// crawlErrorsPageSize is how many URL errors a crawl page lists per page.
const crawlErrorsPageSize = 20

type crawlData struct {
	Crawl       crawl
	Errors      crawlErrors
	ErrorsPager pager
	UpdatedAt   time.Time
}

type crawlPageData struct {
	Live        crawlData
	LiveSrc     string
	PollMillis  int
	PollSeconds int
}

func (s *Server) loadCrawl(r *http.Request) (crawlData, error) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id < 1 {
		return crawlData{}, &apiError{Status: http.StatusNotFound, Code: "not_found"}
	}
	errorsPage := pageParam(r.URL.Query(), "errors_page")
	var d crawlData
	if err := s.api.get(r.Context(), cred(r), "/crawls/"+strconv.FormatInt(id, 10), nil, &d.Crawl); err != nil {
		return d, err
	}
	q := url.Values{"page": {strconv.Itoa(errorsPage)}, "page_size": {strconv.Itoa(crawlErrorsPageSize)}}
	if err := s.api.get(r.Context(), cred(r), fmt.Sprintf("/crawls/%d/errors", id), q, &d.Errors); err != nil {
		return d, err
	}
	d.ErrorsPager = newPager(fmt.Sprintf("/crawls/%d", id), nil, "errors_page", errorsPage, crawlErrorsPageSize, d.Errors.Total)
	d.UpdatedAt = time.Now().UTC()
	return d, nil
}

// crawlPage is GET /crawls/{id}: one crawl's progress, site stop and
// errors, refreshed live.
func (s *Server) crawlPage(w http.ResponseWriter, r *http.Request) {
	d, err := s.loadCrawl(r)
	if err != nil {
		s.apiFailed(w, r, err)
		return
	}
	src := "/live" + r.URL.Path
	if r.URL.RawQuery != "" {
		src += "?" + url.Values{"errors_page": {strconv.Itoa(d.Errors.Page)}}.Encode()
	}
	s.render(w, r, http.StatusOK, "crawl", fmt.Sprintf("Crawl %d", d.Crawl.ID), "dashboard",
		crawlPageData{Live: d, LiveSrc: src, PollMillis: int(pollInterval.Milliseconds()), PollSeconds: int(pollInterval.Seconds())})
}

// crawlLive is GET /live/crawls/{id}.
func (s *Server) crawlLive(w http.ResponseWriter, r *http.Request) {
	d, err := s.loadCrawl(r)
	if err != nil {
		s.liveFailed(w, r, err)
		return
	}
	s.execute(w, r, http.StatusOK, "crawl", "crawl-live", d)
}

// createCrawl is POST /crawls (admin): a crawl of a local fixture site
// through POST /crawls of the API, which refuses every real site (D-68).
func (s *Server) createCrawl(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	if !s.checkCSRF(w, r) {
		return
	}
	sess := sessionFrom(r)
	req := createCrawlRequest{Mode: r.PostFormValue("mode"), RecheckKnown: r.PostFormValue("recheck_known") == "true"}
	for _, line := range strings.Split(r.PostFormValue("urls"), "\n") {
		if u := strings.TrimSpace(line); u != "" {
			req.URLs = append(req.URLs, u)
		}
	}
	fail := func(msg string) {
		s.sessions.setFlash(sess.ID, "error", msg)
		http.Redirect(w, r, "/#start-crawl", http.StatusSeeOther)
	}
	if len(req.URLs) == 0 {
		fail("Enter at least one seed URL.")
		return
	}
	for _, f := range []struct {
		name string
		dst  **int
	}{{"max_pages", &req.MaxPages}, {"max_depth", &req.MaxDepth}} {
		v := strings.TrimSpace(r.PostFormValue(f.name))
		if v == "" {
			continue // the site's default
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			fail(strings.ReplaceAll(f.name, "_", " ") + " must be a whole number.")
			return
		}
		*f.dst = &n
	}
	var created crawl
	err := s.api.post(r.Context(), cred(r), "/crawls", req, &created)
	var e *apiError
	switch {
	case err == nil:
		s.logger.Info("crawl started from the web UI", "user", sess.User, "crawl_id", created.ID, "site", created.Site)
		s.sessions.setFlash(sess.ID, "success", fmt.Sprintf("Crawl %d of %s started (%s mode).", created.ID, created.Site, created.Mode))
		http.Redirect(w, r, fmt.Sprintf("/crawls/%d", created.ID), http.StatusSeeOther)
	case isAPIError(err, http.StatusForbidden, "real_site_refused"):
		s.logger.Warn("real-site crawl refused", "user", sess.User)
		fail("Refused: only local fixture sites can be crawled from the web UI. Crawling a real website needs separate authorization and is not available here.")
	case errors.As(err, &e) && (e.Status == http.StatusBadRequest || e.Status == http.StatusConflict):
		fail("The crawl was not started: " + e.Message)
	default:
		s.apiFailed(w, r, err)
	}
}
