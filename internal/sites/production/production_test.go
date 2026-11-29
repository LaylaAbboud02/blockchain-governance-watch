package production

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/robots"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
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

// TestOnlyApprovedSitesCanBeFetched guards D-27, D-38, D-49 and D-54.
// Exactly two sites can be fetched: bips.dev (enabled in Checkpoint E2,
// a real site that needs CRAWLER_CONTACT) and the demo fixture site at
// exactly http://fixture-server:8080, the only site marked Local. Enabling
// any other site must be a deliberate, reviewed change to this test.
func TestOnlyApprovedSitesCanBeFetched(t *testing.T) {
	r, err := Registry()
	if err != nil {
		t.Fatalf("Registry() error = %v", err)
	}
	for _, s := range r.Sites() {
		isDemo := s.Name == DemoFixtureName && s.Scheme == "http" && s.Host == "fixture-server:8080"
		isSiteA := s.Name == bips.Name && s.Scheme == "https" && s.Host == bips.Host
		if s.FetchEnabled && !isDemo && !isSiteA {
			t.Errorf("site %q (%s://%s) has fetching enabled; only bips.dev and the demo site may (D-49)", s.Name, s.Scheme, s.Host)
		}
		if (isDemo || isSiteA) && !s.FetchEnabled {
			t.Errorf("site %q has fetching disabled", s.Name)
		}
		if s.Name == DemoFixtureName && !isDemo {
			t.Errorf("demo fixture site has origin %s://%s, want exactly http://fixture-server:8080 (D-38)", s.Scheme, s.Host)
		}
		if s.Name == bips.Name && !isSiteA {
			t.Errorf("site A has origin %s://%s, want exactly https://bips.dev", s.Scheme, s.Host)
		}
		if s.Local != isDemo {
			t.Errorf("site %q: Local = %v; only the demo fixture site may skip CRAWLER_CONTACT (D-50)", s.Name, s.Local)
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
	// The shared definition in package bips stays disabled: tests built on
	// it can never reach bips.dev.
	if _, err := bips.Site().CheckFetch("https://bips.dev/9/"); !errors.Is(err, sites.ErrFetchDisabled) {
		t.Errorf("bips.Site() CheckFetch() error = %v, want ErrFetchDisabled", err)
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

func (stoppedSite) Authorize(context.Context, sites.Site) (fetch.Ticket, error) {
	return fetch.Ticket{}, fmt.Errorf("%w: test", fetch.ErrSiteStopped)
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

// The browser fetcher is not deployed (O-4): no service may link it, so it
// cannot be used for a real site by accident. Lifting this is part of the
// approved browser-worker deployment (M5-B or later).
func TestNoServiceLinksTheBrowserFetcher(t *testing.T) {
	const module = "github.com/LaylaAbboud02/blockchain-governance-watch"
	out, err := exec.Command("go", "list", "-deps", module+"/cmd/...").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	for _, pkg := range strings.Fields(string(out)) {
		if pkg == module+"/internal/browser" || strings.HasPrefix(pkg, "github.com/chromedp/") {
			t.Errorf("a service links %s", pkg)
		}
	}
}
