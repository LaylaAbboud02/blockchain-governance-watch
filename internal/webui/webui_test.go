package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestHealthzIsPublic(t *testing.T) {
	u := newUI(t)
	if r := u.get("/healthz"); r.Status != 200 || r.Body != "ok\n" {
		t.Errorf("healthz %d %q", r.Status, r.Body)
	}
}

func TestPrivatePagesNeedALogin(t *testing.T) {
	u := newUI(t)
	for _, p := range []string{"/", "/search?q=x", "/crawls/7", "/documents/1", "/documents/1/versions/1", "/pages/1/raw", "/dlq"} {
		r := u.get(p)
		if r.Status != http.StatusSeeOther || !strings.HasPrefix(r.Location, "/login") {
			t.Errorf("%s: %d %q, want a redirect to /login", p, r.Status, r.Location)
		}
	}
	for _, p := range []string{"/live/dashboard", "/live/crawls/7"} {
		if r := u.get(p); r.Status != http.StatusUnauthorized {
			t.Errorf("%s: %d, want 401", p, r.Status)
		}
	}
	for _, p := range []string{"/crawls", "/dlq/3/retry", "/logout"} {
		if r := u.do(u.client, "POST", p, url.Values{}); r.Status != http.StatusSeeOther || !strings.HasPrefix(r.Location, "/login") {
			t.Errorf("POST %s: %d %q", p, r.Status, r.Location)
		}
	}
	if n := u.api.called("POST"); n != 0 {
		t.Errorf("%d API POSTs without a session", n)
	}
	// After login, the original page is restored (next), never another origin.
	r := u.get("/search?q=taproot")
	if r.Location != "/login?next=%2Fsearch%3Fq%3Dtaproot" {
		t.Errorf("next: %q", r.Location)
	}
}

func TestLoginAsEachRole(t *testing.T) {
	for _, c := range []struct{ user, pass, role string }{{adminUser, adminPass, "admin"}, {viewerUser, viewerPass, "viewer"}} {
		t.Run(c.role, func(t *testing.T) {
			u := newUI(t)
			r := u.login(u.client, c.user, c.pass)
			if r.Status != http.StatusSeeOther || r.Location != "/" {
				t.Fatalf("login: %d %q %s", r.Status, r.Location, r.Body)
			}
			cookie := r.Header.Get("Set-Cookie")
			for _, want := range []string{sessionCookieName + "=", "HttpOnly", "SameSite=Lax", "Path=/"} {
				if !strings.Contains(strings.Join(r.Header.Values("Set-Cookie"), "\n"), want) {
					t.Errorf("Set-Cookie %q lacks %s", cookie, want)
				}
			}
			for _, h := range r.Header.Values("Set-Cookie") {
				if strings.Contains(h, c.pass) || strings.Contains(h, c.user) {
					t.Errorf("a cookie carries a credential: %q", h)
				}
			}
			if strings.Contains(cookie, "Secure") {
				t.Errorf("Secure cookie without WEB_COOKIE_SECURE: %q", cookie)
			}
			dash := u.get("/")
			if dash.Status != 200 || !strings.Contains(dash.Body, `<span class="role role-`+c.role+`">`) {
				t.Fatalf("dashboard %d", dash.Status)
			}
			adminBits := []string{`href="/dlq"`, `action="/crawls"`, "Start a crawl"}
			for _, s := range adminBits {
				if strings.Contains(dash.Body, s) != (c.role == "admin") {
					t.Errorf("%s: admin control %q shown = %v", c.role, s, c.role != "admin")
				}
			}
			if strings.Contains(dash.Body, c.pass) {
				t.Error("the page contains the password")
			}
		})
	}
}

func TestLoginFailures(t *testing.T) {
	u := newUI(t)
	r := u.login(u.client, adminUser, "wrong-password-123")
	if r.Status != http.StatusUnauthorized || !strings.Contains(r.Body, "Invalid user name or password") {
		t.Errorf("wrong password: %d", r.Status)
	}
	if r := u.login(u.client, "nobody", viewerPass); r.Status != http.StatusUnauthorized {
		t.Errorf("unknown user: %d", r.Status)
	}
	if u.srv.sessions.len() != 0 {
		t.Errorf("%d sessions after failed logins", u.srv.sessions.len())
	}
	if r := u.get("/"); r.Status != http.StatusSeeOther {
		t.Errorf("dashboard after failed login: %d", r.Status)
	}
	// Login CSRF: no token, a forged token, a token from another visitor.
	if r := u.do(u.client, "POST", "/login", url.Values{"username": {adminUser}, "password": {adminPass}}); r.Status != http.StatusForbidden {
		t.Errorf("no token: %d", r.Status)
	}
	if r := u.do(u.client, "POST", "/login", url.Values{"username": {adminUser}, "password": {adminPass}, "csrf": {"forged"}}); r.Status != http.StatusForbidden {
		t.Errorf("forged token: %d", r.Status)
	}
	other := u.newClient()
	token := csrfFrom(t, u.do(other, "GET", "/login", nil).Body)
	fresh := u.newClient() // has no login cookie of its own
	if r := u.do(fresh, "POST", "/login", url.Values{"username": {adminUser}, "password": {adminPass}, "csrf": {token}}); r.Status != http.StatusForbidden {
		t.Errorf("token without its cookie: %d", r.Status)
	}
	// Cross-origin form posts are refused before the handler.
	page := u.do(u.client, "GET", "/login", nil)
	if r := u.do(u.client, "POST", "/login", url.Values{"username": {adminUser}, "password": {adminPass}, "csrf": {csrfFrom(t, page.Body)}},
		"Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example"); r.Status != http.StatusForbidden {
		t.Errorf("cross-site login: %d", r.Status)
	}
	if n := u.api.called("GET /me " + adminUser); n != 1 {
		t.Errorf("API checked admin credentials %d times; refused forms must not reach the API", n)
	}
	if strings.Contains(u.logs.String(), "wrong-password-123") || strings.Contains(u.logs.String(), adminPass) {
		t.Error("a password was logged")
	}
}

func TestLoginRequiresHTTPSOffLocalhost(t *testing.T) {
	u := newUI(t)
	h := u.srv.Routes()
	get := httptest.NewRequest("GET", "http://ui.example.org/login", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, get)
	if !strings.Contains(rec.Body.String(), "WEB_COOKIE_SECURE=true") {
		t.Error("no HTTPS warning on a non-loopback host")
	}
	nonce := ""
	for _, c := range rec.Result().Cookies() {
		if c.Name == loginCookieName {
			nonce = c.Value
		}
	}
	post := httptest.NewRequest("POST", "http://ui.example.org/login", strings.NewReader(url.Values{
		"username": {adminUser}, "password": {adminPass}, "csrf": {u.srv.login.sign(nonce)}}.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.AddCookie(&http.Cookie{Name: loginCookieName, Value: nonce})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, post)
	if rec.Code != http.StatusForbidden || u.api.called("GET /me "+adminUser) != 0 {
		t.Errorf("plain-HTTP login on a remote host: %d", rec.Code)
	}

	// With WEB_COOKIE_SECURE the cookie is Secure and remote hosts are allowed.
	s := newUI(t, func(o *Options) { o.CookieSecure = true })
	r := s.login(s.client, viewerUser, viewerPass)
	if r.Status != http.StatusSeeOther || !strings.Contains(strings.Join(r.Header.Values("Set-Cookie"), ";"), "Secure") {
		t.Errorf("secure login: %d %v", r.Status, r.Header.Values("Set-Cookie"))
	}
}

func TestMissingAPIAccountsShowSetup(t *testing.T) {
	u := newUI(t)
	u.api.authNotConfigured = true
	page := u.get("/login")
	if page.Status != 200 || !strings.Contains(page.Body, "Setup needed") || !strings.Contains(page.Body, "API_ADMIN_PASSWORD") {
		t.Errorf("login page: %d", page.Status)
	}
	r := u.do(u.client, "POST", "/login", url.Values{"username": {adminUser}, "password": {adminPass}, "csrf": {csrfFrom(t, page.Body)}})
	if r.Status != http.StatusServiceUnavailable || !strings.Contains(r.Body, "Setup needed") {
		t.Errorf("login: %d", r.Status)
	}
	// Accounts removed while logged in: the next page explains the setup.
	u.api.authNotConfigured = false
	u.loginAs("viewer")
	u.api.authNotConfigured = true
	if r := u.get("/"); r.Status != http.StatusServiceUnavailable || !strings.Contains(r.Body, "not configured") {
		t.Errorf("dashboard: %d", r.Status)
	}
}

func TestSessionExpiryAndLogout(t *testing.T) {
	u := newUI(t)
	u.loginAs("viewer")
	u.advance(DefaultSessionIdle - time.Minute)
	if r := u.get("/"); r.Status != 200 {
		t.Fatalf("within idle limit: %d", r.Status)
	}
	u.advance(DefaultSessionIdle + time.Second)
	if r := u.get("/live/dashboard"); r.Status != http.StatusUnauthorized {
		t.Errorf("live after idle timeout: %d", r.Status)
	}
	if r := u.get("/"); r.Status != http.StatusSeeOther || !strings.HasPrefix(r.Location, "/login") {
		t.Errorf("page after idle timeout: %d %q", r.Status, r.Location)
	}

	// Absolute lifetime, even when active.
	u.loginAs("viewer")
	for i := 0; i < int(DefaultSessionMaxAge/(20*time.Minute))+1; i++ {
		u.advance(20 * time.Minute)
		u.get("/live/dashboard")
	}
	if r := u.get("/"); r.Status != http.StatusSeeOther {
		t.Errorf("after the absolute lifetime: %d", r.Status)
	}

	// Logout needs the CSRF token, then ends the session on the server.
	u.loginAs("admin")
	token := u.csrf()
	stolen := u.client.Jar.Cookies(mustURL(t, u.ts.URL))
	if r := u.do(u.client, "POST", "/logout", url.Values{}); r.Status != http.StatusForbidden {
		t.Errorf("logout without token: %d", r.Status)
	}
	if r := u.do(u.client, "POST", "/logout", url.Values{"csrf": {token}}); r.Status != http.StatusSeeOther || r.Location != "/login?reason=logged_out" {
		t.Errorf("logout: %d %q", r.Status, r.Location)
	}
	// The old session cookie no longer works.
	replay := u.newClient()
	replay.Jar.SetCookies(mustURL(t, u.ts.URL), stolen)
	if r := u.do(replay, "GET", "/", nil); r.Status != http.StatusSeeOther {
		t.Errorf("replayed cookie after logout: %d", r.Status)
	}
	if u.srv.sessions.len() != 0 {
		t.Errorf("%d sessions left", u.srv.sessions.len())
	}
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestSessionStoreIsBounded(t *testing.T) {
	now := time.Now()
	st := newSessionStore(time.Hour, time.Hour, 3, func() time.Time { return now })
	var ids []string
	for i := range 5 {
		v, err := st.create("u", "p", RoleViewer)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, v.ID)
		if i == 2 {
			st.get(ids[0]) // keep the first one recently used
		}
	}
	if st.len() != 3 {
		t.Fatalf("%d sessions, want 3", st.len())
	}
	if _, ok := st.get(ids[0]); !ok {
		t.Error("the recently used session was evicted")
	}
	if _, ok := st.get(ids[1]); ok {
		t.Error("the least recently used session was kept")
	}
	if len(ids[4]) < 40 || ids[3] == ids[4] {
		t.Errorf("session IDs %q", ids[3:])
	}
}

func TestAPIRevokingCredentialsEndsTheSession(t *testing.T) {
	u := newUI(t)
	u.loginAs("viewer")
	u.api.revoked = true
	if r := u.get("/live/dashboard"); r.Status != http.StatusUnauthorized {
		t.Errorf("live: %d", r.Status)
	}
	u.api.revoked = false
	if r := u.get("/"); r.Status != http.StatusSeeOther {
		t.Errorf("the session survived a 401 from the API: %d", r.Status)
	}
	u.loginAs("viewer")
	u.api.revoked = true
	if r := u.get("/search?q=x"); r.Status != http.StatusSeeOther || r.Location != "/login?reason=revoked" {
		t.Errorf("page: %d %q", r.Status, r.Location)
	}
}

func TestViewerIsRefusedAdminActions(t *testing.T) {
	u := newUI(t)
	u.loginAs("viewer")
	token := u.csrf()
	for _, c := range []struct{ method, path string }{{"GET", "/dlq"}, {"POST", "/crawls"}, {"POST", "/dlq/3/retry"}} {
		var form url.Values
		if c.method == "POST" {
			form = url.Values{"csrf": {token}, "urls": {"http://fixture-server:8080/"}}
		}
		if r := u.do(u.client, c.method, c.path, form); r.Status != http.StatusForbidden || !strings.Contains(r.Body, "admin role") {
			t.Errorf("%s %s: %d", c.method, c.path, r.Status)
		}
	}
	if n := u.api.called("POST") + u.api.called("GET /dlq"); n != 0 {
		t.Errorf("%d admin API calls for a viewer", n)
	}
}

func TestStateChangingFormsNeedCSRF(t *testing.T) {
	u := newUI(t)
	u.loginAs("admin")
	token := u.csrf()
	for _, p := range []string{"/crawls", "/dlq/3/retry"} {
		for _, tok := range []string{"", "wrong"} {
			if r := u.do(u.client, "POST", p, url.Values{"csrf": {tok}, "urls": {"http://fixture-server:8080/"}}); r.Status != http.StatusForbidden {
				t.Errorf("POST %s with token %q: %d", p, tok, r.Status)
			}
		}
		if r := u.do(u.client, "POST", p, url.Values{"csrf": {token}, "urls": {"http://fixture-server:8080/"}},
			"Sec-Fetch-Site", "cross-site"); r.Status != http.StatusForbidden {
			t.Errorf("cross-site POST %s: %d", p, r.Status)
		}
	}
	if n := u.api.called("POST"); n != 0 {
		t.Errorf("%d API POSTs from refused forms", n)
	}
}

func TestDashboardShowsLiveMetrics(t *testing.T) {
	u := newUI(t)
	u.loginAs("admin")
	r := u.get("/")
	for _, want := range []string{
		`data-live-src="/live/dashboard"`, `data-metric="queue-length">17<`, `data-metric="active-workers">2<`,
		"8 concurrency slots", "3 running tasks", "5 pending · 4 queued URLs", "<code>crawl</code>",
		`href="/crawls/7"`, "4 completed", "1 failed", "2 pending", "3 queued", "No site is stopped", `/static/app.js`,
	} {
		if !strings.Contains(r.Body, want) {
			t.Errorf("dashboard lacks %q", want)
		}
	}
	live := u.get("/live/dashboard")
	if live.Status != 200 || strings.Contains(live.Body, "<html") || !strings.Contains(live.Body, `data-metric="queue-length">17<`) {
		t.Errorf("live fragment %d", live.Status)
	}
	u.api.stopped = true
	live = u.get("/live/dashboard")
	if !strings.Contains(live.Body, "Site bips-fixtures is stopped") || !strings.Contains(live.Body, "robots.txt &lt;b&gt;disallows&lt;/b&gt;") {
		t.Errorf("site stop not shown (escaped):\n%s", live.Body)
	}
}

func TestDashboardNeverShowsUnavailableMetricsAsZero(t *testing.T) {
	u := newUI(t)
	u.loginAs("viewer")
	u.api.pgDown = true
	u.api.crawlsFail = true
	r := u.get("/live/dashboard")
	if r.Status != 200 {
		t.Fatalf("live: %d", r.Status)
	}
	for _, want := range []string{`<span class="status status-unavailable">unavailable</span>`, `data-metric="queue-length">unavailable<`,
		`data-metric="active-workers">unavailable<`, "Crawls are unavailable"} {
		if !strings.Contains(r.Body, want) {
			t.Errorf("degraded dashboard lacks %q", want)
		}
	}
	if strings.Contains(r.Body, `data-metric="queue-length">0<`) || strings.Contains(r.Body, "No crawl yet") {
		t.Error("an unavailable value is shown as zero or empty")
	}
	u.api.healthDown = true
	r = u.get("/live/dashboard")
	if !strings.Contains(r.Body, "The REST API is not reachable") || !strings.Contains(r.Body, "unavailable, not zero") {
		t.Errorf("API down:\n%s", r.Body)
	}
}

func TestAdminStartsALocalCrawl(t *testing.T) {
	u := newUI(t)
	u.loginAs("admin")
	page := u.get("/")
	if !strings.Contains(page.Body, "Local fixture sites only") || !strings.Contains(page.Body, "needs separate authorization") ||
		!strings.Contains(page.Body, "http://fixture-server:8080/") || strings.Contains(page.Body, "<code>https://bips.dev/</code> (bips)") {
		t.Error("the crawl form does not explain or restrict to local fixture sites")
	}
	token := csrfFrom(t, page.Body)
	r := u.do(u.client, "POST", "/crawls", url.Values{"csrf": {token}, "urls": {"http://fixture-server:8080/\n\n http://fixture-server:8080/9/ "},
		"mode": {"incremental"}, "max_pages": {"25"}, "max_depth": {""}})
	if r.Status != http.StatusSeeOther || r.Location != "/crawls/42" {
		t.Fatalf("submit: %d %q", r.Status, r.Location)
	}
	var sent map[string]any
	if err := json.Unmarshal(u.api.lastBody, &sent); err != nil {
		t.Fatal(err)
	}
	if got, _ := json.Marshal(sent); string(got) != `{"max_pages":25,"mode":"incremental","urls":["http://fixture-server:8080/","http://fixture-server:8080/9/"]}` {
		t.Errorf("API request %s", got)
	}
	// Targeted by default (no recheck_known above); the site-wide re-check
	// is an explicit opt-in checkbox (D-73).
	if !strings.Contains(page.Body, `name="recheck_known" value="true"`) || strings.Contains(page.Body, `name="recheck_known" value="true" id="recheck_known" checked`) {
		t.Error("the re-check option is missing or checked by default")
	}
	u.do(u.client, "POST", "/crawls", url.Values{"csrf": {token}, "urls": {"http://fixture-server:8080/"},
		"mode": {"incremental"}, "recheck_known": {"true"}})
	if err := json.Unmarshal(u.api.lastBody, &sent); err != nil || sent["recheck_known"] != true {
		t.Errorf("API request with the option: %s", u.api.lastBody)
	}
	crawlPage := u.get("/crawls/42")
	if !strings.Contains(crawlPage.Body, "Crawl 42 of bips-fixtures started (full mode).") {
		t.Errorf("no success message")
	}
	if !strings.Contains(crawlPage.Body, `data-live-src="/live/crawls/42"`) || !strings.Contains(crawlPage.Body, "HTTP 404 &lt;script&gt;") {
		t.Error("crawl page: no live source or unescaped error")
	}

	// Real sites are refused by the API; the UI explains it.
	r = u.do(u.client, "POST", "/crawls", url.Values{"csrf": {token}, "urls": {"https://bips.dev/9/"}})
	if r.Status != http.StatusSeeOther {
		t.Fatalf("real site: %d", r.Status)
	}
	if after := u.get("/"); !strings.Contains(after.Body, "only local fixture sites can be crawled") {
		t.Error("no refusal message for a real site")
	}
	if r := u.do(u.client, "POST", "/crawls", url.Values{"csrf": {token}, "urls": {"http://fixture-server:8080/"}, "max_pages": {"many"}}); r.Status != http.StatusSeeOther {
		t.Errorf("invalid number: %d", r.Status)
	}
	if after := u.get("/"); !strings.Contains(after.Body, "max pages must be a whole number") {
		t.Error("no validation message")
	}
}

func TestDLQListAndRetry(t *testing.T) {
	u := newUI(t)
	u.loginAs("admin")
	page := u.get("/dlq")
	if page.Status != 200 || !strings.Contains(page.Body, `action="/dlq/3/retry"`) || strings.Contains(page.Body, `action="/dlq/9/retry"`) ||
		!strings.Contains(page.Body, "Real website") || !strings.Contains(page.Body, "4/4") {
		t.Fatalf("DLQ page %d:\n%s", page.Status, page.Body)
	}
	token := csrfFrom(t, page.Body)
	if r := u.do(u.client, "POST", "/dlq/3/retry", url.Values{"csrf": {token}}); r.Status != http.StatusSeeOther || r.Location != "/dlq" {
		t.Fatalf("retry: %d %q", r.Status, r.Location)
	}
	if !strings.Contains(u.get("/dlq").Body, "Job 3 queued again (crawl 7)") {
		t.Error("no success message")
	}
	// A forged retry of a real-site job is still refused by the API.
	u.do(u.client, "POST", "/dlq/9/retry", url.Values{"csrf": {token}})
	if !strings.Contains(u.get("/dlq").Body, "Not retried: crawl URL 9 belongs to bips") {
		t.Error("no refusal message")
	}
}

func TestSearchShowsHighlightsFiltersAndPages(t *testing.T) {
	u := newUI(t)
	u.loginAs("viewer")
	u.api.searchTot = 23
	u.api.searchHits = []map[string]any{{
		"document_id": 1, "url": "http://fixture-server:8080/9/", "site": "bips-fixtures", "version": 1, "latest_version": 2,
		"title": "BIP 9", "crawled_at": "2026-11-30T10:00:00Z", "rank": 0.5, "snippet": "",
		"title_segments":   []map[string]any{{"text": "BIP 9: ", "match": false}, {"text": "Version", "match": true}},
		"snippet_segments": []map[string]any{{"text": "<img src=x onerror=alert(1)> soft ", "match": false}, {"text": "forks", "match": true}},
	}}
	r := u.get("/search?q=soft+forks&site=bips-fixtures&all_versions=1&page=2")
	if r.Status != 200 {
		t.Fatalf("search %d", r.Status)
	}
	for _, want := range []string{
		"BIP 9: <mark>Version</mark>", "&lt;img src=x onerror=alert(1)&gt; soft <mark>forks</mark>",
		`href="/documents/1/versions/1"`, "latest is 2", "local fixture", "23 results",
		`href="/search?all_versions=1&amp;page=3&amp;q=soft&#43;forks&amp;site=bips-fixtures"`,
		`href="/search?all_versions=1&amp;q=soft&#43;forks&amp;site=bips-fixtures"`,
		`<option value="bips-fixtures" selected>`, `name="all_versions" value="1" checked`,
	} {
		if !strings.Contains(r.Body, want) {
			t.Errorf("search page lacks %q", want)
		}
	}
	if strings.Contains(r.Body, "<img src=x") {
		t.Error("snippet HTML was not escaped")
	}
	if n := u.api.called("GET /search?all_versions=true&page=2&page_size=10&q=soft+forks&site=bips-fixtures"); n != 1 {
		t.Errorf("API search calls: %v", u.api.calls)
	}
	u.api.searchHits, u.api.searchTot = nil, 0
	if r := u.get("/search?q=nothing"); !strings.Contains(r.Body, "No documents match") {
		t.Error("no empty state")
	}
	if r := u.get("/search?q=bad("); r.Status != 400 || !strings.Contains(r.Body, "must not contain a NUL") {
		t.Errorf("invalid query: %d", r.Status)
	}
	if r := u.get("/search"); r.Status != 200 || !strings.Contains(r.Body, "Enter keywords") || u.api.called("GET /search?q=&") != 0 {
		t.Error("empty query state")
	}
}

func TestDocumentPageRendersStructureSafely(t *testing.T) {
	u := newUI(t)
	u.loginAs("viewer")
	u.api.document = map[string]any{
		"id": 1, "url": "javascript:alert(1)", "site": "bips-fixtures", "title": "BIP 9 <script>alert('t')</script>",
		"version": 2, "version_count": 2, "is_latest": true, "content_hash": "bbbbbbbbbbbbbbbbbbbb", "crawled_at": "2026-11-30T10:00:00Z",
		"fetch_id": 6, "fields": map[string]any{"status": "Final", "bip_number": 9, "authors": []string{"A <a@b>"}},
		"first_seen_at": "2026-11-29T10:00:00Z", "last_crawled_at": "2026-11-30T10:00:00Z", "created_at": "2026-11-30T10:00:00Z",
		"blocks": []map[string]any{
			{"type": "heading", "level": 1, "text": "Abstract"},
			{"type": "paragraph", "text": "Soft forks <iframe src=//evil.example></iframe>"},
			{"type": "list", "ordered": true, "items": []string{"one", "two"}},
			{"type": "table", "header": []string{"Name", "Bit"}, "rows": [][]string{{"csv", "0"}}},
			{"type": "quote", "text": "quoted"},
			{"type": "code", "text": "if (a < b) { run(); }"},
			{"type": "heading", "level": 3, "text": "Deployment"},
		},
	}
	r := u.get("/documents/1")
	if r.Status != 200 {
		t.Fatalf("document %d", r.Status)
	}
	for _, want := range []string{
		"<h2>Abstract</h2>", "<h4>Deployment</h4>", "<ol><li>one</li><li>two</li></ol>", `<th scope="col">Bit</th>`, "<td>csv</td>",
		"<blockquote>quoted</blockquote>", "if (a &lt; b) { run(); }", "&lt;iframe src=//evil.example&gt;", "BIP 9 &lt;script&gt;",
		"Local fixture", "2 of 2", "(latest)", `href="/documents/1/versions/1"`, `href="/pages/1/raw?fetch_id=6"`,
		"<dt>bip number</dt><dd>9</dd>", "<dt>authors</dt><dd>A &lt;a@b&gt;</dd>",
	} {
		if !strings.Contains(r.Body, want) {
			t.Errorf("document lacks %q", want)
		}
	}
	if strings.Contains(r.Body, `href="javascript:`) || strings.Contains(r.Body, "<iframe") || strings.Contains(r.Body, "<script>alert") {
		t.Error("unsafe content reached the page")
	}
	// A safe source URL is a link that sends no referrer.
	u.api.document["url"] = "https://bips.dev/9/"
	if r := u.get("/documents/1"); !strings.Contains(r.Body, `<a href="https://bips.dev/9/" rel="noopener noreferrer nofollow">`) {
		t.Error("no safe source link")
	}
	old := u.get("/documents/1/versions/1")
	if !strings.Contains(old.Body, "an older stored version") || !strings.Contains(old.Body, `aria-current="page">v1`) {
		t.Errorf("historical version page:\n%s", old.Body)
	}
	if r := u.get("/documents/404"); r.Status != 404 {
		t.Errorf("missing document: %d", r.Status)
	}
	if n := u.api.called("GET /documents/1/versions/1 "); n != 1 {
		t.Errorf("historical version calls %d", n)
	}
}

// TestRemovedDocumentIsFlagged: a removed page (T4-10, D-73) shows its
// removal evidence while its content and version history stay visible.
func TestRemovedDocumentIsFlagged(t *testing.T) {
	u := newUI(t)
	u.loginAs("viewer")
	u.api.document = map[string]any{
		"id": 1, "url": "https://bips.dev/9/", "site": "bips-fixtures", "title": "BIP 9",
		"version": 2, "version_count": 2, "is_latest": true, "content_hash": "bbbbbbbbbbbbbbbbbbbb", "crawled_at": "2026-11-30T10:00:00Z",
		"fetch_id": 6, "fields": map[string]any{}, "removed": true, "removed_at": "2026-12-01T09:30:00Z", "removed_fetch_id": 9,
		"first_seen_at": "2026-11-29T10:00:00Z", "last_crawled_at": "2026-12-01T09:30:00Z", "created_at": "2026-11-30T10:00:00Z",
		"blocks": []map[string]any{{"type": "paragraph", "text": "Still readable"}},
	}
	r := u.get("/documents/1")
	if r.Status != 200 {
		t.Fatalf("document %d", r.Status)
	}
	for _, want := range []string{`id="removed-banner"`, "Removed from the source site", `href="/pages/1/raw?fetch_id=9"`,
		"Still readable", "Version history", `href="/documents/1/versions/1"`} {
		if !strings.Contains(r.Body, want) {
			t.Errorf("removed document lacks %q", want)
		}
	}
	u.api.document["removed"], u.api.document["removed_at"], u.api.document["removed_fetch_id"] = false, nil, nil
	if r := u.get("/documents/1"); strings.Contains(r.Body, "removed-banner") {
		t.Error("a present document is flagged removed")
	}
}

func TestRawHTMLIsShownAsText(t *testing.T) {
	u := newUI(t)
	u.loginAs("viewer")
	r := u.get("/pages/1/raw?fetch_id=6")
	if r.Status != 200 || !strings.Contains(r.Body, "&lt;script&gt;alert(&#34;raw&#34;)&lt;/script&gt;") || strings.Contains(r.Body, `<img src="https://evil`) {
		t.Errorf("raw page %d:\n%s", r.Status, r.Body)
	}
	if !strings.Contains(r.Header.Get("Content-Security-Policy"), "img-src 'self'") || r.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Error("security headers missing")
	}
	if r := u.get("/pages/1/raw?fetch_id=x"); r.Status != 400 {
		t.Errorf("bad fetch id: %d", r.Status)
	}
}

func TestCredentialsNeverLeak(t *testing.T) {
	u := newUI(t)
	u.loginAs("admin")
	var bodies strings.Builder
	for _, p := range []string{"/", "/live/dashboard", "/dlq", "/search?q=x", "/crawls/7", "/pages/1/raw"} {
		r := u.get(p)
		bodies.WriteString(r.Body)
		for k, v := range r.Header {
			bodies.WriteString(k + strings.Join(v, ""))
		}
	}
	for _, secret := range []string{adminPass, viewerPass, "Basic "} {
		if strings.Contains(bodies.String(), secret) {
			t.Errorf("a page or header contains %q", secret)
		}
		if strings.Contains(u.logs.String(), secret) {
			t.Errorf("the log contains %q", secret)
		}
	}
	for _, c := range u.api.calls {
		if strings.Contains(c, adminPass) {
			t.Errorf("a password in an API URL: %s", c)
		}
	}
}

func TestAPIClientNeverFollowsRedirects(t *testing.T) {
	var leaked []string
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = append(leaked, r.Header.Get("Authorization"))
	}))
	defer elsewhere.Close()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/me", http.StatusFound)
	}))
	defer api.Close()
	c, err := newAPIClient(api.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = c.get(t.Context(), &credentials{User: "u", Password: "secret-password"}, "/me", nil, nil)
	if err == nil || len(leaked) != 0 {
		t.Errorf("redirect followed: err %v, requests elsewhere %v", err, leaked)
	}
	for _, bad := range []string{"ftp://api", "http://user:pw@api:8080", "http://api:8080/?x=1", "api:8080", ""} {
		if _, err := newAPIClient(bad, nil); err == nil {
			t.Errorf("API base URL %q accepted", bad)
		}
	}
}

func TestSafeNextAndURLs(t *testing.T) {
	for in, want := range map[string]string{
		"/search?q=x": "/search?q=x", "//evil.example": "/", "https://evil.example": "/", "/\\evil": "/",
		"/login": "/", "": "/", "/live/dashboard": "/", "/documents/1": "/documents/1",
	} {
		if got := safeNext(in); got != want {
			t.Errorf("safeNext(%q) = %q, want %q", in, got, want)
		}
	}
	for in, ok := range map[string]bool{
		"https://bips.dev/9/": true, "http://fixture-server:8080/": true, "javascript:alert(1)": false,
		"data:text/html,x": false, "/relative": false, "https://u:p@host/": false, "vbscript:x": false,
	} {
		if (safeURL(in) != "") != ok {
			t.Errorf("safeURL(%q) = %q", in, safeURL(in))
		}
	}
}

// loginCookie returns the login nonce cookie a client holds.
func (u *ui) loginCookie(c *http.Client) *http.Cookie {
	u.t.Helper()
	for _, ck := range c.Jar.Cookies(mustURL(u.t, u.ts.URL+"/login")) {
		if ck.Name == loginCookieName {
			return ck
		}
	}
	u.t.Fatal("no login cookie")
	return nil
}

func TestLoginTokensAreBoundToTheBrowserAndExpire(t *testing.T) {
	u := newUI(t)
	a, b := u.newClient(), u.newClient()
	tokenA := csrfFrom(t, u.do(a, "GET", "/login", nil).Body)
	tokenB := csrfFrom(t, u.do(b, "GET", "/login", nil).Body)
	creds := func(token string) url.Values {
		return url.Values{"username": {adminUser}, "password": {adminPass}, "csrf": {token}}
	}
	// Each browser's token works only with its own nonce cookie.
	if r := u.do(b, "POST", "/login", creds(tokenA)); r.Status != http.StatusForbidden {
		t.Errorf("A's token from browser B: %d", r.Status)
	}
	if r := u.do(a, "POST", "/login", creds(tokenB)); r.Status != http.StatusForbidden {
		t.Errorf("B's token from browser A: %d", r.Status)
	}
	// A nonce with a changed issue time no longer matches its token.
	n := u.loginCookie(a).Value
	forged := n[:strings.LastIndex(n, ".")+1] + "9999999999"
	if u.srv.login.valid(forged, tokenA, u.now) {
		t.Error("a nonce with a forged issue time was accepted")
	}
	// Expiry is enforced by the server, not only by the cookie's Max-Age.
	u.advance(loginTokenMaxAge + time.Second)
	if r := u.do(a, "POST", "/login", creds(tokenA)); r.Status != http.StatusForbidden || !strings.Contains(r.Body, "expired") {
		t.Errorf("expired token: %d", r.Status)
	}
	if u.api.called("GET /me "+adminUser) != 0 {
		t.Error("a refused login form reached the API")
	}
	// A fresh form just under the limit works.
	token := csrfFrom(t, u.do(a, "GET", "/login", nil).Body)
	u.advance(loginTokenMaxAge - time.Minute)
	if r := u.do(a, "POST", "/login", creds(token)); r.Status != http.StatusSeeOther {
		t.Errorf("token within its lifetime: %d", r.Status)
	}
}

func TestLoginAlwaysStartsAFreshSession(t *testing.T) {
	u := newUI(t)
	u.loginAs("viewer")
	old := u.client.Jar.Cookies(mustURL(t, u.ts.URL))
	var oldID string
	for _, c := range old {
		if c.Name == sessionCookieName {
			oldID = c.Value
		}
	}
	// The same browser logs in again (as admin) with a valid login form.
	nonce, token, err := u.srv.login.issue(u.now)
	if err != nil {
		t.Fatal(err)
	}
	u.client.Jar.SetCookies(mustURL(t, u.ts.URL+"/login"), []*http.Cookie{{Name: loginCookieName, Value: nonce, Path: "/login"}})
	r := u.do(u.client, "POST", "/login", url.Values{"username": {adminUser}, "password": {adminPass}, "csrf": {token}})
	if r.Status != http.StatusSeeOther {
		t.Fatalf("second login: %d", r.Status)
	}
	var newID string
	for _, c := range u.client.Jar.Cookies(mustURL(t, u.ts.URL)) {
		if c.Name == sessionCookieName {
			newID = c.Value
		}
	}
	if newID == "" || newID == oldID {
		t.Fatalf("session ID not renewed: %q", newID)
	}
	if _, ok := u.srv.sessions.get(oldID); ok {
		t.Error("the previous session ID is still valid")
	}
	if u.srv.sessions.len() != 1 {
		t.Errorf("%d sessions, want 1", u.srv.sessions.len())
	}
}

func TestAbsoluteLifetimeIsNotExtendedByPolling(t *testing.T) {
	u := newUI(t)
	u.loginAs("viewer")
	for elapsed := time.Duration(0); elapsed < DefaultSessionMaxAge-time.Minute; elapsed += 10 * time.Minute {
		if r := u.get("/live/dashboard"); r.Status != http.StatusOK {
			t.Fatalf("poll at %v: %d", elapsed, r.Status)
		}
		u.advance(10 * time.Minute)
	}
	u.advance(2 * time.Minute) // just past 8 hours, polled every 10 minutes
	if r := u.get("/live/dashboard"); r.Status != http.StatusUnauthorized {
		t.Errorf("poll after the absolute lifetime: %d", r.Status)
	}
}

func TestPollingIsReadOnly(t *testing.T) {
	u := newUI(t)
	u.loginAs("admin")
	u.api.mu.Lock()
	u.api.calls = nil
	u.api.mu.Unlock()
	for _, p := range []string{"/live/dashboard", "/live/crawls/7", "/live/dashboard?crawls_page=2", "/live/crawls/7?errors_page=2"} {
		if r := u.get(p); r.Status != http.StatusOK {
			t.Errorf("%s: %d", p, r.Status)
		}
	}
	for _, p := range []string{"/live/dashboard", "/live/crawls/7"} {
		if r := u.do(u.client, "POST", p, url.Values{"csrf": {"x"}}); r.Status != http.StatusMethodNotAllowed {
			t.Errorf("POST %s: %d, want 405", p, r.Status)
		}
	}
	u.api.mu.Lock()
	defer u.api.mu.Unlock()
	if len(u.api.calls) == 0 {
		t.Fatal("no API calls recorded")
	}
	for _, c := range u.api.calls {
		if !strings.HasPrefix(c, "GET ") {
			t.Errorf("polling made a non-GET API call: %s", c)
		}
	}
}
