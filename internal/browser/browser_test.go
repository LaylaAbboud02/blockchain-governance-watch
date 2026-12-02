package browser

// These tests start a local headless Chrome and serve every page from local
// httptest servers on 127.0.0.1. Nothing contacts a real site: the browser
// has no network of its own, and each test checks that a second local server
// standing in for "another origin" receives no request at all.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	pagefetch "github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
)

const testContact = "test@example.org"

// chromePath finds a local Chrome. Without one the tests are skipped, except
// in CI, where a missing browser fails them so coverage is never lost silently.
func chromePath(t *testing.T) string {
	t.Helper()
	var candidates []string
	if runtime.GOOS == "darwin" {
		candidates = append(candidates, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "headless-shell"} {
		if p, err := exec.LookPath(name); err == nil {
			candidates = append(candidates, p)
		}
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			t.Logf("browser: %s", p)
			return p
		}
	}
	if os.Getenv("CI") != "" {
		t.Fatal("no Chrome or Chromium found; browser tests must run in CI")
	}
	t.Skip("no Chrome or Chromium found; skipping browser tests")
	return ""
}

// server is a local site that records the requests it receives.
type server struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []*http.Request
}

func newServer(t *testing.T, h http.Handler) *server {
	t.Helper()
	s := &server{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.reqs = append(s.reqs, r.Clone(context.Background()))
		s.mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *server) paths() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, r := range s.reqs {
		out = append(out, r.URL.RequestURI())
	}
	return out
}

func (s *server) requests() []*http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.reqs)
}

// fixtureSite serves the files in testdata: the page at /action/1.
func fixtureMux(t *testing.T) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	serve := func(path, file, contentType string) {
		body, err := os.ReadFile("testdata/" + file)
		if err != nil {
			t.Fatal(err)
		}
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", contentType)
			_, _ = w.Write(body)
		})
	}
	serve("/action/1", "action.html", "text/html; charset=utf-8")
	serve("/app.js", "app.js", "text/javascript")
	serve("/api/actions/1", "action.json", "application/json")
	mux.HandleFunc("/style.css", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/css")
		_, _ = w.Write([]byte("body{}"))
	})
	return mux
}

func browserSite(t *testing.T, serverURL string) sites.Site {
	t.Helper()
	u, err := url.Parse(serverURL)
	if err != nil {
		t.Fatal(err)
	}
	s := sites.Site{
		Name: "rendered-" + u.Port(), Scheme: u.Scheme, Host: u.Host, Method: sites.FetchBrowser, FetchEnabled: true,
		Local: true, RenderWait: "#content", RateInterval: time.Millisecond,
		Extract: func(string, []byte) (document.Document, error) { return document.Document{}, nil },
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	return s
}

// policies records every check of the HTTP fetcher, like the real robots.txt
// gate, rate limiter and site stop would see them.
type policies struct {
	mu         sync.Mutex
	allowed    []string
	waits      int
	claims     int
	authorized int
	observed   []string
	disallow   func(url string) bool
	stopOn     func(url string) bool
	// stopFrom, when positive, makes the site stopped from this Authorize
	// call on (counting from 1).
	stopFrom int
	// onAuthorize, if set, runs at every Authorize call with its number.
	onAuthorize func(n int)
}

func (p *policies) Allow(_ context.Context, _ sites.Site, rawURL string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.allowed = append(p.allowed, rawURL)
	if p.disallow != nil && p.disallow(rawURL) {
		return pagefetch.ErrDisallowed
	}
	return nil
}

func (p *policies) Wait(context.Context, string, time.Duration) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.waits++
	return nil
}

func (p *policies) Claim(context.Context, string, time.Duration, func(context.Context) error) (int64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.claims++
	return int64(p.claims), nil
}

func (p *policies) Authorize(context.Context, sites.Site) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.authorized++
	if p.onAuthorize != nil {
		p.onAuthorize(p.authorized)
	}
	if p.stopFrom > 0 && p.authorized >= p.stopFrom {
		return pagefetch.ErrSiteStopped
	}
	return nil
}

func (p *policies) Observe(_ context.Context, _ sites.Site, _ pagefetch.Ticket, r pagefetch.Response) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.observed = append(p.observed, r.URL)
	if p.stopOn != nil && p.stopOn(r.URL) {
		return pagefetch.ErrSiteStopped
	}
	return nil
}

func (p *policies) checkedURLs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.allowed)
}

func newFetcher(t *testing.T, p *policies, opts Options) *Fetcher {
	t.Helper()
	httpF, err := pagefetch.New(pagefetch.Options{
		Timeout: 5 * time.Second, MaxBytes: 1 << 20, Contact: testContact,
		Gate: p, Limiter: p, Stopper: p,
	})
	if err != nil {
		t.Fatal(err)
	}
	opts.HTTP = httpF
	opts.ExecPath = chromePath(t)
	if opts.MaxBytes == 0 {
		opts.MaxBytes = 1 << 20
	}
	if opts.RenderTimeout == 0 {
		opts.RenderTimeout = 15 * time.Second
	}
	f, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	return f
}

func fetchErr(t *testing.T, err error) *pagefetch.Error {
	t.Helper()
	var fe *pagefetch.Error
	if !errors.As(err, &fe) {
		t.Fatalf("error = %v (%T), want *fetch.Error", err, err)
	}
	return fe
}

func TestRendersContentAbsentFromInitialHTML(t *testing.T) {
	const rendered = "Rendered governance text that exists only after JavaScript runs."
	initial, err := os.ReadFile("testdata/action.html")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(initial), rendered) || strings.Contains(string(initial), `id="content"`) {
		t.Fatal("fixture is wrong: the content is already in the initial HTML")
	}

	srv := newServer(t, fixtureMux(t))
	p := &policies{}
	f := newFetcher(t, p, Options{})
	site := browserSite(t, srv.URL)

	res, err := f.FetchWith(context.Background(), site, srv.URL+"/action/1", pagefetch.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != pagefetch.OK || res.StatusCode != 200 || res.FinalURL != srv.URL+"/action/1" {
		t.Fatalf("result = %s %d %s", res.Outcome, res.StatusCode, res.FinalURL)
	}
	body := string(res.Body)
	if !strings.Contains(body, `<article id="content"><h1>Synthetic treasury withdrawal</h1><p>`+rendered+`</p></article>`) {
		t.Fatalf("rendered body lacks the JavaScript content:\n%s", body)
	}
	// The page as served is kept too, as evidence that the content was not in it.
	if string(res.InitialBody) != string(initial) {
		t.Errorf("initial body = %q, want the page as served", res.InitialBody)
	}

	// The page, its script and its data request, once each and nothing else:
	// the stylesheet is blocked without a request.
	want := []string{"/action/1", "/app.js", "/api/actions/1"}
	if got := srv.paths(); !slices.Equal(got, want) {
		t.Fatalf("server requests = %v, want %v", got, want)
	}
	for _, r := range srv.requests() {
		if ua := r.Header.Get("User-Agent"); ua != pagefetch.UserAgent(testContact) {
			t.Errorf("%s: User-Agent = %q", r.URL, ua)
		}
	}
	// Every one went through robots.txt, the rate limit and the site stop.
	var full []string
	for _, path := range want {
		full = append(full, srv.URL+path)
	}
	if got := p.checkedURLs(); !slices.Equal(got, full) {
		t.Errorf("robots.txt checks = %v, want %v", got, full)
	}
	if p.waits != 3 || p.claims != 3 || p.authorized != 3 || len(p.observed) != 3 {
		t.Errorf("rate-limit waits %d, claims %d, authorizations %d, observed %d; want 3 each",
			p.waits, p.claims, p.authorized, len(p.observed))
	}
}

// escapePage tries every way out of the site that a page can take.
func escapePage(other string) string {
	ws := "ws" + strings.TrimPrefix(other, "http")
	return fmt.Sprintf(`<!DOCTYPE html><html><head><title>escape</title>
<link rel="stylesheet" href="%[1]s/style.css">
<script src="%[1]s/script.js"></script>
</head><body>
<img src="%[1]s/img.png">
<iframe src="%[1]s/frame"></iframe>
<script>
fetch("%[1]s/fetch").catch(() => {});
fetch("http://example.invalid/never").catch(() => {});
fetch("/same-site-post", {method: "POST", body: "x"}).catch(() => {});
navigator.sendBeacon("%[1]s/beacon", "x");
try { new WebSocket("%[2]s/ws"); } catch (e) {}
try { new EventSource("%[1]s/sse"); } catch (e) {}
try { window.open("%[1]s/popup"); } catch (e) {}
var xhr = new XMLHttpRequest(); xhr.open("GET", "%[1]s/xhr"); xhr.send();
setTimeout(() => {
  const a = document.createElement("article"); a.id = "content"; a.textContent = "done";
  document.body.append(a);
}, 1000);
</script></body></html>`, other, ws)
}

func TestBrowserCannotReachOtherHosts(t *testing.T) {
	other := newServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("should never be requested"))
	}))
	mux := http.NewServeMux()
	mux.HandleFunc("/escape", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(escapePage(other.URL)))
	})
	srv := newServer(t, mux)
	p := &policies{}
	f := newFetcher(t, p, Options{})

	res, err := f.FetchWith(context.Background(), browserSite(t, srv.URL), srv.URL+"/escape", pagefetch.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res.Body), `<article id="content">done</article>`) {
		t.Fatalf("page not rendered:\n%s", res.Body)
	}
	if got := other.paths(); len(got) != 0 {
		t.Fatalf("the other origin received %v, want nothing", got)
	}
	// The same-site POST is blocked too: only the page was requested.
	if got := srv.paths(); !slices.Equal(got, []string{"/escape"}) {
		t.Fatalf("site requests = %v, want only the page", got)
	}
	if got := p.checkedURLs(); len(got) != 1 {
		t.Fatalf("robots.txt checks = %v, want only the page", got)
	}
}

func TestNavigationAwayIsBlocked(t *testing.T) {
	other := newServer(t, http.NotFoundHandler())
	mux := http.NewServeMux()
	mux.HandleFunc("/leave", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprintf(w, `<html><body><script>location.href = %q;</script></body></html>`, other.URL+"/nav")
	})
	srv := newServer(t, mux)
	f := newFetcher(t, &policies{}, Options{RenderTimeout: 3 * time.Second})

	// The blocked navigation leaves Chrome's error page, which has an
	// element with ID "content": the URL check must catch it.
	_, err := f.FetchWith(context.Background(), browserSite(t, srv.URL), srv.URL+"/leave", pagefetch.FetchOptions{})
	if fe := fetchErr(t, err); fe.Kind != pagefetch.KindRefused || !errors.Is(err, errNavigatedAway) {
		t.Fatalf("error = %v, want navigated away", err)
	}
	if got := other.paths(); len(got) != 0 {
		t.Fatalf("the other origin received %v, want nothing", got)
	}
	if got := srv.paths(); !slices.Equal(got, []string{"/leave"}) {
		t.Fatalf("site requests = %v", got)
	}
}

func TestRedirectOffTheSiteIsRefused(t *testing.T) {
	other := newServer(t, http.NotFoundHandler())
	mux := fixtureMux(t)
	mux.HandleFunc("/hop.js", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/app.js", http.StatusFound)
	})
	mux.HandleFunc("/hop", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><head><script src="/hop.js"></script></head><body></body></html>`))
	})
	srv := newServer(t, mux)
	f := newFetcher(t, &policies{}, Options{})

	_, err := f.FetchWith(context.Background(), browserSite(t, srv.URL), srv.URL+"/hop", pagefetch.FetchOptions{})
	fe := fetchErr(t, err)
	if fe.Kind != pagefetch.KindRefused || fe.Retryable {
		t.Fatalf("error = %v, want a permanent refusal", err)
	}
	if got := other.paths(); len(got) != 0 {
		t.Fatalf("the other origin received %v, want nothing", got)
	}
}

func TestRobotsDisallowedRequestFailsThePage(t *testing.T) {
	srv := newServer(t, fixtureMux(t))
	p := &policies{disallow: func(u string) bool { return strings.Contains(u, "/api/") }}
	f := newFetcher(t, p, Options{})

	_, err := f.FetchWith(context.Background(), browserSite(t, srv.URL), srv.URL+"/action/1", pagefetch.FetchOptions{})
	if fe := fetchErr(t, err); fe.Kind != pagefetch.KindDisallowed || fe.Retryable {
		t.Fatalf("error = %v, want a permanent robots.txt refusal", err)
	}
	if got := srv.paths(); slices.Contains(got, "/api/actions/1") {
		t.Fatalf("disallowed URL was requested: %v", got)
	}
}

func TestSiteStopDuringRenderEndsThePage(t *testing.T) {
	srv := newServer(t, fixtureMux(t))
	p := &policies{stopOn: func(u string) bool { return strings.HasSuffix(u, "/app.js") }}
	f := newFetcher(t, p, Options{})

	_, err := f.FetchWith(context.Background(), browserSite(t, srv.URL), srv.URL+"/action/1", pagefetch.FetchOptions{})
	if fe := fetchErr(t, err); fe.Kind != pagefetch.KindStopped {
		t.Fatalf("error = %v, want site stopped", err)
	}
	// The script's response stopped the site: its data request is never sent.
	if got := srv.paths(); !slices.Equal(got, []string{"/action/1", "/app.js"}) {
		t.Fatalf("site requests = %v", got)
	}
}

func TestRequestLimitPerPage(t *testing.T) {
	srv := newServer(t, fixtureMux(t))
	f := newFetcher(t, &policies{}, Options{MaxRequests: 1, RenderTimeout: 3 * time.Second})

	_, err := f.FetchWith(context.Background(), browserSite(t, srv.URL), srv.URL+"/action/1", pagefetch.FetchOptions{})
	if fe := fetchErr(t, err); fe.Kind != pagefetch.KindTimeout || !fe.Retryable {
		t.Fatalf("error = %v, want a render timeout", err)
	}
	if got := srv.paths(); !slices.Equal(got, []string{"/action/1", "/app.js"}) {
		t.Fatalf("site requests = %v, want the page and one request", got)
	}
}

func TestPagesThatAreNotOKAreNotRendered(t *testing.T) {
	srv := newServer(t, http.NotFoundHandler())
	f := newFetcher(t, &policies{}, Options{})

	res, err := f.FetchWith(context.Background(), browserSite(t, srv.URL), srv.URL+"/missing", pagefetch.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != pagefetch.Permanent || res.StatusCode != 404 {
		t.Fatalf("result = %s %d, want permanent 404", res.Outcome, res.StatusCode)
	}
	if f.process() != nil {
		t.Fatal("browser was started for a page that is not rendered")
	}
}

func TestRefusesSitesOfOtherMethods(t *testing.T) {
	srv := newServer(t, fixtureMux(t))
	site := browserSite(t, srv.URL)
	site.Method, site.RenderWait = sites.FetchHTTP, ""
	f := newFetcher(t, &policies{}, Options{})

	_, err := f.FetchWith(context.Background(), site, srv.URL+"/action/1", pagefetch.FetchOptions{})
	if fe := fetchErr(t, err); fe.Kind != pagefetch.KindRefused {
		t.Fatalf("error = %v, want refused", err)
	}
	if got := srv.paths(); len(got) != 0 {
		t.Fatalf("site requests = %v, want none", got)
	}
}

func TestRefusesRealSites(t *testing.T) {
	f := newFetcher(t, &policies{}, Options{})
	// Not a local host: refused before the HTTP fetcher or the browser is
	// used, so nothing is sent (the name is under the reserved .example TLD).
	real := sites.Site{Name: "real", Scheme: "https", Host: "governance.example", Method: sites.FetchBrowser,
		FetchEnabled: true, RenderWait: "#content", RateInterval: time.Second,
		Extract: func(string, []byte) (document.Document, error) { return document.Document{}, nil }}
	if err := real.Validate(); err != nil {
		t.Fatal(err)
	}
	_, err := f.FetchWith(context.Background(), real, "https://governance.example/actions/1", pagefetch.FetchOptions{})
	if fe := fetchErr(t, err); fe.Kind != pagefetch.KindRefused || fe.Retryable || !errors.Is(err, ErrRealSite) {
		t.Fatalf("error = %v, want a permanent real-site refusal", err)
	}
	if f.process() != nil {
		t.Fatal("browser was started for a refused site")
	}
}

func TestTabsAreClosedAndCloseStopsTheBrowser(t *testing.T) {
	srv := newServer(t, fixtureMux(t))
	f := newFetcher(t, &policies{}, Options{MaxTabs: 2})
	site := browserSite(t, srv.URL)

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Go(func() {
			_, err := f.FetchWith(context.Background(), site, srv.URL+"/action/1", pagefetch.FetchOptions{})
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	bctx, err := f.browserContext()
	if err != nil {
		t.Fatal(err)
	}
	targets, err := chromedp.Targets(bctx)
	if err != nil {
		t.Fatal(err)
	}
	pages := 0
	for _, tg := range targets {
		if tg.Type == "page" {
			pages++
		}
	}
	if pages != 1 { // the browser's first tab; every page tab is closed
		t.Fatalf("%d page targets open after the renders, want 1", pages)
	}

	proc := f.process()
	if proc == nil {
		t.Fatal("no browser process")
	}
	f.Close()
	if err := proc.Signal(syscall.Signal(0)); err == nil {
		t.Fatal("browser process still running after Close")
	}
	_, err = f.FetchWith(context.Background(), site, srv.URL+"/action/1", pagefetch.FetchOptions{})
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("fetch after Close: %v, want ErrClosed", err)
	}
}

// challengeObserver stands in for sitestop.Stops: it stops the site when a
// rendered page holds the marker, and records every page it checked.
type challengeObserver struct {
	mu      sync.Mutex
	checked []string
	err     error // returned for every page, when set
}

var errStoppedForTest = fmt.Errorf("bot challenge in the rendered page: %w", pagefetch.ErrSiteStopped)

func (o *challengeObserver) ObserveRendered(_ context.Context, _ sites.Site, pageURL string, html []byte) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.checked = append(o.checked, pageURL)
	if o.err != nil {
		return o.err
	}
	if strings.Contains(string(html), `class="cf-turnstile"`) {
		return errStoppedForTest
	}
	return nil
}

// TestRenderedChallengeStopsTheSite (M5-B gate 1): a challenge that
// JavaScript puts into the page, absent from the HTML as served, is found in
// the rendered DOM; the fetch fails as a site stop, so the worker parks the
// URL, and the page is not used.
func TestRenderedChallengeStopsTheSite(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/page", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!DOCTYPE html><html><head><script src="/challenge.js" defer></script></head><body></body></html>`))
	})
	mux.HandleFunc("/challenge.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = w.Write([]byte(`const c = document.createElement("div"); c.className = "cf-turnstile";
const d = document.createElement("div"); d.id = "content"; document.body.append(c, d);`))
	})
	srv := newServer(t, mux)
	obs := &challengeObserver{}
	f := newFetcher(t, &policies{}, Options{Rendered: obs})
	res, err := f.FetchWith(context.Background(), browserSite(t, srv.URL), srv.URL+"/page", pagefetch.FetchOptions{})
	if fe := fetchErr(t, err); fe.Kind != pagefetch.KindStopped || !errors.Is(err, pagefetch.ErrSiteStopped) || res != nil {
		t.Fatalf("result %v, error %v; want a site stop and no page", res, err)
	}
	if len(obs.checked) != 1 || obs.checked[0] != srv.URL+"/page" {
		t.Errorf("checked %v, want the page once", obs.checked)
	}
}

// TestRenderedPageIsNotUsedWhenTheCheckFails: the page is not used when the
// rendered page cannot be checked (fail closed).
func TestRenderedPageIsNotUsedWhenTheCheckFails(t *testing.T) {
	srv := newServer(t, fixtureMux(t))
	f := newFetcher(t, &policies{}, Options{Rendered: &challengeObserver{err: errors.New("PostgreSQL down")}})
	res, err := f.FetchWith(context.Background(), browserSite(t, srv.URL), srv.URL+"/action/1", pagefetch.FetchOptions{})
	if fe := fetchErr(t, err); fe.Kind != pagefetch.KindPolicy || !fe.Retryable || res != nil {
		t.Fatalf("result %v, error %v; want a retryable policy error and no page", res, err)
	}
}

// TestRealSitesNeedTheSwitchAndTheCheck: a real site is refused, before any
// network access, unless the Fetcher allows real sites and checks rendered
// pages; the worker allows none yet (D-60).
func TestRealSitesNeedTheSwitchAndTheCheck(t *testing.T) {
	real := sites.Site{Name: "real", Scheme: "https", Host: "governance.example", Method: sites.FetchBrowser,
		FetchEnabled: true, RenderWait: "#content", RateInterval: time.Second,
		Extract: func(string, []byte) (document.Document, error) { return document.Document{}, nil }}
	for name, opts := range map[string]Options{
		"switch without the check": {AllowRealSites: true},
		"check without the switch": {Rendered: &challengeObserver{}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFetcher(t, &policies{}, opts)
			_, err := f.FetchWith(context.Background(), real, "https://governance.example/actions/1", pagefetch.FetchOptions{})
			if !errors.Is(err, ErrRealSite) {
				t.Fatalf("error = %v, want the real-site refusal", err)
			}
			if f.process() != nil {
				t.Fatal("browser was started for a refused site")
			}
		})
	}
}
