package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/hibiken/asynq"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/production"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

// Test accounts: generated for these tests only, never used anywhere else.
var testCreds = Credentials{
	AdminUser: "test-admin", AdminPassword: "admin-pass-for-tests",
	ViewerUser: "test-viewer", ViewerPassword: "viewer-pass-for-tests",
}

var t0 = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

// fakeStore answers every Store call from canned data and records the
// calls that write.
type fakeStore struct {
	mu        sync.Mutex
	pingErr   error
	created   [][]string // CreateCrawlWithURLs calls
	options   []store.CrawlOptions
	stopped   bool // ActiveSiteStop answers stopped
	fetch     store.StoredFetch
	searchArg store.SearchQuery
	hits      []store.SearchHit
}

func (f *fakeStore) Ping(context.Context) error { return f.pingErr }

func (f *fakeStore) GetBacklog(context.Context) (store.Backlog, error) {
	return store.Backlog{Pending: 2, Queued: 1}, f.pingErr
}

func (f *fakeStore) CreateCrawlWithURLs(_ context.Context, _ string, urls []string, opts store.CrawlOptions) (int64, []int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, urls)
	f.options = append(f.options, opts)
	ids := make([]int64, len(urls))
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	return 7, ids, nil
}

func (f *fakeStore) creations() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.created)
}

func (f *fakeStore) ActiveSiteStop(_ context.Context, site string) (store.SiteStop, bool, error) {
	if f.stopped {
		return store.SiteStop{Site: site, Kind: store.StopManual, Reason: "test stop", StoppedAt: t0}, true, nil
	}
	return store.SiteStop{}, false, nil
}

func crawlSummary(id int64) store.CrawlSummary {
	return store.CrawlSummary{ID: id, Site: production.DemoFixtureName, Status: "running", CreatedAt: t0,
		Options: store.CrawlOptions{Mode: store.ModeFull, MaxPages: 250, MaxDepth: 1},
		States:  map[string]int{store.StateDone: 3, store.StateFailed: 1, store.StatePending: 2}, LastActivityAt: t0.Add(time.Minute)}
}

func (f *fakeStore) ListCrawls(context.Context, int, int) ([]store.CrawlSummary, int, error) {
	return []store.CrawlSummary{crawlSummary(7), crawlSummary(6)}, 2, nil
}

func (f *fakeStore) GetCrawlSummary(_ context.Context, id int64) (store.CrawlSummary, error) {
	if id == 404 {
		return store.CrawlSummary{}, store.ErrNotFound
	}
	return crawlSummary(id), nil
}

func (f *fakeStore) CrawlErrors(context.Context, int64, int, int) ([]store.CrawlURLError, int, error) {
	return []store.CrawlURLError{{ID: 3, URL: "http://fixture-server:8080/9/", Depth: 1, State: "failed",
		Error: "HTTP 404", UpdatedAt: t0}}, 1, nil
}

func (f *fakeStore) GetFetch(_ context.Context, pageID, _ int64) (store.StoredFetch, error) {
	if pageID == 404 {
		return store.StoredFetch{}, store.ErrNotFound
	}
	return f.fetch, nil
}

func docVersion(id int64, version, latest int) store.DocumentVersion {
	return store.DocumentVersion{PageID: id, URL: "http://fixture-server:8080/9/", Site: production.DemoFixtureName,
		FirstSeenAt: t0, LastCrawledAt: t0, Version: version, LatestVersion: latest, Title: "BIP 9: Version bits",
		Fields: json.RawMessage(`{"bip":9,"status":"Final"}`), ContentHash: strings.Repeat("a", 64), FetchID: 11,
		CrawledAt: t0, CreatedAt: t0}
}

func (f *fakeStore) ListDocuments(context.Context, store.DocumentFilter, int, int) ([]store.DocumentVersion, int, error) {
	return []store.DocumentVersion{docVersion(1, 2, 2), docVersion(2, 1, 1)}, 2, nil
}

func (f *fakeStore) GetDocument(_ context.Context, id int64, version int) (store.DocumentVersion, error) {
	if id == 404 || version > 2 {
		return store.DocumentVersion{}, store.ErrNotFound
	}
	d := docVersion(id, max(version, 2), 2)
	d.Blocks = json.RawMessage(`[{"type":"heading","level":2,"text":"Abstract"},{"type":"table","header":["a"],"rows":[["1"]]}]`)
	return d, nil
}

func (f *fakeStore) ListVersions(_ context.Context, id int64, _, _ int) ([]store.DocumentVersion, int, error) {
	if id == 404 {
		return nil, 0, store.ErrNotFound
	}
	return []store.DocumentVersion{docVersion(id, 1, 2), docVersion(id, 2, 2)}, 2, nil
}

func (f *fakeStore) Search(_ context.Context, q store.SearchQuery) ([]store.SearchHit, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searchArg = q
	return f.hits, len(f.hits), nil
}

func (f *fakeStore) GetCrawlURL(_ context.Context, id int64) (store.CrawlURL, error) {
	return store.CrawlURL{ID: id, CrawlID: 7, Site: "bips", URL: "https://bips.dev/32/", State: store.StateFailed, LastError: "invalid document"}, nil
}

func (f *fakeStore) RequeueFailed(context.Context, int64) (store.Requeued, error) {
	return store.Requeued{}, errors.New("fakeStore: RequeueFailed must not be reached in unit tests")
}

// fakeInspector is a Redis-less Asynq inspector: one archived bips.dev task
// and three worker servers.
type fakeInspector struct {
	err     error
	servers []*asynq.ServerInfo
}

func (f *fakeInspector) Queues() ([]string, error) {
	return []string{queue.Name, queue.BrowserName}, f.err
}

func (f *fakeInspector) GetQueueInfo(q string) (*asynq.QueueInfo, error) {
	if q == queue.Name {
		return &asynq.QueueInfo{Queue: q, Pending: 3, Scheduled: 1, Retry: 2, Active: 1, Archived: 1}, f.err
	}
	return &asynq.QueueInfo{Queue: q}, f.err
}

func (f *fakeInspector) ListArchivedTasks(q string, _ ...asynq.ListOption) ([]*asynq.TaskInfo, error) {
	if q != queue.Name {
		return nil, nil
	}
	task, _ := queue.NewTask(5)
	return []*asynq.TaskInfo{{ID: queue.TaskID(5), Queue: q, Type: task.Type(), Payload: task.Payload(),
		State: asynq.TaskStateArchived, MaxRetry: 3, Retried: 3, LastErr: "invalid document", LastFailedAt: t0}}, f.err
}

func (f *fakeInspector) GetTaskInfo(q, id string) (*asynq.TaskInfo, error) {
	if q != queue.Name {
		return nil, asynq.ErrTaskNotFound
	}
	tasks, _ := f.ListArchivedTasks(q)
	if id != tasks[0].ID {
		return nil, asynq.ErrTaskNotFound
	}
	return tasks[0], nil
}

func (f *fakeInspector) DeleteTask(string, string) error {
	return errors.New("fakeInspector: DeleteTask must not be reached in unit tests")
}

func (f *fakeInspector) Servers() ([]*asynq.ServerInfo, error) { return f.servers, f.err }

type noEnqueue struct{}

func (noEnqueue) EnqueueContext(context.Context, *asynq.Task, ...asynq.Option) (*asynq.TaskInfo, error) {
	return nil, errors.New("noEnqueue: must not be reached in unit tests")
}

type testAPI struct {
	handler   http.Handler
	store     *fakeStore
	inspector *fakeInspector
	redisErr  error
}

func newTestAPI(t *testing.T, creds *Credentials) *testAPI {
	t.Helper()
	registry, err := production.Registry()
	if err != nil {
		t.Fatal(err)
	}
	var accounts Accounts
	if creds != nil {
		if accounts, err = NewAccounts(*creds); err != nil {
			t.Fatal(err)
		}
	}
	a := &testAPI{store: &fakeStore{}, inspector: &fakeInspector{servers: []*asynq.ServerInfo{
		{ID: "w1", Status: "active", Concurrency: 4, Queues: map[string]int{queue.Name: 1},
			ActiveWorkers: []*asynq.WorkerInfo{{Queue: queue.Name}}},
		{ID: "w2", Status: "active", Concurrency: 4, Queues: map[string]int{queue.Name: 1}},
		{ID: "b1", Status: "active", Concurrency: 1, Queues: map[string]int{queue.BrowserName: 1}},
		{ID: "gone", Status: "closed", Concurrency: 4, Queues: map[string]int{queue.Name: 1}},
	}}}
	a.handler = NewRouter(Deps{Store: a.store, Inspector: a.inspector, Enqueuer: noEnqueue{},
		RedisPing: func(context.Context) error { return a.redisErr }, Registry: registry, Accounts: accounts,
		MaxRetry: 3, TaskTimeouts: queue.NewTaskTimeouts(30*time.Second, time.Minute), AI: finishedAI(creds), Graph: &fakeGraph{}})
	return a
}

// do sends a request as user ("" = no credentials) and returns the response.
func (a *testAPI) do(t *testing.T, method, target, user, password, body string) *httptest.ResponseRecorder {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, rd)
	if user != "" {
		req.SetBasicAuth(user, password)
	}
	rec := httptest.NewRecorder()
	a.handler.ServeHTTP(rec, req)
	return rec
}

func (a *testAPI) asAdmin(t *testing.T, method, target, body string) *httptest.ResponseRecorder {
	return a.do(t, method, target, testCreds.AdminUser, testCreds.AdminPassword, body)
}

func (a *testAPI) asViewer(t *testing.T, method, target, body string) *httptest.ResponseRecorder {
	return a.do(t, method, target, testCreds.ViewerUser, testCreds.ViewerPassword, body)
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decoding %q: %v", rec.Body.String(), err)
	}
	return v
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	return decode[errorBody](t, rec).Error.Code
}

// route is one implemented endpoint with a request that reaches its handler.
type route struct {
	method, pattern, target, body string
	role                          Role
}

// routes are every protected route; TestRouteTableIsComplete keeps it in
// sync with the router.
var routes = []route{
	{"GET", "/openapi.json", "/openapi.json", "", RoleViewer},
	{"GET", "/me", "/me", "", RoleViewer},
	{"GET", "/sites", "/sites", "", RoleViewer},
	{"POST", "/crawls", "/crawls", `{"urls":["http://fixture-server:8080/"]}`, RoleAdmin},
	{"GET", "/crawls", "/crawls", "", RoleViewer},
	{"GET", "/crawls/{id}", "/crawls/7", "", RoleViewer},
	{"GET", "/crawls/{id}/errors", "/crawls/7/errors", "", RoleViewer},
	{"GET", "/pages/{id}/raw", "/pages/1/raw", "", RoleViewer},
	{"GET", "/documents", "/documents", "", RoleViewer},
	{"GET", "/documents/{id}", "/documents/1", "", RoleViewer},
	{"GET", "/documents/{id}/versions", "/documents/1/versions", "", RoleViewer},
	{"GET", "/documents/{id}/versions/{version}", "/documents/1/versions/1", "", RoleViewer},
	{"GET", "/search", "/search?q=bip", "", RoleViewer},
	{"GET", "/search/hybrid", "/search/hybrid?q=bip&wait=0", "", RoleViewer},
	{"GET", "/search/hybrid/{id}", "/search/hybrid/2", "", RoleViewer},
	{"POST", "/ask", "/ask", `{"question":"Who wrote BIP 341?"}`, RoleViewer},
	{"GET", "/ask/{id}", "/ask/1", "", RoleViewer},
	{"GET", "/ask/{id}/events", "/ask/1/events", "", RoleViewer},
	{"GET", "/graph/nodes", "/graph/nodes?q=taproot", "", RoleViewer},
	{"GET", "/graph/nodes/{id}/neighbors", "/graph/nodes/1/neighbors?depth=2", "", RoleViewer},
	{"GET", "/dlq", "/dlq", "", RoleAdmin},
	{"POST", "/dlq/{id}/retry", "/dlq/5/retry", "", RoleAdmin},
}

// TestRouteTableIsComplete: the table above is exactly the router's
// routes besides GET /health, so the auth tests below cover every route.
func TestRouteTableIsComplete(t *testing.T) {
	want := map[string]bool{"GET /health": true}
	for _, r := range routes {
		want[r.method+" "+r.pattern] = true
	}
	got := map[string]bool{}
	err := chi.Walk(newTestAPI(t, &testCreds).handler.(chi.Routes), func(method, pattern string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		got[method+" "+pattern] = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for k := range got {
		if !want[k] {
			t.Errorf("route %s is not in the test table", k)
		}
	}
	for k := range want {
		if !got[k] {
			t.Errorf("route %s is in the test table but not implemented", k)
		}
	}
}

// TestEveryRouteButHealthNeedsCredentials (T5-2): no credentials, a wrong
// password, an unknown user, a viewer password for the admin and a
// malformed header all get 401 with a Basic challenge, on every route.
func TestEveryRouteButHealthNeedsCredentials(t *testing.T) {
	a := newTestAPI(t, &testCreds)
	bad := []struct{ name, user, password string }{
		{"none", "", ""},
		{"wrong password", testCreds.AdminUser, "not-the-password"},
		{"unknown user", "someone", testCreds.AdminPassword},
		{"crossed accounts", testCreds.AdminUser, testCreds.ViewerPassword},
		{"empty password", testCreds.ViewerUser, ""},
	}
	for _, r := range routes {
		for _, b := range bad {
			req := httptest.NewRequest(r.method, r.target, strings.NewReader(r.body))
			if b.user != "" || b.password != "" {
				req.SetBasicAuth(b.user, b.password)
			}
			rec := httptest.NewRecorder()
			a.handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized || errorCode(t, rec) != "unauthorized" {
				t.Errorf("%s %s (%s): status %d %s, want 401", r.method, r.target, b.name, rec.Code, rec.Body)
			}
			if !strings.HasPrefix(rec.Header().Get("WWW-Authenticate"), "Basic ") {
				t.Errorf("%s %s (%s): no Basic challenge", r.method, r.target, b.name)
			}
		}
		req := httptest.NewRequest(r.method, r.target, nil)
		req.Header.Set("Authorization", "Bearer abc")
		rec := httptest.NewRecorder()
		a.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s with a bearer token: status %d, want 401", r.method, r.target, rec.Code)
		}
	}
	if rec := a.do(t, "GET", "/health", "", "", ""); rec.Code != http.StatusOK {
		t.Errorf("GET /health without credentials: %d, want 200", rec.Code)
	}
}

// TestRoles (T5-3, T5-4): a viewer gets 403 on every admin route and passes
// every viewer route; an admin passes every route.
func TestRoles(t *testing.T) {
	a := newTestAPI(t, &testCreds)
	for _, r := range routes {
		rec := a.asViewer(t, r.method, r.target, r.body)
		if r.role == RoleAdmin {
			if rec.Code != http.StatusForbidden || errorCode(t, rec) != "forbidden" {
				t.Errorf("viewer %s %s: status %d %s, want 403", r.method, r.target, rec.Code, rec.Body)
			}
		} else if rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
			t.Errorf("viewer %s %s: status %d, want access", r.method, r.target, rec.Code)
		}
		rec = a.asAdmin(t, r.method, r.target, r.body)
		if rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
			t.Errorf("admin %s %s: status %d %s, want access", r.method, r.target, rec.Code, rec.Body)
		}
	}
	// The viewer's refused POST /crawls wrote nothing; the admin's did.
	if n := a.store.creations(); n != 1 {
		t.Errorf("%d crawls created, want 1 (the admin's)", n)
	}
}

// TestMissingAuthConfigFailsClosed: without (complete) accounts every
// protected route answers 503, whatever credentials are sent, and the
// public health check still works.
func TestMissingAuthConfigFailsClosed(t *testing.T) {
	a := newTestAPI(t, nil)
	for _, r := range routes {
		for _, user := range []string{"", testCreds.AdminUser} {
			rec := a.do(t, r.method, r.target, user, testCreds.AdminPassword, r.body)
			if rec.Code != http.StatusServiceUnavailable || errorCode(t, rec) != "auth_not_configured" {
				t.Errorf("%s %s (user %q): status %d %s, want 503", r.method, r.target, user, rec.Code, rec.Body)
			}
		}
	}
	if a.store.creations() != 0 {
		t.Error("a crawl was created without authentication")
	}
	if rec := a.do(t, "GET", "/health", "", "", ""); rec.Code != http.StatusOK {
		t.Errorf("GET /health: %d, want 200", rec.Code)
	}
}

func TestNewAccountsRejectsIncompleteOrWeakSettings(t *testing.T) {
	ok := testCreds
	cases := map[string]func(c *Credentials){
		"nothing set":          func(c *Credentials) { *c = Credentials{} },
		"no viewer":            func(c *Credentials) { c.ViewerUser, c.ViewerPassword = "", "" },
		"no admin password":    func(c *Credentials) { c.AdminPassword = "" },
		"short password":       func(c *Credentials) { c.ViewerPassword = "short-pw" },
		"same user names":      func(c *Credentials) { c.ViewerUser = c.AdminUser },
		"names differ in case": func(c *Credentials) { c.ViewerUser = strings.ToUpper(c.AdminUser) },
		"same passwords":       func(c *Credentials) { c.ViewerPassword = c.AdminPassword },
		"colon in user name":   func(c *Credentials) { c.AdminUser = "ad:min" },
		"space around a name":  func(c *Credentials) { c.AdminUser = " admin" },
	}
	for name, change := range cases {
		c := ok
		change(&c)
		acc, err := NewAccounts(c)
		if !errors.Is(err, ErrAuthNotConfigured) || acc.Configured() {
			t.Errorf("%s: err = %v, configured %v; want ErrAuthNotConfigured", name, err, acc.Configured())
			continue
		}
		for _, secret := range []string{c.AdminPassword, c.ViewerPassword} {
			if secret != "" && strings.Contains(err.Error(), secret) {
				t.Errorf("%s: the error reveals a password: %v", name, err)
			}
		}
	}
	if acc, err := NewAccounts(ok); err != nil || !acc.Configured() {
		t.Errorf("valid credentials: %v", err)
	}
}

func TestResponsesAreDataOnly(t *testing.T) {
	a := newTestAPI(t, &testCreds)
	for _, target := range []string{"/health", "/nope"} {
		rec := a.asViewer(t, "GET", target, "")
		h := rec.Header()
		if h.Get("Content-Type") != "application/json" || h.Get("X-Content-Type-Options") != "nosniff" ||
			!strings.Contains(h.Get("Content-Security-Policy"), "sandbox") || h.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: headers %v", target, h)
		}
	}
	if rec := a.asViewer(t, "GET", "/nope", ""); rec.Code != http.StatusNotFound || errorCode(t, rec) != "not_found" {
		t.Errorf("unknown route: %d %s", rec.Code, rec.Body)
	}
	if rec := a.asViewer(t, "DELETE", "/crawls", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("DELETE /crawls: %d, want 405", rec.Code)
	}
}
