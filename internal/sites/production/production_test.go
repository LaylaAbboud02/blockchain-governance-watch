package production

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/robots"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bitcointalk"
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
// D-72 and D-75. Exactly four sites can be fetched: bips.dev (enabled in
// Checkpoint E2) and bitcointalk.org (enabled on 2026-11-30, D-75), real
// sites that need CRAWLER_CONTACT, and the demo fixture site at exactly
// http://fixture-server:8080 and the benchmark site at exactly
// http://bench-server:8080, the only two sites marked Local. Site B
// (gov.tools) is not registered (D-60). Enabling any other site must be a
// deliberate, reviewed change to this test.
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
		isSiteA := s.Name == bips.Name && s.Scheme == "https" && s.Host == bips.Host
		isSiteC := s.Name == bitcointalk.Name && s.Scheme == "https" && s.Host == bitcointalk.Host
		if s.Name == bitcointalk.Name && !isSiteC {
			t.Errorf("site C has origin %s://%s, want exactly https://bitcointalk.org", s.Scheme, s.Host)
		}
		if s.FetchEnabled && !isDemo && !isSiteA && !isSiteC {
			t.Errorf("site %q (%s://%s) has fetching enabled; only bips.dev, bitcointalk.org, the demo and the benchmark site may (D-49, D-75)", s.Name, s.Scheme, s.Host)
		}
		if (isDemo || isSiteA || isSiteC) && !s.FetchEnabled {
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
	// Site B stays unregistered and disabled (D-60).
	if _, ok := r.Lookup("govtool"); ok {
		t.Error("gov.tools (Site B) is registered; it stays out of the production registry (D-60)")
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

// No headless browser is deployed yet (O-4): the worker routes only plain
// HTTP (cmd/worker), so no production site may use the browser method until
// Site B and its deployment are approved.
func TestNoProductionSiteUsesTheBrowserYet(t *testing.T) {
	r, err := Registry()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range r.Sites() {
		if s.Method != sites.FetchHTTP {
			t.Errorf("site %q uses fetch method %q; only plain HTTP is deployed", s.Name, s.Method)
		}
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

// openStop is a site-wide stop that would allow every request, so only the
// live-fetch gate can refuse one.
type openStop struct{}

func (openStop) Authorize(context.Context, sites.Site) error { return nil }

func (openStop) Observe(context.Context, sites.Site, fetch.Ticket, fetch.Response) error {
	return errors.New("no request may be sent")
}
