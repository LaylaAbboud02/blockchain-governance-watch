//go:build integration

package e2e

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/hibiken/asynq"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/api"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/webui"
)

// The web UI (Milestone 7) in a real Chrome over the real stack: web UI ->
// REST API -> PostgreSQL, Redis, the dispatcher and two workers crawling
// local fixture servers. Chrome runs headless with no network beyond
// loopback (the browser worker's flags), so no external site is reachable.
// Set BGW_UI_SCREENSHOTS to a directory to save screenshots of each view.

// uiStack is the API and the web UI in front of a pipeline.
type uiStack struct {
	api *httptest.Server
	web *httptest.Server
}

func (p *pipeline) startUI() uiStack {
	p.t.Helper()
	accounts, err := api.NewAccounts(apiCreds)
	if err != nil {
		p.t.Fatal(err)
	}
	apiSrv := httptest.NewServer(api.NewRouter(api.Deps{
		Logger: testLogger(), Store: p.store, Inspector: p.inspector, Enqueuer: p.client,
		RedisPing: func(ctx context.Context) error { return p.rdb.Ping(ctx).Err() },
		Registry:  p.registry, Accounts: accounts, MaxRetry: p.opts.maxRetry,
		TaskTimeouts: queue.NewTaskTimeouts(30*time.Second, 30*time.Second),
	}))
	p.t.Cleanup(apiSrv.Close)
	ui, err := webui.New(webui.Options{Logger: testLogger(), APIBaseURL: apiSrv.URL})
	if err != nil {
		p.t.Fatal(err)
	}
	webSrv := httptest.NewServer(ui.Routes())
	p.t.Cleanup(webSrv.Close)
	return uiStack{api: apiSrv, web: webSrv}
}

// uiBrowser is a headless Chrome tab that records page errors.
type uiBrowser struct {
	t     *testing.T
	ctx   context.Context
	base  string
	shots string
	mu    *sync.Mutex
	errs  *[]string
}

func newBrowser(t *testing.T, base string) *uiBrowser {
	t.Helper()
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(chromePath(t)),
		chromedp.WindowSize(1360, 900),
		// No network beyond loopback: every other request goes to a proxy
		// that does not exist, and no host name resolves.
		chromedp.ProxyServer("http://no-network.invalid:9"),
		chromedp.Flag("proxy-bypass-list", "127.0.0.1;localhost;[::1]"),
		chromedp.Flag("host-resolver-rules", "MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"),
	)
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	ctx, cancelCtx := chromedp.NewContext(allocCtx)
	ctx, cancelTimeout := context.WithTimeout(ctx, 4*time.Minute)
	t.Cleanup(func() { cancelTimeout(); cancelCtx(); cancelAlloc() })
	b := &uiBrowser{t: t, ctx: ctx, base: base, shots: os.Getenv("BGW_UI_SCREENSHOTS"), mu: &sync.Mutex{}, errs: &[]string{}}
	b.run(chromedp.Navigate("about:blank"))
	b.listen()
	return b
}

// listen records uncaught exceptions, console errors and browser log
// errors (for example a Content-Security-Policy violation).
func (b *uiBrowser) listen() {
	go func() {
		for m, err := range chromedp.Console(b.ctx) {
			if err != nil {
				return
			}
			if m.Type == chromedp.ConsoleError || m.Type == chromedp.ConsoleException {
				b.mu.Lock()
				*b.errs = append(*b.errs, string(m.Type)+": "+m.String())
				b.mu.Unlock()
			}
		}
	}()
}

// newTab opens a second tab in the same browser (same cookies).
func (b *uiBrowser) newTab() *uiBrowser {
	ctx, cancel := chromedp.NewContext(b.ctx)
	b.t.Cleanup(cancel)
	t := &uiBrowser{t: b.t, ctx: ctx, base: b.base, shots: b.shots, mu: b.mu, errs: b.errs}
	t.run(chromedp.Navigate("about:blank"))
	t.listen()
	return t
}

func (b *uiBrowser) run(steps ...chromedp.Action[chromedp.Void]) {
	b.t.Helper()
	if err := chromedp.Do(b.ctx, steps...); err != nil {
		b.t.Fatal(err)
	}
}

func evalJS[T any](b *uiBrowser, js string) T {
	b.t.Helper()
	v, err := chromedp.Run(b.ctx, chromedp.Evaluate[T](js))
	if err != nil {
		b.t.Fatalf("evaluating %s: %v", js, err)
	}
	return v
}

// text is the rendered text of the first element matching sel ("" if none).
func (b *uiBrowser) text(sel string) string {
	b.t.Helper()
	return strings.TrimSpace(evalJS[string](b, fmt.Sprintf(`(document.querySelector(%q) || {}).innerText || ""`, sel)))
}

// waitText waits until the text of sel contains want.
func (b *uiBrowser) waitText(sel, want string, timeout time.Duration) string {
	b.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		got := b.text(sel)
		if strings.Contains(got, want) {
			return got
		}
		if time.Now().After(deadline) {
			b.t.Fatalf("waiting for %q in %s; last text:\n%s", want, sel, got)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func (b *uiBrowser) shot(name string) {
	b.t.Helper()
	if b.shots == "" {
		return
	}
	png, err := chromedp.Run(b.ctx, chromedp.FullScreenshot(90))
	if err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.shots, name+".png"), png, 0o644); err != nil {
		b.t.Fatal(err)
	}
}

func css(sel string) chromedp.CSS { return chromedp.CSS(sel) }

func (b *uiBrowser) login(user, password string) {
	b.t.Helper()
	b.run(
		chromedp.Navigate(b.base+"/login"),
		chromedp.WaitVisible(css("#username")),
		chromedp.SendKeys(css("#username"), user),
		chromedp.SendKeys(css("#password"), password),
		chromedp.Click(css(`form[action="/login"] button`)),
		chromedp.WaitVisible(css(".user-box .role")),
	)
}

func (b *uiBrowser) logout() {
	b.t.Helper()
	b.run(chromedp.Click(css(`form[action="/logout"] button`)), chromedp.WaitVisible(css("#username")))
}

func (b *uiBrowser) exists(sel string) bool {
	b.t.Helper()
	return evalJS[int](b, fmt.Sprintf(`document.querySelectorAll(%q).length`, sel)) > 0
}

func TestWebUIEndToEnd(t *testing.T) {
	p := newPipeline(t, options{workers: 2, concurrency: 2, maxRetry: 1, dispatch: true, local: true})
	ui := p.startUI()
	p.fixtures.setPage("/1/", bipPage(1, "Treasury governance proposals need community deliberation."))
	// Scraped text that looks like markup, and markup that would run if the
	// UI trusted it: none of it may execute.
	p.fixtures.setPage("/2/", bipPage(2, `Hostile payload &lt;img src=x onerror="window.__xss=1"&gt; and &lt;script&gt;window.__xss=2&lt;/script&gt; text.`+
		`<script>window.__xss=3</script><img src="x" onerror="window.__xss=4">`))
	p.fixtures.setPage("/3/", bipPage(3, "Recovered after an administrator retried it."))
	b := newBrowser(t, ui.web.URL)

	// 1. Viewer: dashboard without admin controls; admin pages refused.
	b.login(apiCreds.ViewerUser, apiCreds.ViewerPassword)
	if role := b.text(".user-box .role"); !strings.EqualFold(role, "viewer") {
		t.Errorf("role %q", role)
	}
	if b.exists(`a[href="/dlq"]`) || b.exists(`form[action="/crawls"]`) {
		t.Error("a viewer sees admin controls")
	}
	b.waitText(`[data-metric="active-workers"]`, "2", 20*time.Second)
	b.shot("1-dashboard-viewer")
	b.run(chromedp.Navigate(ui.web.URL + "/dlq"))
	if h := b.text("h1"); h != "Admins only" {
		t.Errorf("viewer on /dlq: %q", h)
	}
	b.run(chromedp.Navigate(ui.web.URL + "/"))
	b.logout()

	// 2. Admin starts a local crawl from the form; the crawl page updates
	// by polling, without a reload.
	b.login(apiCreds.AdminUser, apiCreds.AdminPassword)
	if role := b.text(".user-box .role"); !strings.EqualFold(role, "admin") {
		t.Errorf("role %q", role)
	}
	b.shot("2-dashboard-admin")
	seeds := strings.Join([]string{p.fixtures.url("/1/"), p.fixtures.url("/2/"), p.fixtures.url("/3/?fail=404&times=1")}, "\n")
	b.run(
		chromedp.SetValue(css("#urls"), seeds),
		chromedp.SetValue(css("#max_depth"), "0"),
		chromedp.Click(css(`form[action="/crawls"] button`)),
		chromedp.WaitVisible(css(".banner-success")),
	)
	if msg := b.text(".banner-success"); !strings.Contains(msg, "started (full mode)") {
		t.Errorf("flash %q", msg)
	}
	evalJS[bool](b, `window.__noReload = true`)
	got := b.waitText("#live .counts", "3/3 finished", 60*time.Second)
	t.Logf("crawl page after polling: %q", got)
	stillSamePage := evalJS[bool](b, `window.__noReload === true`)
	if !stillSamePage {
		t.Error("the crawl page reloaded instead of updating by polling")
	}
	if !strings.Contains(got, "1 failed") || !strings.Contains(b.text("#live"), "404") {
		t.Errorf("progress %q", got)
	}
	if status := b.text("[data-live-status]"); !strings.HasPrefix(status, "Live · updated") {
		t.Errorf("live status %q", status)
	}
	b.shot("3-crawl-progress")

	// 3. The failed job is in the DLQ; the admin retries it.
	b.run(chromedp.Navigate(ui.web.URL + "/dlq"))
	b.waitText("main", "Retry", 10*time.Second)
	b.shot("4-dlq")
	b.run(chromedp.Click(css(`form[action^="/dlq/"] button`)), chromedp.WaitVisible(css(".banner-success")))
	if msg := b.text(".banner-success"); !strings.Contains(msg, "queued again") {
		t.Errorf("retry flash %q", msg)
	}
	b.run(chromedp.Navigate(ui.web.URL + "/"))
	b.waitText("#live", "3 completed", 60*time.Second)

	// 4. Search with highlights and the site filter; open the document.
	b.run(
		chromedp.Navigate(ui.web.URL+"/search"),
		chromedp.SendKeys(css("#q"), "governance deliberation"),
		chromedp.SetValue(css("#site"), testSiteName),
		chromedp.Click(css(`.search-form button`)),
		chromedp.WaitVisible(css(".results")),
	)
	marks := evalJS[[]string](b, `Array.from(document.querySelectorAll('.snippet mark')).map(m => m.textContent.toLowerCase())`)
	if strings.Join(marks, ",") != "governance,deliberation" {
		t.Errorf("highlighted %v", marks)
	}
	if c := b.text(".result-count"); !strings.Contains(c, "1 result") {
		t.Errorf("count %q", c)
	}
	b.shot("5-search")
	b.run(chromedp.Click(css(".result-title a")), chromedp.WaitVisible(css(".doc-body")))
	if h := b.text("h1"); !strings.HasPrefix(h, "BIP 1") {
		t.Errorf("document title %q", h)
	}
	body := b.text(".doc-body")
	if !strings.Contains(body, "Abstract") || !strings.Contains(body, "community deliberation") || !b.exists(".doc-body h3") {
		t.Errorf("document body %q", body)
	}
	docURL := evalJS[string](b, `location.pathname`)

	// 5. A changed page gives version 2 through an incremental re-crawl; the
	// old version stays viewable from the history.
	p.fixtures.setPage("/1/", bipPage(1, "Treasury governance proposals need community deliberation and a vote."))
	b.run(
		chromedp.Navigate(ui.web.URL+"/"),
		chromedp.SetValue(css("#urls"), p.fixtures.url("/1/")),
		chromedp.SetValue(css("#max_depth"), "0"),
		chromedp.Click(css(`input[name="mode"][value="incremental"]`)),
		chromedp.Click(css(`form[action="/crawls"] button`)),
		chromedp.WaitVisible(css(".banner-success")),
	)
	b.waitText("#live .counts", "1/1 finished", 60*time.Second)
	b.run(chromedp.Navigate(ui.web.URL + docURL))
	if v := b.text(".meta"); !strings.Contains(v, "2 of 2") {
		t.Errorf("latest version meta %q", v)
	}
	b.shot("6-document")
	b.run(chromedp.Click(css(`a[href$="/versions/1"]`)), chromedp.WaitVisible(css(".doc-body")))
	if banner := b.text(".banner-info"); !strings.Contains(banner, "version 1") {
		t.Errorf("historical banner %q", banner)
	}
	if strings.Contains(b.text(".doc-body"), "and a vote") {
		t.Error("version 1 shows version 2's content")
	}
	b.shot("7-document-v1")

	// 6. Hostile scraped content is text, never markup or script.
	b.run(chromedp.Navigate(ui.web.URL+"/search?q=hostile+payload"), chromedp.WaitVisible(css(".results")),
		chromedp.Click(css(".result-title a")), chromedp.WaitVisible(css(".doc-body")))
	xss := evalJS[any](b, `window.__xss === undefined ? null : window.__xss`)
	imgs := evalJS[int](b, `document.querySelectorAll('.doc-body img, .doc-body script').length`)
	if xss != nil || imgs != 0 || !strings.Contains(b.text(".doc-body"), `<img src=x onerror="window.__xss=1">`) {
		t.Errorf("hostile content: __xss=%v, elements %d, text %q", xss, imgs, b.text(".doc-body"))
	}
	b.run(chromedp.Click(css(`a[href*="/raw?fetch_id="]`)), chromedp.WaitVisible(css("pre.raw")))
	xss = evalJS[any](b, `window.__xss === undefined ? null : window.__xss`)
	if raw := b.text("pre.raw"); xss != nil || !strings.Contains(raw, "<script>window.__xss=3</script>") {
		t.Errorf("raw view: __xss=%v", xss)
	}

	// 7. Logging out in another tab ends the session; the dashboard's
	// polling notices and says so.
	b.run(chromedp.Navigate(ui.web.URL + "/"))
	b.waitText("[data-live-status]", "updated", 15*time.Second)
	other := b.newTab()
	other.run(chromedp.Navigate(ui.web.URL+"/"), chromedp.WaitVisible(css(`form[action="/logout"] button`)))
	other.logout()
	b.waitText("[data-live-status]", "Session expired", 15*time.Second)
	if evalJS[bool](b, `document.getElementById('session-expired').hidden`) {
		t.Error("the session-expired banner is hidden")
	}

	// 8. The API goes away: the dashboard shows unavailable, not zero.
	b.login(apiCreds.ViewerUser, apiCreds.ViewerPassword)
	ui.api.Close()
	b.waitText("#live", "unavailable, not zero", 15*time.Second)
	if q := b.text(`[data-metric="queue-length"]`); q != "unavailable" {
		t.Errorf("queue length while the API is down: %q", q)
	}
	b.shot("8-api-down")

	b.mu.Lock()
	defer b.mu.Unlock()
	for _, e := range *b.errs {
		// Expected: the 401 of the expired session's poll and 502s after
		// the API was closed are logged by Chrome as failed loads.
		if strings.Contains(e, "Failed to load resource") {
			continue
		}
		t.Errorf("browser error: %s", e)
	}
}

// uiLogin logs an HTTP client (no browser) in to the web UI.
func uiLogin(t *testing.T, base, user, password string) (*http.Client, string) {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	token := func(path string) string {
		res, err := c.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		m := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindSubmatch(b)
		if m == nil {
			t.Fatalf("no CSRF token on %s", path)
		}
		return string(m[1])
	}
	res, err := c.PostForm(base+"/login", url.Values{"username": {user}, "password": {password}, "csrf": {token("/login")}})
	if err != nil || res.StatusCode != http.StatusSeeOther {
		t.Fatalf("login: %v %v", res, err)
	}
	_ = res.Body.Close()
	return c, token("/")
}

// TestWebUIRefusesRealSites: through the web UI, as an admin, no crawl of
// a real site can be started (alone or mixed with a local URL) and a
// real-site dead-letter job cannot be retried: nothing changes in
// PostgreSQL or Redis and no page is fetched (D-58, D-68).
func TestWebUIRefusesRealSites(t *testing.T) {
	p := newPipeline(t, options{maxRetry: 1, local: true})
	ui := p.startUI()
	_, id, err := p.store.CreateCrawl(bgctx, "bips", "https://bips.dev/32/")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.store.ClaimPending(bgctx, 10); err != nil {
		t.Fatal(err)
	}
	if ok, err := p.store.FailQueued(bgctx, id, "invalid document"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	task, err := queue.NewTask(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.client.Enqueue(task, queue.EnqueueOptions(id, queue.Name, 1, time.Minute)...); err != nil {
		t.Fatal(err)
	}
	if err := p.inspector.ArchiveTask(queue.Name, queue.TaskID(id)); err != nil {
		t.Fatal(err)
	}
	c, csrf := uiLogin(t, ui.web.URL, apiCreds.AdminUser, apiCreds.AdminPassword)
	page := func(path string) string {
		res, err := c.Get(ui.web.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return string(b)
	}
	post := func(path string, form url.Values) {
		form.Set("csrf", csrf)
		res, err := c.PostForm(ui.web.URL+path, form)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusSeeOther {
			t.Errorf("POST %s: %d", path, res.StatusCode)
		}
	}

	if strings.Contains(page("/"), "<code>https://bips.dev/</code>") {
		t.Error("the crawl form offers a real site")
	}
	dlqPage := page("/dlq")
	if strings.Contains(dlqPage, fmt.Sprintf(`action="/dlq/%d/retry"`, id)) || !strings.Contains(dlqPage, "Real website") {
		t.Error("the DLQ page offers a retry of a real-site job")
	}

	before := p.snapshot()
	for _, urls := range []string{"https://bips.dev/", "https://bips.dev/9/", p.fixtures.url("/1/") + "\nhttps://bips.dev/9/"} {
		post("/crawls", url.Values{"urls": {urls}, "mode": {"full"}})
		if msg := page("/"); !strings.Contains(msg, "only local fixture sites can be crawled") {
			t.Errorf("%q: no refusal message", urls)
		}
	}
	// A forged retry form for the real-site job.
	post(fmt.Sprintf("/dlq/%d/retry", id), url.Values{})
	if msg := page("/dlq"); !strings.Contains(msg, "Not retried") || !strings.Contains(msg, "real site") {
		t.Error("no refusal message for the retry")
	}
	if after := p.snapshot(); after != before {
		t.Errorf("refusals changed state:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if info, err := p.inspector.GetTaskInfo(queue.Name, queue.TaskID(id)); err != nil || info.State != asynq.TaskStateArchived {
		t.Errorf("the archived task changed: %v %v", info, err)
	}
	if h := len(p.fixtures.allHits()); h != 0 {
		t.Errorf("%d requests to the local server", h)
	}
}
