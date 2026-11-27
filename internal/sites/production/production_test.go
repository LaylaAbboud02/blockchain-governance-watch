package production

import (
	"errors"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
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

// TestOnlyTheDemoFixtureSiteCanBeFetched guards D-27 and D-38. Until
// Milestone 3 adds robots.txt enforcement, the shared rate limiter, a
// required crawler contact and 429/Retry-After handling, and live crawling
// is explicitly authorized, every real site refuses fetching. The single
// exception is the demo fixture site at exactly http://fixture-server:8080.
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
