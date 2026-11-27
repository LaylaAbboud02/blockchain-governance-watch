package production

import (
	"errors"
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

// TestOnlyTheDemoFixtureSiteCanBeFetched guards D-27, D-38 and D-49. The
// safeguards for live crawling now exist (robots.txt, the shared rate
// limiter, 429/Retry-After handling and the required crawler contact), but
// every real site keeps refusing fetches until live crawling is explicitly
// authorized (Checkpoint E). The single exception is the demo fixture site
// at exactly http://fixture-server:8080, the only site marked Local.
// Enabling any other site must be a deliberate, reviewed change to this test.
func TestOnlyTheDemoFixtureSiteCanBeFetched(t *testing.T) {
	r, err := Registry()
	if err != nil {
		t.Fatalf("Registry() error = %v", err)
	}
	for _, s := range r.Sites() {
		isDemo := s.Name == DemoFixtureName && s.Scheme == "http" && s.Host == "fixture-server:8080"
		if s.FetchEnabled && !isDemo {
			t.Errorf("site %q (%s://%s) has fetching enabled; real-site fetching is not allowed yet (D-27)", s.Name, s.Scheme, s.Host)
		}
		if isDemo && !s.FetchEnabled {
			t.Errorf("demo fixture site has fetching disabled")
		}
		if s.Name == DemoFixtureName && !isDemo {
			t.Errorf("demo fixture site has origin %s://%s, want exactly http://fixture-server:8080 (D-38)", s.Scheme, s.Host)
		}
		if s.Local != isDemo {
			t.Errorf("site %q: Local = %v; only the demo fixture site may skip CRAWLER_CONTACT (D-50)", s.Name, s.Local)
		}
	}
	// The worker starts without a contact today, because no real site can
	// be fetched yet.
	if err := r.RequireContact(""); err != nil {
		t.Errorf("RequireContact(\"\") = %v", err)
	}

	bips, ok := r.Lookup("bips")
	if !ok {
		t.Fatal("bips site missing")
	}
	if _, err := bips.CheckFetch("https://bips.dev/9/"); !errors.Is(err, sites.ErrFetchDisabled) {
		t.Errorf("bips.dev CheckFetch() error = %v, want ErrFetchDisabled", err)
	}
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
// crawl will use (Checkpoint D): seed, scope, limits, rate, robots.txt,
// live-fetch gate and crawler contact. Fetching stays disabled.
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
	// Live-fetch gate: still closed.
	if _, err := a.CheckFetch(bips.SeedURL); !errors.Is(err, sites.ErrFetchDisabled) {
		t.Errorf("CheckFetch(seed) = %v, want ErrFetchDisabled", err)
	}
	// Once enabled (Checkpoint E), the worker refuses to start without a
	// contact.
	enabled := a
	enabled.FetchEnabled = true
	live, err := sites.NewRegistry(enabled, DemoFixtureSite())
	if err != nil {
		t.Fatal(err)
	}
	if err := live.RequireContact(""); !errors.Is(err, sites.ErrContactRequired) {
		t.Errorf("enabled bips.dev without a contact: %v, want ErrContactRequired", err)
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
