package production

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/robots"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bitcointalk"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/forkcast"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/govtool"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/submit"
)

func TestRegistry(t *testing.T) {
	r, err := Registry()
	if err != nil {
		t.Fatalf("Registry() error = %v", err)
	}
	s, norm, err := r.ForURL("https://bips.dev/9/")
	if err != nil || s.Name != "bips" || norm != "https://bips.dev/9/" {
		t.Errorf("ForURL(bips) = %q, %q, %v", s.Name, norm, err)
	}
	s, norm, err = r.ForURL("http://fixture-server:8080/9/")
	if err != nil || s.Name != DemoFixtureName || norm != "http://fixture-server:8080/9/" {
		t.Errorf("ForURL(fixture server) = %q, %q, %v", s.Name, norm, err)
	}
	for _, raw := range []string{
		"http://127.0.0.1:8080/9/",
		"http://fixture-server:8081/9/",  // other port
		"https://fixture-server:8080/9/", // other scheme
		"http://fixture-server/9/",       // default port
		"http://other-service:8080/9/",   // another single-label host
	} {
		if _, _, err := r.ForURL(raw); !errors.Is(err, sites.ErrURLNotAllowed) {
			t.Errorf("ForURL(%q) error = %v, want ErrURLNotAllowed", raw, err)
		}
	}
}

// TestOnlyApprovedSitesCanBeFetched guards D-27, D-38, D-49, D-54, D-61,
// D-72, D-75, D-79 and D-85. Exactly six sites can be fetched: bips.dev (enabled
// in Checkpoint E2), forkcast.org (Site B, pilot-only, D-79) and
// bitcointalk.org (enabled on 2026-11-30, D-75), real sites that need
// CRAWLER_CONTACT, and the demo fixture site at exactly
// http://fixture-server:8080, the benchmark site at exactly
// http://bench-server:8080 and the synthetic Forkcast site at exactly
// http://forkcast-fixture:8080, the only three sites marked Local. GovTool
// (gov.tools, the former Site B) is not registered (D-60). Enabling any
// other site must be a deliberate, reviewed change to this test.
func TestOnlyApprovedSitesCanBeFetched(t *testing.T) {
	r, err := Registry()
	if err != nil {
		t.Fatalf("Registry() error = %v", err)
	}
	for _, s := range r.Sites() {
		isDemo := s.Name == DemoFixtureName && s.Scheme == "http" && s.Host == "fixture-server:8080"
		isBench := s.Name == BenchName && s.Scheme == "http" && s.Host == "bench-server:8080"
		if s.Name == BenchName && !isBench {
			t.Errorf("benchmark site has origin %s://%s, want exactly http://bench-server:8080 (D-72)", s.Scheme, s.Host)
		}
		if isBench && (!s.Local || !s.FetchEnabled || s.RateInterval <= 0) {
			t.Errorf("benchmark site %+v must be local, enabled and rate-limited", s)
		}
		if isBench {
			continue
		}
		isForkcastFixture := s.Name == ForkcastFixtureName && s.Scheme == "http" && s.Host == "forkcast-fixture:8080"
		if s.Name == ForkcastFixtureName && !isForkcastFixture {
			t.Errorf("synthetic Forkcast site has origin %s://%s, want exactly http://forkcast-fixture:8080 (D-85)", s.Scheme, s.Host)
		}
		if isForkcastFixture && (!s.Local || !s.FetchEnabled || s.RateInterval <= 0) {
			t.Errorf("synthetic Forkcast site %+v must be local, enabled and rate-limited", s)
		}
		if isForkcastFixture {
			continue
		}
		isSiteA := s.Name == bips.Name && s.Scheme == "https" && s.Host == bips.Host
		isSiteC := s.Name == bitcointalk.Name && s.Scheme == "https" && s.Host == bitcointalk.Host
		if s.Name == bitcointalk.Name && !isSiteC {
			t.Errorf("site C has origin %s://%s, want exactly https://bitcointalk.org", s.Scheme, s.Host)
		}
		isSiteB := s.Name == forkcast.Name && s.Scheme == "https" && s.Host == forkcast.Host
		if s.Name == forkcast.Name && !isSiteB {
			t.Errorf("site B has origin %s://%s, want exactly https://forkcast.org", s.Scheme, s.Host)
		}
		if s.FetchEnabled && !isDemo && !isSiteA && !isSiteB && !isSiteC {
			t.Errorf("site %q (%s://%s) has fetching enabled; only bips.dev, forkcast.org, bitcointalk.org, the demo and the benchmark site may (D-49, D-75, D-79)", s.Name, s.Scheme, s.Host)
		}
		if (isDemo || isSiteA || isSiteB || isSiteC) && !s.FetchEnabled {
			t.Errorf("site %q has fetching disabled", s.Name)
		}
		if s.Name == DemoFixtureName && !isDemo {
			t.Errorf("demo fixture site has origin %s://%s, want exactly http://fixture-server:8080 (D-38)", s.Scheme, s.Host)
		}
		if s.Name == bips.Name && !isSiteA {
			t.Errorf("site A has origin %s://%s, want exactly https://bips.dev", s.Scheme, s.Host)
		}
		if s.Local != isDemo {
			t.Errorf("site %q: Local = %v; only the demo fixture and benchmark sites may skip CRAWLER_CONTACT (D-50)", s.Name, s.Local)
		}
	}
	// bips.dev needs a contact: without one, real sites are refused (the
	// worker warns at startup, D-54); with one, the registry is complete.
	if err := r.RequireContact(""); !errors.Is(err, sites.ErrContactRequired) {
		t.Errorf("RequireContact(\"\") = %v, want ErrContactRequired", err)
	}
	if err := r.RequireContact("crawler@example.org"); err != nil {
		t.Errorf("RequireContact(contact) = %v", err)
	}
	// The shared definitions in packages bips and bitcointalk stay
	// disabled: tests built on them can never reach the real sites.
	if _, err := bips.Site().CheckFetch("https://bips.dev/9/"); !errors.Is(err, sites.ErrFetchDisabled) {
		t.Errorf("bips.Site() CheckFetch() error = %v, want ErrFetchDisabled", err)
	}
	if _, err := bitcointalk.Site().CheckFetch(bitcointalk.SeedURL); !errors.Is(err, sites.ErrFetchDisabled) {
		t.Errorf("bitcointalk.Site() CheckFetch() error = %v, want ErrFetchDisabled", err)
	}
	if _, err := forkcast.Site().CheckFetch(forkcast.SeedURL); !errors.Is(err, sites.ErrFetchDisabled) {
		t.Errorf("forkcast.Site() CheckFetch() error = %v, want ErrFetchDisabled", err)
	}
	// GovTool, the former Site B, stays unregistered and disabled, and would
	// be refused at runtime for its HTML robots.txt (D-60, D-79).
	if _, ok := r.Lookup(govtool.Name); ok {
		t.Error("gov.tools is registered; it stays out of the production registry (D-60)")
	}
	if _, _, err := r.ForURL(govtool.SeedURL); !errors.Is(err, sites.ErrURLNotAllowed) {
		t.Errorf("ForURL(gov.tools) = %v, want ErrURLNotAllowed", err)
	}
	if g := govtool.Site(); g.FetchEnabled || !g.RequireRobotsTxt {
		t.Errorf("govtool.Site(): FetchEnabled %v, RequireRobotsTxt %v; want disabled and requiring a valid robots.txt", g.FetchEnabled, g.RequireRobotsTxt)
	}
}

// TestSiteANeverFetchedWithoutContactOrStop: with fetching enabled, the
// fetcher still refuses bips.dev (pages and robots.txt) before any network
// access without CRAWLER_CONTACT, or without the site-wide stop, or while
// the site is stopped (D-50, D-51). No request is sent: every case fails in
// the fetcher's checks, and a closed local proxy catches any regression.
func TestSiteANeverFetchedWithoutContactOrStop(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	a := SiteA()
	tests := map[string]struct {
		opts fetch.Options
		want error
	}{
		"no contact":          {fetch.Options{Stopper: stoppedSite{}}, sites.ErrContactRequired},
		"no site-wide stop":   {fetch.Options{Contact: "crawler@example.org"}, fetch.ErrNoStopper},
		"site stopped":        {fetch.Options{Contact: "crawler@example.org", Stopper: stoppedSite{}}, fetch.ErrSiteStopped},
		"no contact, no stop": {fetch.Options{}, sites.ErrContactRequired},
	}
	for name, tt := range tests {
		tt.opts.Timeout, tt.opts.MaxBytes = time.Second, 1<<20
		f, err := fetch.New(tt.opts)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Fetch(context.Background(), a, bips.SeedURL); !errors.Is(err, tt.want) {
			t.Errorf("%s: Fetch() = %v, want %v", name, err, tt.want)
		}
		if _, err := f.FetchRobots(context.Background(), a); !errors.Is(err, tt.want) {
			t.Errorf("%s: FetchRobots() = %v, want %v", name, err, tt.want)
		}
	}
}

// stoppedSite is a site-wide stop that reports every site as stopped.
type stoppedSite struct{}

func (stoppedSite) Authorize(context.Context, sites.Site) error {
	return fmt.Errorf("%w: test", fetch.ErrSiteStopped)
}

func (stoppedSite) Observe(context.Context, sites.Site, fetch.Ticket, fetch.Response) error {
	return errors.New("no request may be sent")
}

// TestEveryProductionSiteIsRateLimited: the worker's fetcher refuses a site
// without a rate, and bips.dev keeps the 1 request/second recorded in
// docs/compliance.md.
func TestEveryProductionSiteIsRateLimited(t *testing.T) {
	r, err := Registry()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range r.Sites() {
		if s.RateInterval <= 0 {
			t.Errorf("site %q has no rate limit", s.Name)
		}
	}
	if b, _ := r.Lookup("bips"); b.RateInterval != time.Second {
		t.Errorf("bips.dev rate interval = %v, want 1s", b.RateInterval)
	}
}

// TestSiteAReadiness checks the bips.dev definition the authorized live
// crawl will use (Checkpoints D and E2): seed, scope, limits, rate,
// robots.txt, live-fetch gate and crawler contact.
func TestSiteAReadiness(t *testing.T) {
	r, err := Registry()
	if err != nil {
		t.Fatal(err)
	}
	a, ok := r.Lookup(bips.Name)
	if !ok {
		t.Fatal("bips site missing")
	}
	if a.Scheme != "https" || a.Host != "bips.dev" || a.Local {
		t.Errorf("origin %s://%s, local %v; want https://bips.dev, not local", a.Scheme, a.Host, a.Local)
	}
	if a.Limits != (sites.Limits{MaxPages: 250, MaxDepth: 1}) || a.RateInterval != time.Second {
		t.Errorf("limits %+v, rate %v; want 250 pages, depth 1, 1 request/s (D-44, docs/compliance.md)", a.Limits, a.RateInterval)
	}

	// Seed: the home page, a listing page on the site.
	if bips.SeedURL != "https://bips.dev/" || !a.IsListing(bips.SeedURL) {
		t.Errorf("seed %q is not the home page listing", bips.SeedURL)
	}
	if norm, err := a.CheckURL(bips.SeedURL); err != nil || norm != bips.SeedURL {
		t.Errorf("CheckURL(seed) = %q, %v", norm, err)
	}
	// Live-fetch gate: open since Checkpoint E2; the worker warns at startup
	// without a contact, and the fetcher refuses every request (above).
	if _, err := a.CheckFetch(bips.SeedURL); err != nil {
		t.Errorf("CheckFetch(seed) = %v, want allowed", err)
	}
	if !a.NeedsContact() {
		t.Error("bips.dev does not need CRAWLER_CONTACT")
	}
	// The recorded robots.txt allows the seed and the BIP pages.
	rules := robots.Parse([]byte(bips.RecordedRobotsTxt))
	for _, path := range []string{"/", "/3/", "/9/", "/173/"} {
		if !rules.Allowed(fetch.ProductToken, path) {
			t.Errorf("recorded robots.txt disallows %s", path)
		}
	}

	// The practice site differs only in origin, Local and rate.
	demo, _ := r.Lookup(DemoFixtureName)
	if demo.Limits != a.Limits || !demo.IsListing(DemoFixtureSeedURL) || demo.Method != a.Method {
		t.Errorf("demo site %+v does not mirror Site A", demo.Limits)
	}
	if _, err := demo.CheckFetch(DemoFixtureSeedURL); err != nil {
		t.Errorf("demo seed: %v", err)
	}
}

// TestOnlySiteBUsesTheBrowser (D-79, D-85): Forkcast and its local
// synthetic copy are the only browser sites, and Forkcast carries every
// browser safeguard: a valid robots.txt required, a
// page scope and a separate resource scope, pilot-only (every request in a
// stage's budget), a per-page request limit and a render bound.
func TestOnlySiteBUsesTheBrowser(t *testing.T) {
	r, err := Registry()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range r.Sites() {
		if (s.Method == sites.FetchBrowser) != (s.Name == forkcast.Name || s.Name == ForkcastFixtureName) {
			t.Errorf("site %q uses fetch method %q; only Site B (forkcast) and its local copy are rendered in the browser", s.Name, s.Method)
		}
	}
	b, ok := r.Lookup(forkcast.Name)
	if !ok {
		t.Fatal("forkcast.org is not registered")
	}
	if !b.FetchEnabled || !b.PilotOnly || !b.RequireRobotsTxt || !b.StopOnFirstServerError || b.Local || b.InScope == nil || b.InResourceScope == nil {
		t.Errorf("Site B safeguards missing: %+v", b)
	}
	for _, s := range r.Sites() {
		if s.StopOnFirstServerError != (s.Name == forkcast.Name || s.Name == ForkcastFixtureName) {
			t.Errorf("site %q: StopOnFirstServerError = %v; only Site B (D-81), Sites A and C keep D-51", s.Name, s.StopOnFirstServerError)
		}
	}
	if b.RateInterval != 2*time.Second || b.RenderMaxRequests != 40 || b.RenderTimeout < 80*time.Second ||
		b.Limits != (sites.Limits{MaxPages: 121, MaxDepth: 1}) {
		t.Errorf("rate %v, render requests %d, render timeout %v, limits %+v", b.RateInterval, b.RenderMaxRequests, b.RenderTimeout, b.Limits)
	}
	if _, err := b.CheckPage(forkcast.SeedURL); err != nil {
		t.Errorf("seed refused: %v", err)
	}
	for _, raw := range []string{"https://forkcast.org/eips/7702/", "https://forkcast.org/calls/aa/003/",
		"https://forkcast.org/_astro/CallPage.vjQ_0P3N.js"} {
		if _, err := b.CheckPage(raw); !errors.Is(err, sites.ErrOutOfScope) {
			t.Errorf("CheckPage(%s) = %v, want ErrOutOfScope", raw, err)
		}
	}
	if _, err := b.CheckResource("https://forkcast.org/_astro/CallPage.vjQ_0P3N.js"); err != nil {
		t.Errorf("CheckResource(script) = %v", err)
	}
	if _, err := b.CheckResource(forkcast.SeedURL); !errors.Is(err, sites.ErrOutOfScope) {
		t.Errorf("CheckResource(page) = %v, want ErrOutOfScope: a page is never a resource", err)
	}
}

// TestSiteBIsPilotOnlyAndFailsClosed (D-77, D-79): without a pilot-capable
// limiter nothing is sent to Site B: not the page, not a script, not
// robots.txt. The local test server receives no request.
func TestSiteBIsPilotOnlyAndFailsClosed(t *testing.T) {
	var mu sync.Mutex
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		_, _ = w.Write([]byte("page"))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	b := SiteB()
	b.Scheme, b.Host, b.Local = u.Scheme, u.Host, true
	f, err := fetch.New(fetch.Options{Timeout: 5 * time.Second, MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.FetchForBrowser(context.Background(), b, srv.URL+"/calls/", fetch.FetchOptions{}); !errors.Is(err, sites.ErrPilotRefused) {
		t.Errorf("page: %v, want ErrPilotRefused", err)
	}
	if _, err := f.FetchResourceForBrowser(context.Background(), b, srv.URL+"/_astro/app.js", fetch.FetchOptions{}); !errors.Is(err, sites.ErrPilotRefused) {
		t.Errorf("script: %v, want ErrPilotRefused", err)
	}
	if _, err := f.FetchRobots(context.Background(), b); !errors.Is(err, sites.ErrPilotRefused) {
		t.Errorf("robots.txt: %v, want ErrPilotRefused", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if hits != 0 {
		t.Errorf("the server received %d request(s)", hits)
	}
}

// TestOnlyTheWorkerLinksTheBrowserFetcher: the browser fetcher and chromedp
// are linked into the worker command only, which starts Chrome only in
// browser mode (BROWSER_WORKER, D-63); no other service can start a browser.
func TestOnlyTheWorkerLinksTheBrowserFetcher(t *testing.T) {
	const module = "github.com/LaylaAbboud02/blockchain-governance-watch"
	cmds, err := exec.Command("go", "list", module+"/cmd/...").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	for _, cmd := range strings.Fields(string(cmds)) {
		out, err := exec.Command("go", "list", "-deps", cmd).Output()
		if err != nil {
			t.Fatalf("go list %s: %v", cmd, err)
		}
		links := false
		for _, pkg := range strings.Fields(string(out)) {
			if pkg == module+"/internal/browser" || strings.HasPrefix(pkg, "github.com/chromedp/") {
				links = true
			}
		}
		if want := cmd == module+"/cmd/worker"; links != want {
			t.Errorf("%s links the browser fetcher: %v, want %v", cmd, links, want)
		}
	}
}

// TestSiteCReadiness checks the bitcointalk.org definition a live crawl
// would use (D-61, D-75): origin, board 6 scope, limits, the 2 s shared rate,
// and that enabling it removed none of the gates. Without CRAWLER_CONTACT,
// without the site-wide stop or while the site is stopped, the fetcher
// refuses it (pages and robots.txt) before any network access, and
// crawlctl refuses to submit it without a contact. A closed local proxy
// catches any request that would get through. No request is sent.
func TestSiteCReadiness(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	r, err := Registry()
	if err != nil {
		t.Fatal(err)
	}
	c, ok := r.Lookup(bitcointalk.Name)
	if !ok {
		t.Fatal("bitcointalk.org is not registered")
	}
	if c.Scheme != "https" || c.Host != "bitcointalk.org" || c.Local || c.Method != sites.FetchHTTP {
		t.Errorf("origin %s://%s, local %v, method %s", c.Scheme, c.Host, c.Local, c.Method)
	}
	if c.Limits != (sites.Limits{MaxPages: 600, MaxDepth: 1}) || c.RateInterval != 2*time.Second {
		t.Errorf("limits %+v, rate %v; want 600 pages, depth 1, 1 request / 2 s (D-61, D-75)", c.Limits, c.RateInterval)
	}
	if bitcointalk.SeedURL != "https://bitcointalk.org/index.php?board=6.0" || !c.IsListing(bitcointalk.SeedURL) {
		t.Errorf("seed %q is not the board 6 listing page", bitcointalk.SeedURL)
	}
	if norm, err := c.CheckFetch(bitcointalk.SeedURL); err != nil || norm != bitcointalk.SeedURL {
		t.Errorf("CheckFetch(seed) = %q, %v", norm, err)
	}
	if !c.NeedsContact() {
		t.Error("an enabled real site must need CRAWLER_CONTACT")
	}
	// Scope (D-61): board 6 listing pages and topic first pages only.
	for raw, want := range map[string]bitcointalk.Kind{
		"https://bitcointalk.org/index.php?board=6.40":     bitcointalk.BoardPage,
		"https://bitcointalk.org/index.php?topic=5000.0":   bitcointalk.TopicPage,
		"https://bitcointalk.org/index.php?topic=5000.20":  bitcointalk.Other, // later topic pages
		"https://bitcointalk.org/index.php?board=1.0":      bitcointalk.Other, // another board
		"https://bitcointalk.org/index.php?action=profile": bitcointalk.Other,
		"https://bitcointalk.org/index.php?action=search":  bitcointalk.Other,
	} {
		u, _ := url.Parse(raw)
		if kind, _ := bitcointalk.Classify("https://bitcointalk.org", u); kind != want {
			t.Errorf("Classify(%s) = %v, want %v", raw, kind, want)
		}
	}

	tests := map[string]struct {
		opts fetch.Options
		want error
	}{
		"no contact":          {fetch.Options{Stopper: openStop{}}, sites.ErrContactRequired},
		"no site-wide stop":   {fetch.Options{Contact: "crawler@example.org"}, fetch.ErrNoStopper},
		"site stopped":        {fetch.Options{Contact: "crawler@example.org", Stopper: stoppedSite{}}, fetch.ErrSiteStopped},
		"no contact, no stop": {fetch.Options{}, sites.ErrContactRequired},
	}
	for name, tt := range tests {
		tt.opts.Timeout, tt.opts.MaxBytes = time.Second, 1<<20
		f, err := fetch.New(tt.opts)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Fetch(context.Background(), c, bitcointalk.SeedURL); !errors.Is(err, tt.want) {
			t.Errorf("%s: Fetch() = %v, want %v", name, err, tt.want)
		}
		if _, err := f.FetchRobots(context.Background(), c); !errors.Is(err, tt.want) {
			t.Errorf("%s: FetchRobots() = %v, want %v", name, err, tt.want)
		}
	}
	// The worker's startup check lists it among the sites that need a contact.
	if err := r.RequireContact(""); !errors.Is(err, sites.ErrContactRequired) || !strings.Contains(err.Error(), bitcointalk.Name) {
		t.Errorf("RequireContact(\"\") = %v, want ErrContactRequired naming %s", err, bitcointalk.Name)
	}
}

// TestSiteCScopeAcceptsThePilotAndRefusesTheRest (D-76): the production
// definition accepts exactly the pilot's seed shapes (board 6 listing pages
// and topic first pages, canonical) and refuses every other page of the
// origin at submission, before anything is written or sent.
func TestSiteCScopeAcceptsThePilotAndRefusesTheRest(t *testing.T) {
	r, err := Registry()
	if err != nil {
		t.Fatal(err)
	}
	pilot := []string{
		"https://bitcointalk.org/index.php?board=6.0",    // Pilot A
		"https://bitcointalk.org/index.php?board=6.40",   // Pilot B: second listing page
		"https://bitcointalk.org/index.php?topic=5000.0", // Pilot B: topic first pages
		"https://bitcointalk.org/index.php?topic=123456.0",
	}
	if _, _, err := submit.Validate(r, pilot); err != nil {
		t.Errorf("pilot seeds refused: %v", err)
	}
	for _, raw := range []string{
		"https://bitcointalk.org/",
		"https://bitcointalk.org/index.php",
		"https://bitcointalk.org/index.php?board=1.0",           // another board
		"https://bitcointalk.org/index.php?board=6.0;sort=last", // sorting variant
		"https://bitcointalk.org/index.php?topic=5000.20",       // later topic page
		"https://bitcointalk.org/index.php?topic=5000.msg1",     // single message
		"https://bitcointalk.org/index.php?topic=5000",          // non-canonical first page
		"https://bitcointalk.org/index.php?action=profile;u=1",
		"https://bitcointalk.org/index.php?action=search",
		"https://bitcointalk.org/robots.txt", // only through the robots.txt path
		"https://bitcointalk.org/sitemap.php",
	} {
		if _, _, err := submit.Validate(r, []string{raw}); !errors.Is(err, sites.ErrOutOfScope) {
			t.Errorf("submit.Validate(%s) = %v, want ErrOutOfScope", raw, err)
		}
	}
	// Site A and the local fixture sites have no page scope (unchanged).
	for _, raw := range []string{"https://bips.dev/authors/", "http://fixture-server:8080/anything"} {
		if s, norm, err := r.ForURL(raw); err != nil || !s.PageInScope(norm) {
			t.Errorf("%s: %v / in scope %v", raw, err, s.PageInScope(norm))
		}
	}
}

// TestSiteCOutOfScopeRequestsNeverReachTheServer (D-76) uses the production
// Site C definition on a local test server: out-of-scope seeds, page
// redirects to out-of-scope URLs and robots.txt redirects to any page are
// refused before the target receives a request; in-scope pages, in-scope
// redirects and robots.txt still work. Local fixtures only.
func TestSiteCOutOfScopeRequestsNeverReachTheServer(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.RequestURI()]++
		mu.Unlock()
		switch r.URL.RequestURI() {
		case "/robots.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("Sitemap: /sitemap.php\n"))
		case "/index.php?topic=5000.0": // redirects out of scope
			http.Redirect(w, r, "/index.php?action=profile;u=1", http.StatusFound)
		case "/index.php?topic=5001.0": // redirects within scope
			http.Redirect(w, r, "/index.php?topic=5002.0", http.StatusMovedPermanently)
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html><body>page</body></html>"))
		}
	}))
	defer srv.Close()
	got := func(uri string) int { mu.Lock(); defer mu.Unlock(); return hits[uri] }

	u, _ := url.Parse(srv.URL)
	c := SiteC() // production definition: adapter, scope, limits
	c.Scheme, c.Host, c.Local = u.Scheme, u.Host, true
	// The page-scope layer on its own; the pilot layer (D-77) is tested by
	// TestSiteCIsPilotOnlyAndFailsClosed and the ratelimit and e2e tests.
	c.PilotOnly = false
	f, err := fetch.New(fetch.Options{Timeout: 5 * time.Second, MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	for _, uri := range []string{"/", "/index.php?board=1.0", "/index.php?topic=5000.20",
		"/index.php?action=profile;u=1", "/index.php?action=search", "/robots.txt", "/sitemap.php"} {
		if _, err := f.Fetch(ctx, c, srv.URL+uri); !errors.Is(err, sites.ErrOutOfScope) {
			t.Errorf("Fetch(%s) = %v, want ErrOutOfScope", uri, err)
		}
		if n := got(uri); n != 0 {
			t.Errorf("%s received %d request(s) for an out-of-scope seed", uri, n)
		}
	}

	if _, err := f.Fetch(ctx, c, srv.URL+"/index.php?topic=5000.0"); !errors.Is(err, fetch.ErrRedirectNotAllowed) || !errors.Is(err, sites.ErrOutOfScope) {
		t.Errorf("out-of-scope redirect: %v, want ErrRedirectNotAllowed and ErrOutOfScope", err)
	}
	if got("/index.php?topic=5000.0") != 1 || got("/index.php?action=profile;u=1") != 0 {
		t.Errorf("redirect: page %d request(s), target %d; want 1 and 0", got("/index.php?topic=5000.0"), got("/index.php?action=profile;u=1"))
	}

	if res, err := f.Fetch(ctx, c, srv.URL+"/index.php?topic=5001.0"); err != nil || res.FinalURL != srv.URL+"/index.php?topic=5002.0" {
		t.Errorf("in-scope redirect: %+v, %v", res, err)
	}
	if res, err := f.Fetch(ctx, c, srv.URL+"/index.php?board=6.40"); err != nil || res.StatusCode != 200 {
		t.Errorf("in-scope page: %+v, %v", res, err)
	}
	if res, err := f.FetchRobots(ctx, c); err != nil || res.StatusCode != 200 || got("/robots.txt") != 1 {
		t.Errorf("robots.txt: %+v, %v, %d request(s)", res, err, got("/robots.txt"))
	}
}

// TestSiteCRobotsRedirectCannotReachAPage (D-76): the robots.txt path may
// only fetch robots.txt on a scoped site; a redirect to any page, even an
// in-scope one, is refused before the target is requested.
func TestSiteCRobotsRedirectCannotReachAPage(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.RequestURI()]++
		mu.Unlock()
		if r.URL.Path == "/robots.txt" {
			http.Redirect(w, r, "/index.php?board=6.0", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("page"))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	c := SiteC()
	c.Scheme, c.Host, c.Local = u.Scheme, u.Host, true
	c.PilotOnly = false // the scope layer on its own (D-76)
	f, err := fetch.New(fetch.Options{Timeout: 5 * time.Second, MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.FetchRobots(context.Background(), c); !errors.Is(err, sites.ErrOutOfScope) {
		t.Errorf("robots.txt redirect to a page: %v, want ErrOutOfScope", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if hits["/index.php?board=6.0"] != 0 {
		t.Error("the robots.txt redirect reached a page")
	}
}

// TestSiteCIsPilotOnlyAndFailsClosed (D-77): the production Site C is
// pilot-only, every other site is not, and a fetcher whose limiter cannot
// release pilot requests sends nothing to it, robots.txt included: the
// local test server receives no request.
func TestSiteCIsPilotOnlyAndFailsClosed(t *testing.T) {
	r, err := Registry()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range r.Sites() {
		if s.PilotOnly != (s.Name == bitcointalk.Name || s.Name == forkcast.Name || s.Name == ForkcastFixtureName) {
			t.Errorf("site %q: PilotOnly = %v; only bitcointalk.org, forkcast.org and its local copy are pilot-only (D-77, D-79, D-85)", s.Name, s.PilotOnly)
		}
	}
	var mu sync.Mutex
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		_, _ = w.Write([]byte("page"))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	c := SiteC()
	c.Scheme, c.Host, c.Local = u.Scheme, u.Host, true
	f, err := fetch.New(fetch.Options{Timeout: 5 * time.Second, MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Fetch(context.Background(), c, srv.URL+"/index.php?board=6.0"); !errors.Is(err, sites.ErrPilotRefused) {
		t.Errorf("page: %v, want ErrPilotRefused", err)
	}
	if _, err := f.FetchRobots(context.Background(), c); !errors.Is(err, sites.ErrPilotRefused) {
		t.Errorf("robots.txt: %v, want ErrPilotRefused", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if hits != 0 {
		t.Errorf("the server received %d request(s)", hits)
	}
}

// openStop is a site-wide stop that would allow every request, so only the
// live-fetch gate can refuse one.
type openStop struct{}

func (openStop) Authorize(context.Context, sites.Site) error { return nil }

func (openStop) Observe(context.Context, sites.Site, fetch.Ticket, fetch.Response) error {
	return errors.New("no request may be sent")
}

// TestForkcastFixtureKeepsSiteBSafeguards (D-85): the local synthetic
// Forkcast site used to validate the browser worker container is Site B
// with only its origin, the Local flag, the rate and the render bound
// changed; every browser safeguard is kept, and URLs of the real site never
// resolve to it.
func TestForkcastFixtureKeepsSiteBSafeguards(t *testing.T) {
	r, err := Registry()
	if err != nil {
		t.Fatal(err)
	}
	f, ok := r.Lookup(ForkcastFixtureName)
	if !ok {
		t.Fatal("the synthetic Forkcast site is not registered")
	}
	b := SiteB()
	if f.Method != sites.FetchBrowser || !f.FetchEnabled || !f.PilotOnly || !f.RequireRobotsTxt ||
		!f.StopOnFirstServerError || f.InScope == nil || f.InResourceScope == nil || f.CacheableScript == nil {
		t.Errorf("safeguards missing: %+v", f)
	}
	if f.RenderWait != b.RenderWait || f.RenderClick != b.RenderClick || f.RenderClickWait != b.RenderClickWait ||
		f.RenderSettle != b.RenderSettle || f.RenderMaxRequests != b.RenderMaxRequests || f.Limits != b.Limits {
		t.Errorf("render settings or limits differ from Site B: %+v", f)
	}
	if !f.Local || f.NeedsContact() || f.RateInterval != ForkcastFixtureRateInterval ||
		f.RenderTimeout != ForkcastFixtureRenderTimeout || f.RenderTimeout > 60*time.Second {
		t.Errorf("local %v, rate %v, render timeout %v", f.Local, f.RateInterval, f.RenderTimeout)
	}
	if s, norm, err := r.ForURL(ForkcastFixtureSeedURL); err != nil || s.Name != ForkcastFixtureName || norm != ForkcastFixtureSeedURL {
		t.Errorf("ForURL(seed) = %q, %q, %v", s.Name, norm, err)
	}
	if !f.IsListing(ForkcastFixtureSeedURL) {
		t.Error("the seed is not the calls listing")
	}
	base := ForkcastFixtureScheme + "://" + ForkcastFixtureHost
	if _, err := f.CheckPage(base + "/calls/acde/300/"); err != nil {
		t.Errorf("call page refused: %v", err)
	}
	if _, err := f.CheckPage(base + "/eips/7702/"); !errors.Is(err, sites.ErrOutOfScope) {
		t.Errorf("CheckPage(eip) = %v, want ErrOutOfScope", err)
	}
	if _, err := f.CheckResource(ForkcastFixtureSeedURL); !errors.Is(err, sites.ErrOutOfScope) {
		t.Errorf("CheckResource(page) = %v, want ErrOutOfScope", err)
	}
	if s, _, err := r.ForURL(forkcast.SeedURL); err != nil || s.Name != forkcast.Name {
		t.Errorf("ForURL(forkcast.org) = %q, %v; the real site must stay Site B", s.Name, err)
	}
}
