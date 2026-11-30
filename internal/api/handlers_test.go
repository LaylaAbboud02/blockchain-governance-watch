package api

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

func TestHealthReportsQueuesAndWorkers(t *testing.T) {
	a := newTestAPI(t, nil) // public even without accounts
	rec := a.do(t, "GET", "/health", "", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d %s", rec.Code, rec.Body)
	}
	h := decode[healthResponse](t, rec)
	if h.Status != "ok" || h.API != "ok" || h.Postgres.Status != "ok" || h.Redis.Status != "ok" {
		t.Errorf("statuses %+v", h)
	}
	// crawl: 3 pending + 1 scheduled + 2 retry waiting; crawl-browser empty.
	if h.QueueLength == nil || *h.QueueLength != 6 || h.Queues["crawl"].Waiting != 6 || h.Queues["crawl"].Active != 1 ||
		h.Queues["crawl"].Archived != 1 || h.Queues["crawl-browser"] == nil {
		t.Errorf("queues: length %v, %+v", h.QueueLength, h.Queues)
	}
	// Three live processes (the closed one is not counted) with 4+4+1
	// slots and one running task: processes, slots and tasks differ.
	if h.ActiveWorkers == nil || *h.ActiveWorkers != 3 || h.Workers.ConcurrencySlots != 9 || h.Workers.ActiveTasks != 1 {
		t.Errorf("workers: active %v, %+v", h.ActiveWorkers, h.Workers)
	}
	if b := h.Workers.ByQueue["crawl-browser"]; b.Processes != 1 || b.ConcurrencySlots != 1 {
		t.Errorf("browser workers %+v", b)
	}
	if h.CrawlBacklog == nil || h.CrawlBacklog.Pending != 2 || h.CrawlBacklog.Queued != 1 {
		t.Errorf("backlog %+v", h.CrawlBacklog)
	}
}

func TestHealthReportsUnavailableDependencies(t *testing.T) {
	a := newTestAPI(t, &testCreds)
	a.store.pingErr = errors.New("dial tcp 10.0.0.5:5432: connection refused")
	a.redisErr = errors.New("dial tcp 10.0.0.6:6379: i/o timeout")
	rec := a.do(t, "GET", "/health", "", "", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", rec.Code)
	}
	h := decode[healthResponse](t, rec)
	if h.Status != "degraded" || h.API != "ok" || h.Postgres.Status != "unavailable" || h.Redis.Status != "unavailable" {
		t.Errorf("statuses %+v", h)
	}
	if h.QueueLength != nil || h.Queues != nil || h.ActiveWorkers != nil || h.Workers != nil || h.CrawlBacklog != nil {
		t.Errorf("unknown values must be null: %s", rec.Body)
	}
	if strings.Contains(rec.Body.String(), "10.0.0") {
		t.Errorf("the public health check reveals addresses: %s", rec.Body)
	}

	// Redis answers a ping but the queue statistics fail: still unavailable.
	a.store.pingErr, a.redisErr = nil, nil
	a.inspector.err = errors.New("LOADING Redis is loading the dataset")
	h = decode[healthResponse](t, a.do(t, "GET", "/health", "", "", ""))
	if h.Redis.Status != "unavailable" || h.Postgres.Status != "ok" || h.QueueLength != nil || h.CrawlBacklog == nil {
		t.Errorf("inspector failure: %+v", h)
	}
}

func TestCreateCrawlAcceptsLocalSites(t *testing.T) {
	a := newTestAPI(t, &testCreds)
	rec := a.asAdmin(t, "POST", "/crawls",
		`{"urls":["http://fixture-server:8080/"],"mode":"incremental","max_pages":10,"max_depth":1}`)
	if rec.Code != http.StatusCreated || rec.Header().Get("Location") != "/crawls/7" {
		t.Fatalf("status %d, Location %q: %s", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
	c := decode[crawlResponse](t, rec)
	if c.ID != 7 || c.Progress.Total != 6 || c.Progress.Finished != 4 {
		t.Errorf("crawl %+v", c)
	}
	if got := a.store.created; len(got) != 1 || got[0][0] != "http://fixture-server:8080/" {
		t.Errorf("created %v", got)
	}
}

// TestCreateCrawlRefusesRealSites: an admin cannot start a crawl of a real
// site (bips.dev and bitcointalk.org, both enabled for crawlctl), alone or mixed with a
// local URL. Nothing is written and nothing else is called.
// TestCreateCrawlRecheckKnownIsExplicit (D-73): a crawl re-checks the
// site's known documents only when recheck_known is true, and only in
// incremental mode; a full crawl asking for it is refused, nothing written.
func TestCreateCrawlRecheckKnownIsExplicit(t *testing.T) {
	a := newTestAPI(t, &testCreds)
	for _, body := range []string{
		`{"urls":["http://fixture-server:8080/9/"],"mode":"incremental","max_depth":0}`,
		`{"urls":["http://fixture-server:8080/9/"],"mode":"incremental","max_depth":0,"recheck_known":false}`,
		`{"urls":["http://fixture-server:8080/"],"mode":"incremental","recheck_known":true}`,
	} {
		if rec := a.asAdmin(t, "POST", "/crawls", body); rec.Code != http.StatusCreated {
			t.Fatalf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if o := a.store.options; len(o) != 3 || o[0].RecheckKnown || o[1].RecheckKnown || !o[2].RecheckKnown {
		t.Errorf("recorded options %+v: want re-check only when explicitly requested", o)
	}
	rec := a.asAdmin(t, "POST", "/crawls", `{"urls":["http://fixture-server:8080/"],"mode":"full","recheck_known":true}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "incremental") {
		t.Errorf("full crawl with recheck_known: %d %s, want 400", rec.Code, rec.Body)
	}
	if rec := a.asAdmin(t, "POST", "/crawls", `{"urls":["https://bips.dev/"],"mode":"incremental","recheck_known":true}`); rec.Code != http.StatusForbidden {
		t.Errorf("real site with recheck_known: %d, want 403", rec.Code)
	}
	if n := a.store.creations(); n != 3 {
		t.Errorf("%d crawls created, want 3", n)
	}
}

func TestCreateCrawlRefusesRealSites(t *testing.T) {
	a := newTestAPI(t, &testCreds)
	for _, urls := range []string{
		`["https://bips.dev/"]`,
		`["https://bips.dev/9/"]`,
		`["https://bitcointalk.org/index.php?board=6.0"]`,
		`["http://fixture-server:8080/","https://bips.dev/9/"]`,
	} {
		rec := a.asAdmin(t, "POST", "/crawls", `{"urls":`+urls+`}`)
		if rec.Code != http.StatusForbidden || errorCode(t, rec) != "real_site_refused" {
			t.Errorf("%s: status %d %s, want 403 real_site_refused", urls, rec.Code, rec.Body)
		}
	}
	if n := a.store.creations(); n != 0 {
		t.Errorf("%d crawls created", n)
	}
}

func TestCreateCrawlValidation(t *testing.T) {
	a := newTestAPI(t, &testCreds)
	for body, want := range map[string]int{
		``:                                  http.StatusBadRequest,
		`{"urls":[]}`:                       http.StatusBadRequest,
		`{"urls":["https://example.org/"]}`: http.StatusBadRequest, // no such site
		`{"urls":["not a url"]}`:            http.StatusBadRequest,
		`{"urls":["http://fixture-server:8080/"],"mode":"weekly"}`:              http.StatusBadRequest,
		`{"urls":["http://fixture-server:8080/"],"max_pages":0}`:                http.StatusBadRequest,
		`{"urls":["http://fixture-server:8080/"],"max_depth":-1}`:               http.StatusBadRequest,
		`{"urls":["http://fixture-server:8080/"],"max_depth":99}`:               http.StatusBadRequest,
		`{"urls":["http://fixture-server:8080/"],"follow":true}`:                http.StatusBadRequest, // unknown field
		`{"urls":["http://fixture-server:8080/"]} {}`:                           http.StatusBadRequest,
		`{"urls":["http://fixture-server:8080/","http://fixture-server:8080"]}`: http.StatusBadRequest, // listed twice
	} {
		if rec := a.asAdmin(t, "POST", "/crawls", body); rec.Code != want {
			t.Errorf("%s: status %d %s, want %d", body, rec.Code, rec.Body, want)
		}
	}
	a.store.stopped = true
	if rec := a.asAdmin(t, "POST", "/crawls", `{"urls":["http://fixture-server:8080/"]}`); rec.Code != http.StatusConflict {
		t.Errorf("stopped site: status %d, want 409", rec.Code)
	}
	if n := a.store.creations(); n != 0 {
		t.Errorf("%d crawls created", n)
	}
}

func TestGetCrawlHasProgressStopAndErrors(t *testing.T) {
	a := newTestAPI(t, &testCreds)
	a.store.stopped = true
	c := decode[crawlResponse](t, a.asViewer(t, "GET", "/crawls/7", ""))
	if c.Progress.Done != 3 || c.Progress.Failed != 1 || c.Progress.Pending != 2 || c.LastActivityAt == nil {
		t.Errorf("progress %+v", c)
	}
	if c.SiteStop == nil || c.SiteStop.Kind != store.StopManual {
		t.Errorf("site stop %+v", c.SiteStop)
	}
	if c.Errors == nil || c.Errors.Total != 1 || c.Errors.PageSize != recentErrors || c.Errors.Items[0].Error != "HTTP 404" {
		t.Errorf("errors %+v", c.Errors)
	}
	for target, want := range map[string]int{"/crawls/404": 404, "/crawls/abc": 400, "/crawls/0": 400,
		"/crawls/404/errors": 404, "/crawls/7/errors?page_size=101": 400, "/crawls?page=0": 400} {
		if rec := a.asViewer(t, "GET", target, ""); rec.Code != want {
			t.Errorf("%s: %d, want %d", target, rec.Code, want)
		}
	}
}

func TestRawPageIsReturnedAsData(t *testing.T) {
	a := newTestAPI(t, &testCreds)
	html := `<html><script>alert(1)</script><img src="https://elsewhere.example/x.png"></html>`
	a.store.fetch = store.StoredFetch{ID: 3, PageID: 1, PageURL: "http://fixture-server:8080/9/", Site: "bips-fixtures",
		StatusCode: 200, FetchedAt: t0, ContentType: "text/html", Body: []byte(html), InitialBody: []byte("<html></html>"),
		Fetches: 1, BodyFetchID: 3}
	rec := a.asViewer(t, "GET", "/pages/1/raw", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("status %d, type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if strings.Contains(rec.Body.String(), "<script>") {
		t.Error("raw HTML appears unescaped in the response")
	}
	p := decode[rawPageResponse](t, rec)
	if p.Body == nil || p.Body.Encoding != "utf-8" || p.Body.Content != html || p.InitialBody == nil || p.NotModified {
		t.Errorf("raw page %+v", p)
	}

	// Bytes that are not UTF-8 (ISO-8859-1) are returned losslessly.
	latin1 := []byte{'c', 'a', 'f', 0xE9}
	a.store.fetch.Body, a.store.fetch.InitialBody = latin1, nil
	p = decode[rawPageResponse](t, a.asViewer(t, "GET", "/pages/1/raw", ""))
	if got, _ := base64.StdEncoding.DecodeString(p.Body.Content); p.Body.Encoding != "base64" || string(got) != string(latin1) || p.InitialBody != nil {
		t.Errorf("latin-1 body %+v", p.Body)
	}

	// A 304 has no body and points to the representation it confirmed.
	a.store.fetch = store.StoredFetch{ID: 9, PageID: 1, StatusCode: 304, FetchedAt: t0, Fetches: 2, BodyFetchID: 3}
	p = decode[rawPageResponse](t, a.asViewer(t, "GET", "/pages/1/raw?fetch_id=9", ""))
	if !p.NotModified || p.Body != nil || p.BodyFetchID == nil || *p.BodyFetchID != 3 {
		t.Errorf("304 %+v", p)
	}
	for target, want := range map[string]int{"/pages/404/raw": 404, "/pages/1/raw?fetch_id=x": 400, "/pages/x/raw": 400} {
		if rec := a.asViewer(t, "GET", target, ""); rec.Code != want {
			t.Errorf("%s: %d, want %d", target, rec.Code, want)
		}
	}
}

func TestDocumentEndpoints(t *testing.T) {
	a := newTestAPI(t, &testCreds)
	list := decode[documentList](t, a.asViewer(t, "GET", "/documents?site=bips-fixtures&page=1&page_size=5", ""))
	if list.Total != 2 || len(list.Items) != 2 || list.Items[0].VersionCount != 2 || !list.Items[0].IsLatest || list.PageSize != 5 {
		t.Errorf("list %+v", list)
	}
	d := decode[documentResponse](t, a.asViewer(t, "GET", "/documents/1", ""))
	if d.ID != 1 || len(d.Blocks) == 0 || d.Title == "" || d.ContentHash == "" || string(d.Fields) == "" {
		t.Errorf("document %+v", d)
	}
	v := decode[versionList](t, a.asViewer(t, "GET", "/documents/1/versions", ""))
	if v.Total != 2 || v.Items[0].Version != 1 || v.Items[0].IsLatest || !v.Items[1].IsLatest || v.URL == "" {
		t.Errorf("versions %+v", v)
	}
	for target, want := range map[string]int{"/documents?site=nope": 400, "/documents/404": 404,
		"/documents/1/versions/3": 404, "/documents/1/versions/0": 400, "/documents/404/versions": 404} {
		if rec := a.asViewer(t, "GET", target, ""); rec.Code != want {
			t.Errorf("%s: %d, want %d", target, rec.Code, want)
		}
	}
}

func TestSearchValidatesTheQuery(t *testing.T) {
	a := newTestAPI(t, &testCreds)
	for q, want := range map[string]int{
		"":                           400,
		"   ":                        400,
		strings.Repeat("a", 501):     400,
		"\xff\xfe":                   400,
		"a\x00b":                     400,
		`"soft fork" OR -segwit !@#`: 200,
		"<script>alert(1)</script>":  200,
		"'; DROP TABLE pages; --":    200,
	} {
		if rec := a.asViewer(t, "GET", "/search?q="+url.QueryEscape(q), ""); rec.Code != want {
			t.Errorf("q=%q: %d %s, want %d", q, rec.Code, rec.Body, want)
		}
	}
	// The query reaches the store unchanged (as a parameter), trimmed.
	a.asViewer(t, "GET", "/search?q="+url.QueryEscape("  '; DROP TABLE pages; --  ")+"&site=bips&all_versions=true&page=2&page_size=5", "")
	if got := a.store.searchArg; got.Text != "'; DROP TABLE pages; --" || got.Site != "bips" || !got.AllVersions ||
		got.Limit != 5 || got.Offset != 5 {
		t.Errorf("store query %+v", got)
	}
	for target := range map[string]bool{"/search?q=x&site=nope": true, "/search?q=x&all_versions=maybe": true, "/search?q=x&page_size=0": true} {
		if rec := a.asViewer(t, "GET", target, ""); rec.Code != 400 {
			t.Errorf("%s: %d, want 400", target, rec.Code)
		}
	}
}

func TestSearchSnippetsAreSegments(t *testing.T) {
	a := newTestAPI(t, &testCreds)
	a.store.hits = []store.SearchHit{{PageID: 1, URL: "u", Site: "bips", Version: 1, LatestVersion: 1, Title: "BIP 9",
		TitleHeadline: "BIP 9: " + store.HighlightStart + "Version" + store.HighlightStop + " bits",
		Headline:      "a <b>tag</b> and " + store.HighlightStart + "versions" + store.HighlightStop + " … more"}}
	r := decode[searchResponse](t, a.asViewer(t, "GET", "/search?q=version", ""))
	if r.Total != 1 || len(r.Items) != 1 {
		t.Fatalf("response %+v", r)
	}
	h := r.Items[0]
	if h.Snippet != "a <b>tag</b> and versions … more" {
		t.Errorf("snippet %q", h.Snippet)
	}
	want := []segment{{"a <b>tag</b> and ", false}, {"versions", true}, {" … more", false}}
	if len(h.SnippetSegments) != len(want) {
		t.Fatalf("segments %+v", h.SnippetSegments)
	}
	for i := range want {
		if h.SnippetSegments[i] != want[i] {
			t.Errorf("segment %d = %+v, want %+v", i, h.SnippetSegments[i], want[i])
		}
	}
	if len(h.TitleSegments) != 3 || !h.TitleSegments[1].Match || h.TitleSegments[1].Text != "Version" {
		t.Errorf("title segments %+v", h.TitleSegments)
	}
}

func TestHighlightSegments(t *testing.T) {
	for in, want := range map[string]string{
		"":         "",
		"plain":    "plain",
		"all":    "all",
		"x a b": "x a b", // unterminated: kept as a match
	} {
		if _, got := highlightSegments(in); got != want {
			t.Errorf("%q: plain %q, want %q", in, got, want)
		}
	}
}

// TestDLQRetryRefusesRealSites: the API's retry applies D-58 unchanged; a
// bips.dev entry is refused before any change (the fakes fail the test if
// the PostgreSQL or queue step is reached).
func TestDLQRetryRefusesRealSites(t *testing.T) {
	a := newTestAPI(t, &testCreds)
	rec := a.asAdmin(t, "POST", "/dlq/5/retry", "")
	if rec.Code != http.StatusConflict || errorCode(t, rec) != "not_eligible" ||
		!strings.Contains(rec.Body.String(), "real site") {
		t.Errorf("status %d %s, want 409 not_eligible (real site)", rec.Code, rec.Body)
	}
	if rec := a.asAdmin(t, "POST", "/dlq/6/retry", ""); rec.Code != http.StatusConflict {
		t.Errorf("no such task: %d, want 409", rec.Code)
	}
	l := decode[dlqResponse](t, a.asAdmin(t, "GET", "/dlq", ""))
	if l.Total != 1 || len(l.Items) != 1 || l.Items[0].Attempts != 4 || l.Items[0].Status != "consistent" ||
		l.Items[0].Row == nil || l.Items[0].Row.Site != "bips" {
		t.Errorf("DLQ %+v", l)
	}
}

func TestMeReturnsTheCallersRole(t *testing.T) {
	a := newTestAPI(t, &testCreds)
	for _, c := range []struct {
		rec  interface{ Result() *http.Response }
		user string
		role string
	}{
		{a.asAdmin(t, "GET", "/me", ""), testCreds.AdminUser, "admin"},
		{a.asViewer(t, "GET", "/me", ""), testCreds.ViewerUser, "viewer"},
	} {
		res := c.rec.Result()
		var me meResponse
		if err := json.NewDecoder(res.Body).Decode(&me); err != nil || res.StatusCode != http.StatusOK || me.User != c.user || me.Role != c.role {
			t.Errorf("GET /me: %d %+v %v, want %s/%s", res.StatusCode, me, err, c.user, c.role)
		}
	}
	if rec := a.do(t, "GET", "/me", testCreds.AdminUser, "wrong-password-123", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("wrong password: %d", rec.Code)
	}
}

func TestSitesListsRegistryWithStops(t *testing.T) {
	a := newTestAPI(t, &testCreds)
	l := decode[sitesResponse](t, a.asViewer(t, "GET", "/sites", ""))
	byName := map[string]siteInfo{}
	for _, s := range l.Items {
		byName[s.Name] = s
	}
	if f := byName["bips-fixtures"]; !f.Local || !f.FetchEnabled || !f.APICrawls || f.SiteStop != nil || f.DefaultMaxPages < 1 {
		t.Errorf("bips-fixtures %+v", f)
	}
	// Real sites are never offered for API crawls, enabled or not (D-68).
	for _, name := range []string{"bips", "bitcointalk"} {
		if s, ok := byName[name]; !ok || s.Local || s.APICrawls {
			t.Errorf("%s %+v", name, s)
		}
	}
	// Site C is enabled for crawlctl since D-75, and still not offered for
	// API crawls (checked above).
	if !byName["bitcointalk"].FetchEnabled || !byName["bips"].FetchEnabled {
		t.Errorf("bips %+v, bitcointalk %+v: both real sites are enabled (D-54, D-75)", byName["bips"], byName["bitcointalk"])
	}
	if l.MaxPages < 1 || l.MaxDepth < 1 || l.MaxURLs < 1 {
		t.Errorf("limits %+v", l)
	}
	a.store.stopped = true
	l = decode[sitesResponse](t, a.asViewer(t, "GET", "/sites", ""))
	for _, s := range l.Items {
		if s.SiteStop == nil || s.SiteStop.Reason != "test stop" {
			t.Errorf("%s: stop %+v", s.Name, s.SiteStop)
		}
	}
}
