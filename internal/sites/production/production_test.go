package production

import (
	"errors"
	"testing"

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
	if _, _, err := r.ForURL("http://127.0.0.1:8080/9/"); !errors.Is(err, sites.ErrURLNotAllowed) {
		t.Errorf("ForURL(local server) error = %v, want ErrURLNotAllowed", err)
	}
}

// TestNoRealSiteCanBeFetched guards D-27: until Milestone 3 adds robots.txt
// enforcement, the shared rate limiter, a required crawler contact and
// 429/Retry-After handling, and live crawling is explicitly authorized,
// every production site refuses fetching. Enabling a site must be a
// deliberate, reviewed change to this test.
func TestNoRealSiteCanBeFetched(t *testing.T) {
	r, err := Registry()
	if err != nil {
		t.Fatalf("Registry() error = %v", err)
	}
	for _, s := range r.Sites() {
		if s.FetchEnabled {
			t.Errorf("site %q has fetching enabled; real-site fetching is not allowed yet (D-27)", s.Name)
		}
		url := s.Scheme + "://" + s.Host + "/"
		if _, err := s.CheckFetch(url); !errors.Is(err, sites.ErrFetchDisabled) {
			t.Errorf("site %q: CheckFetch() error = %v, want ErrFetchDisabled", s.Name, err)
		}
	}
}
