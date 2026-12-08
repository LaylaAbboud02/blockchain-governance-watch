package webui

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// Test accounts of the fake API. Test-only values.
const (
	adminUser  = "ui-admin"
	adminPass  = "ui-admin-password-1"
	viewerUser = "ui-viewer"
	viewerPass = "ui-viewer-password-1"
)

// fakeAPI is a REST API stand-in: it checks HTTP Basic credentials and
// roles like the real API (D-65) and answers with canned JSON shaped like
// internal/api/openapi.json.
type fakeAPI struct {
	t  *testing.T
	mu sync.Mutex

	authNotConfigured bool // every protected route answers 503 auth_not_configured
	revoked           bool // every credential is refused (401)
	healthDown        bool // GET /health is unreachable (500 without API body)
	pgDown            bool // health degraded: PostgreSQL unavailable, values null
	crawlsFail        bool // GET /crawls answers 500 internal_error

	calls      []string // "METHOD /path?query user"
	lastBody   []byte
	searchHits []map[string]any
	searchTot  int
	document   map[string]any
	stopped    bool
	askJob     map[string]any // GET /ask/{id}
	graphDepth string         // depth of the last GET /graph/nodes/1/neighbors
	askEvents  string         // GET /ask/{id}/events body
	lastEvent  string         // Last-Event-ID the stream received
}

func newFakeAPI(t *testing.T) (*fakeAPI, *httptest.Server) {
	f := &fakeAPI{t: t}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeAPI) called(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func writeJSONT(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func apiErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSONT(w, status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	user, pass, hasAuth := r.BasicAuth()
	f.mu.Lock()
	f.calls = append(f.calls, r.Method+" "+r.URL.RequestURI()+" "+user)
	f.lastBody = body
	f.mu.Unlock()

	if r.URL.Path == "/health" {
		f.health(w)
		return
	}
	if f.authNotConfigured {
		apiErr(w, 503, "auth_not_configured", "API authentication is not configured")
		return
	}
	role := ""
	switch {
	case hasAuth && user == adminUser && pass == adminPass:
		role = "admin"
	case hasAuth && user == viewerUser && pass == viewerPass:
		role = "viewer"
	}
	if role == "" || f.revoked {
		w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
		apiErr(w, 401, "unauthorized", "missing or invalid credentials")
		return
	}
	admin := r.URL.Path == "/dlq" || strings.HasPrefix(r.URL.Path, "/dlq/") || (r.Method == "POST" && r.URL.Path == "/crawls")
	if admin && role != "admin" {
		apiErr(w, 403, "forbidden", "this operation needs the admin role")
		return
	}
	switch {
	case r.URL.Path == "/me":
		writeJSONT(w, 200, map[string]string{"user": user, "role": role})
	case r.URL.Path == "/sites":
		var stop any
		if f.stopped {
			stop = map[string]any{"kind": "robots", "reason": "robots.txt <b>disallows</b> everything", "stopped_at": "2026-11-30T10:00:00Z"}
		}
		writeJSONT(w, 200, map[string]any{"max_pages": 100000, "max_depth": 20, "max_urls": 1000, "items": []map[string]any{
			{"name": "bips", "base_url": "https://bips.dev/", "local": false, "fetch_enabled": true, "method": "http", "api_crawls": false, "default_max_pages": 300, "default_max_depth": 2, "site_stop": nil},
			{"name": "bips-fixtures", "base_url": "http://fixture-server:8080/", "local": true, "fetch_enabled": true, "method": "http", "api_crawls": true, "default_max_pages": 300, "default_max_depth": 1, "site_stop": stop},
		}})
	case r.URL.Path == "/crawls" && r.Method == "GET":
		if f.crawlsFail {
			apiErr(w, 500, "internal_error", "internal error; see the API log")
			return
		}
		writeJSONT(w, 200, map[string]any{"page": 1, "page_size": 10, "total": 1, "items": []map[string]any{fakeCrawl(7)}})
	case r.URL.Path == "/crawls" && r.Method == "POST":
		var req struct{ URLs []string }
		_ = json.Unmarshal(body, &req)
		for _, u := range req.URLs {
			if !strings.HasPrefix(u, "http://fixture-server:8080/") {
				apiErr(w, 403, "real_site_refused", "only local fixture sites")
				return
			}
		}
		writeJSONT(w, 201, fakeCrawl(42))
	case r.URL.Path == "/crawls/7" || r.URL.Path == "/crawls/42":
		writeJSONT(w, 200, fakeCrawl(7))
	case strings.HasSuffix(r.URL.Path, "/errors"):
		writeJSONT(w, 200, map[string]any{"page": 1, "page_size": 20, "total": 1, "items": []map[string]any{
			{"crawl_url_id": 3, "url": "http://fixture-server:8080/404/", "depth": 1, "state": "failed", "error": "HTTP 404 <script>alert(1)</script>", "updated_at": "2026-11-30T10:00:00Z"}}})
	case r.URL.Path == "/dlq":
		writeJSONT(w, 200, map[string]any{"page": 1, "page_size": 20, "total": 2, "items": []map[string]any{
			{"queue": "crawl", "task_id": "t3", "crawl_url_id": 3, "attempts": 4, "max_attempts": 4, "last_error": "HTTP 404", "archived_at": "2026-11-30T10:00:00Z", "status": "consistent", "note": "",
				"crawl_url": map[string]any{"crawl_id": 7, "site": "bips-fixtures", "url": "http://fixture-server:8080/404/", "state": "failed", "last_error": "HTTP 404"}},
			{"queue": "crawl", "task_id": "t9", "crawl_url_id": 9, "attempts": 4, "max_attempts": 4, "last_error": "HTTP 503", "archived_at": "2026-11-30T10:00:00Z", "status": "consistent", "note": "",
				"crawl_url": map[string]any{"crawl_id": 8, "site": "bips", "url": "https://bips.dev/9/", "state": "failed", "last_error": "HTTP 503"}},
		}})
	case r.URL.Path == "/dlq/3/retry":
		writeJSONT(w, 200, map[string]any{"crawl_url_id": 3, "crawl_id": 7, "url": "http://fixture-server:8080/404/", "site": "bips-fixtures", "state": "queued"})
	case r.URL.Path == "/dlq/9/retry":
		apiErr(w, 409, "not_eligible", "crawl URL 9 belongs to bips, a real site")
	case r.URL.Path == "/ask" && r.Method == "POST":
		var b map[string]any
		_ = json.Unmarshal(body, &b)
		if (b["mode"] != "rag" && b["mode"] != "graph") || b["question"] == "" {
			apiErr(w, 400, "invalid_request", "bad question")
			return
		}
		writeJSONT(w, 202, map[string]any{"job_id": 5, "kind": "ask", "status": "queued", "status_url": "/ask/5", "events_url": "/ask/5/events"})
	case r.URL.Path == "/ask/5/events":
		f.mu.Lock()
		f.lastEvent = r.Header.Get("Last-Event-ID")
		f.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, f.askEvents)
	case r.URL.Path == "/ask/5":
		writeJSONT(w, 200, f.askJob)
	case r.URL.Path == "/graph/nodes":
		if r.URL.Query().Get("q") == "" {
			apiErr(w, 400, "invalid_request", "q is required")
			return
		}
		writeJSONT(w, 200, map[string]any{"query": r.URL.Query().Get("q"), "nodes": []map[string]any{
			{"id": 1, "type": "Proposal", "key": "BIP-342", "name": "BIP 342", "url": "https://bips.dev/342/", "depth": 0}}})
	case r.URL.Path == "/graph/nodes/1/neighbors":
		f.mu.Lock()
		f.graphDepth = r.URL.Query().Get("depth")
		f.mu.Unlock()
		writeJSONT(w, 200, fakeSubgraph())
	case r.URL.Path == "/graph/nodes/404/neighbors":
		apiErr(w, 404, "not_found", "graph node not found")
	case r.URL.Path == "/search":
		if r.URL.Query().Get("q") == "bad(" {
			apiErr(w, 400, "invalid_request", "q must not contain a NUL character")
			return
		}
		hits := f.searchHits
		if hits == nil {
			hits = []map[string]any{}
		}
		writeJSONT(w, 200, map[string]any{"page": 1, "page_size": 10, "total": f.searchTot, "query": r.URL.Query().Get("q"),
			"site": r.URL.Query().Get("site"), "all_versions": r.URL.Query().Get("all_versions") == "true", "items": hits})
	case r.URL.Path == "/documents/1" || r.URL.Path == "/documents/1/versions/1" || r.URL.Path == "/documents/1/versions/2":
		d := map[string]any{}
		for k, v := range f.document {
			d[k] = v
		}
		if strings.HasSuffix(r.URL.Path, "/versions/1") {
			d["version"], d["is_latest"] = 1, false
		}
		writeJSONT(w, 200, d)
	case r.URL.Path == "/documents/1/versions":
		writeJSONT(w, 200, map[string]any{"page": 1, "page_size": 20, "total": 2, "document_id": 1, "url": "u", "site": "bips-fixtures", "items": []map[string]any{
			{"id": 1, "url": "u", "site": "bips-fixtures", "title": "BIP 9 (v1)", "version": 1, "version_count": 2, "is_latest": false, "content_hash": "aaaaaaaaaaaaaaaaaaaa", "crawled_at": "2026-11-29T10:00:00Z", "fetch_id": 5, "fields": map[string]any{}},
			{"id": 1, "url": "u", "site": "bips-fixtures", "title": "BIP 9", "version": 2, "version_count": 2, "is_latest": true, "content_hash": "bbbbbbbbbbbbbbbbbbbb", "crawled_at": "2026-11-30T10:00:00Z", "fetch_id": 6, "fields": map[string]any{}},
		}})
	case r.URL.Path == "/documents/404":
		apiErr(w, 404, "not_found", "document not found")
	case r.URL.Path == "/pages/1/raw":
		writeJSONT(w, 200, map[string]any{"page_id": 1, "url": "http://fixture-server:8080/9/", "site": "bips-fixtures", "fetch_id": 6, "crawl_id": 7, "crawl_url_id": 1,
			"status_code": 200, "fetched_at": "2026-11-30T10:00:00Z", "content_type": "text/html", "etag": "", "last_modified": "", "not_modified": false,
			"body":         map[string]any{"encoding": "utf-8", "size": 60, "content": `<html><script>alert("raw")</script><img src="https://evil.example/x.png"></html>`},
			"initial_body": nil, "fetch_count": 2, "body_fetch_id": 6})
	default:
		apiErr(w, 404, "not_found", "no such endpoint")
	}
}

func (f *fakeAPI) health(w http.ResponseWriter) {
	if f.healthDown {
		w.WriteHeader(500)
		return
	}
	if f.pgDown {
		writeJSONT(w, 503, map[string]any{"status": "degraded", "api": "ok",
			"postgres": map[string]string{"status": "unavailable", "error": "postgres is not reachable"},
			"redis":    map[string]string{"status": "ok"}, "queue_length": nil, "queues": nil, "active_workers": nil, "workers": nil, "crawl_backlog": nil})
		return
	}
	writeJSONT(w, 200, map[string]any{"status": "ok", "api": "ok", "postgres": map[string]string{"status": "ok"}, "redis": map[string]string{"status": "ok"},
		"queue_length": 17, "queues": map[string]any{"crawl": map[string]int{"waiting": 17, "active": 3, "archived": 2}, "crawl-browser": map[string]int{}},
		"active_workers": 2, "workers": map[string]any{"processes": 2, "concurrency_slots": 8, "active_tasks": 3,
			"by_queue": map[string]any{"crawl": map[string]int{"processes": 2, "concurrency_slots": 8, "active_tasks": 3}}},
		"crawl_backlog": map[string]int{"pending": 5, "queued": 4}})
}

func fakeCrawl(id int) map[string]any {
	return map[string]any{"id": id, "site": "bips-fixtures", "status": "running", "mode": "full", "max_pages": 300, "max_depth": 1,
		"created_at": "2026-11-30T10:00:00Z", "last_activity_at": "2026-11-30T10:01:00Z",
		"progress": map[string]int{"total": 10, "pending": 2, "queued": 3, "done": 4, "failed": 1, "finished": 5}}
}

// ui is a web UI under test with a cookie-jar client, a captured log and
// a controllable clock.
type ui struct {
	t      *testing.T
	srv    *Server
	ts     *httptest.Server
	api    *fakeAPI
	logs   *bytes.Buffer
	now    time.Time
	nowMu  sync.Mutex
	client *http.Client
}

func newUI(t *testing.T, opts ...func(*Options)) *ui {
	t.Helper()
	api, apiSrv := newFakeAPI(t)
	u := &ui{t: t, api: api, logs: &bytes.Buffer{}, now: time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)}
	o := Options{Logger: slog.New(slog.NewTextHandler(&syncWriter{w: u.logs}, nil)), APIBaseURL: apiSrv.URL,
		Now: func() time.Time { u.nowMu.Lock(); defer u.nowMu.Unlock(); return u.now }}
	for _, f := range opts {
		f(&o)
	}
	srv, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	u.srv = srv
	u.ts = httptest.NewServer(srv.Routes())
	t.Cleanup(u.ts.Close)
	u.client = u.newClient()
	return u
}

// newClient returns a browser-like client: cookies, no redirects followed.
func (u *ui) newClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (u *ui) advance(d time.Duration) {
	u.nowMu.Lock()
	u.now = u.now.Add(d)
	u.nowMu.Unlock()
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

type resp struct {
	Status   int
	Body     string
	Location string
	Header   http.Header
}

func (u *ui) do(c *http.Client, method, path string, form url.Values, hdr ...string) resp {
	u.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequest(method, u.ts.URL+path, body)
	if err != nil {
		u.t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	res, err := c.Do(req)
	if err != nil {
		u.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return resp{Status: res.StatusCode, Body: string(b), Location: res.Header.Get("Location"), Header: res.Header}
}

func (u *ui) get(path string) resp { return u.do(u.client, "GET", path, nil) }

var hiddenInput = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// csrfFrom returns the CSRF token of the first form on a page.
func csrfFrom(t *testing.T, body string) string {
	t.Helper()
	m := hiddenInput.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no CSRF token in page:\n%s", body)
	}
	return m[1]
}

// login logs the client in and returns the dashboard's CSRF token.
func (u *ui) login(c *http.Client, user, pass string) resp {
	u.t.Helper()
	page := u.do(c, "GET", "/login", nil)
	return u.do(c, "POST", "/login", url.Values{"username": {user}, "password": {pass}, "csrf": {csrfFrom(u.t, page.Body)}, "next": {"/"}})
}

func (u *ui) loginAs(role string) {
	u.t.Helper()
	user, pass := viewerUser, viewerPass
	if role == "admin" {
		user, pass = adminUser, adminPass
	}
	if r := u.login(u.client, user, pass); r.Status != http.StatusSeeOther || r.Location != "/" {
		u.t.Fatalf("login as %s: %d %s", role, r.Status, r.Location)
	}
}

// csrf returns the session's form token from the dashboard.
func (u *ui) csrf() string {
	u.t.Helper()
	return csrfFrom(u.t, u.get("/").Body)
}

// fakeSubgraph: BIP 342 depends on BIP 340, authored by a contributor.
func fakeSubgraph() map[string]any {
	return map[string]any{"seeds": []int{1}, "depth": 2, "truncated": false,
		"nodes": []map[string]any{
			{"id": 1, "type": "Proposal", "key": "BIP-342", "name": "BIP 342", "url": "https://bips.dev/342/", "depth": 0, "seed": true},
			{"id": 2, "type": "Proposal", "key": "BIP-340", "name": "BIP 340", "depth": 1},
			{"id": 3, "type": "Contributor", "key": "bip-author:jonas nick", "name": "Jonas <b>Nick</b>", "depth": 2}},
		"edges": []map[string]any{
			{"id": 9, "type": "DEPENDS_ON", "source": 1, "target": 2, "evidence_count": 1, "evidence": []map[string]any{
				{"url": "https://bips.dev/342/", "title": "BIP 342", "site": "bips", "document_id": 7, "version": 2, "source_kind": "structured_metadata",
					"method": "structured", "field_path": "requires[0]", "supporting_text": "340 <script>x</script>"}}},
			{"id": 10, "type": "AUTHORED", "source": 3, "target": 2, "evidence_count": 4, "evidence": []map[string]any{
				{"url": "javascript:alert(1)", "title": "BIP 340", "site": "bips", "document_id": 8, "version": 1, "source_kind": "structured_metadata",
					"method": "structured", "field_path": "authors[1]", "supporting_text": "Jonas Nick"}}}}}
}
