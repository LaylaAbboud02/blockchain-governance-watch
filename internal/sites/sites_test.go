package sites

import (
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
)

func noopExtract(string, []byte) (document.Document, error) { return document.Document{}, nil }

func testSite(name, scheme, host string, enabled bool) Site {
	return Site{Name: name, Scheme: scheme, Host: host, Method: FetchHTTP, FetchEnabled: enabled, Extract: noopExtract}
}

func TestSiteValidate(t *testing.T) {
	valid := []Site{
		testSite("bips", "https", "bips.dev", false),
		testSite("local", "http", "127.0.0.1:54321", true),
		{Name: "rendered", Scheme: "http", Host: "127.0.0.1:54322", Method: FetchBrowser, RenderWait: "#content",
			Extract: noopExtract},
	}
	for _, s := range valid {
		if err := s.Validate(); err != nil {
			t.Errorf("Validate(%s) = %v, want nil", s.Name, err)
		}
	}

	invalid := map[string]Site{
		"empty name":         testSite("", "https", "bips.dev", false),
		"bad scheme":         testSite("x", "ftp", "bips.dev", false),
		"empty host":         testSite("x", "https", "", false),
		"uppercase host":     testSite("x", "https", "BIPS.dev", false),
		"default port":       testSite("x", "https", "bips.dev:443", false),
		"host with path":     testSite("x", "https", "bips.dev/9", false),
		"unsupported method": {Name: "x", Scheme: "https", Host: "bips.dev", Method: "ftp", Extract: noopExtract},
		"browser without render wait": {Name: "x", Scheme: "https", Host: "gov.example", Method: FetchBrowser,
			Extract: noopExtract},
		"render wait on HTTP site": {Name: "x", Scheme: "https", Host: "bips.dev", Method: FetchHTTP,
			RenderWait: "#content", Extract: noopExtract},
		"render click on HTTP site": {Name: "x", Scheme: "https", Host: "bips.dev", Method: FetchHTTP,
			RenderClick: "button", RenderClickWait: "#more", Extract: noopExtract},
		"render click without its wait": {Name: "x", Scheme: "https", Host: "gov.example", Method: FetchBrowser,
			RenderWait: "#content", RenderClick: "button", Extract: noopExtract},
		"render click wait without a click": {Name: "x", Scheme: "https", Host: "gov.example", Method: FetchBrowser,
			RenderWait: "#content", RenderClickWait: "#more", Extract: noopExtract},
		"missing extractor": {Name: "x", Scheme: "https", Host: "bips.dev", Method: FetchHTTP},
		"listing without links": {Name: "x", Scheme: "https", Host: "bips.dev", Method: FetchHTTP, Extract: noopExtract,
			IsListing: func(string) bool { return true }},
		"negative limits": {Name: "x", Scheme: "https", Host: "bips.dev", Method: FetchHTTP, Extract: noopExtract,
			Limits: Limits{MaxPages: -1}},
		"cacheable scripts on HTTP site": {Name: "x", Scheme: "https", Host: "bips.dev", Method: FetchHTTP,
			CacheableScript: regexp.MustCompile(`^/a\.js$`), Extract: noopExtract},
		"unanchored cacheable scripts": {Name: "x", Scheme: "https", Host: "gov.example", Method: FetchBrowser,
			RenderWait: "#content", CacheableScript: regexp.MustCompile(`/_astro/.*\.js`), Extract: noopExtract},
		"host with userinfo":   testSite("x", "https", "user@bips.dev", false),
		"trailing dot in host": testSite("x", "https", "bips.dev.", false),
	}
	for name, s := range invalid {
		if err := s.Validate(); err == nil {
			t.Errorf("%s: Validate() = nil, want error", name)
		}
	}
}

func TestCheckURL(t *testing.T) {
	s := testSite("bips", "https", "bips.dev", false)

	norm, err := s.CheckURL("HTTPS://BIPS.dev:443/9/#abstract")
	if err != nil {
		t.Fatalf("CheckURL() error = %v", err)
	}
	if norm != "https://bips.dev/9/" {
		t.Errorf("CheckURL() = %q, want https://bips.dev/9/", norm)
	}

	for _, raw := range []string{
		"http://bips.dev/9/",       // wrong scheme (downgrade)
		"https://bips.dev:8443/9/", // wrong port
		"https://evil.example/9/",  // other host
		"https://sub.bips.dev/9/",  // subdomain
		"https://bips.dev.evil.example/9/",
	} {
		if _, err := s.CheckURL(raw); !errors.Is(err, ErrURLNotAllowed) {
			t.Errorf("CheckURL(%q) error = %v, want ErrURLNotAllowed", raw, err)
		}
	}
	if _, err := s.CheckURL("not a url"); err == nil {
		t.Error("CheckURL(relative) = nil error, want error")
	}
}

func TestCheckFetchHonorsGate(t *testing.T) {
	disabled := testSite("bips", "https", "bips.dev", false)
	if _, err := disabled.CheckFetch("https://bips.dev/9/"); !errors.Is(err, ErrFetchDisabled) {
		t.Errorf("CheckFetch() on disabled site error = %v, want ErrFetchDisabled", err)
	}

	local := testSite("local", "http", "127.0.0.1:54321", true)
	if _, err := local.CheckFetch("http://127.0.0.1:54321/9/"); err != nil {
		t.Errorf("CheckFetch() on enabled local site error = %v", err)
	}
	// The gate never widens the allowed origin.
	if _, err := local.CheckFetch("http://127.0.0.1:54322/9/"); !errors.Is(err, ErrURLNotAllowed) {
		t.Errorf("CheckFetch(other port) error = %v, want ErrURLNotAllowed", err)
	}
}

func TestRegistry(t *testing.T) {
	a := testSite("a", "https", "a.example", false)
	b := testSite("b", "http", "127.0.0.1:8080", true)
	r, err := NewRegistry(a, b)
	if err != nil {
		t.Fatalf("NewRegistry() error = %v", err)
	}

	if s, ok := r.Lookup("b"); !ok || s.Host != b.Host {
		t.Errorf("Lookup(b) = %+v, %v", s, ok)
	}
	if _, ok := r.Lookup("missing"); ok {
		t.Error("Lookup(missing) found a site")
	}

	s, norm, err := r.ForURL("https://A.example/x?b=2&a=1")
	if err != nil || s.Name != "a" || norm != "https://a.example/x?a=1&b=2" {
		t.Errorf("ForURL() = %q, %q, %v", s.Name, norm, err)
	}
	if _, _, err := r.ForURL("https://unknown.example/"); !errors.Is(err, ErrURLNotAllowed) {
		t.Errorf("ForURL(unknown) error = %v, want ErrURLNotAllowed", err)
	}

	if got := r.Sites(); len(got) != 2 || got[0].Name != "a" || got[1].Name != "b" {
		t.Errorf("Sites() = %+v", got)
	}
}

func TestNewRegistryRejectsConflicts(t *testing.T) {
	a := testSite("a", "https", "a.example", false)
	if _, err := NewRegistry(a, testSite("a", "https", "other.example", false)); err == nil {
		t.Error("duplicate name accepted")
	}
	if _, err := NewRegistry(a, testSite("other", "https", "a.example", false)); err == nil {
		t.Error("duplicate origin accepted")
	}
	if _, err := NewRegistry(testSite("", "https", "a.example", false)); err == nil {
		t.Error("invalid site accepted")
	}
}

func TestLocalOnlyForLocalHosts(t *testing.T) {
	for _, host := range []string{"fixture-server:8080", "127.0.0.1:54321", "[::1]:8080", "localhost:8080", "robots.test:8080", "app.localhost"} {
		s := testSite("x", "http", host, true)
		s.Local = true
		if err := s.Validate(); err != nil {
			t.Errorf("local site on %s: Validate() = %v", host, err)
		}
	}
	for _, host := range []string{"bips.dev", "www.example.org", "10.0.0.1", "192.168.1.10:8080", "bips.dev.evil.com"} {
		s := testSite("x", "https", host, true)
		s.Local = true
		if err := s.Validate(); err == nil {
			t.Errorf("local site on public host %s accepted", host)
		}
	}
}

// TestRequireContact: the worker's startup check fails closed when a real
// site can be fetched without a crawler contact (D-33, D-50).
func TestRequireContact(t *testing.T) {
	local := testSite("demo", "http", "fixture-server:8080", true)
	local.Local = true
	disabled := testSite("bips", "https", "bips.dev", false)
	enabled := testSite("live", "https", "example.org", true)

	safe, err := NewRegistry(disabled, local)
	if err != nil {
		t.Fatal(err)
	}
	if err := safe.RequireContact(""); err != nil {
		t.Errorf("disabled real site and a local site: %v, want nil", err)
	}

	live, err := NewRegistry(disabled, local, enabled)
	if err != nil {
		t.Fatal(err)
	}
	for _, contact := range []string{"", "   "} {
		err := live.RequireContact(contact)
		if !errors.Is(err, ErrContactRequired) || !strings.Contains(err.Error(), "live (https://example.org)") {
			t.Errorf("RequireContact(%q) = %v, want ErrContactRequired naming the site", contact, err)
		}
	}
	if err := live.RequireContact("crawler@example.org"); err != nil {
		t.Errorf("with a contact: %v", err)
	}
	if !enabled.NeedsContact() || local.NeedsContact() || disabled.NeedsContact() {
		t.Error("NeedsContact: want true only for the enabled real site")
	}
}

// TestResourceScopeIsSeparateFromPageScope (D-80): a browser site's scripts
// and data files are checked against its resource scope only, never its
// page scope, and a resource rule never admits a page.
func TestResourceScopeIsSeparateFromPageScope(t *testing.T) {
	s := testSite("b", "https", "example.org", true)
	s.Method, s.RenderWait = FetchBrowser, "main"
	s.InScope = func(u string) bool { return u == "https://example.org/calls/" }
	s.InResourceScope = func(u string) bool { return strings.HasPrefix(u, "https://example.org/_astro/") }
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CheckResource("https://example.org/_astro/app.js"); err != nil {
		t.Errorf("script refused: %v", err)
	}
	if _, err := s.CheckPage("https://example.org/_astro/app.js"); !errors.Is(err, ErrOutOfScope) {
		t.Errorf("script accepted as a page: %v", err)
	}
	if _, err := s.CheckResource("https://example.org/calls/"); !errors.Is(err, ErrOutOfScope) {
		t.Errorf("page accepted as a resource: %v", err)
	}
	if _, err := s.CheckResource("https://other.example/_astro/app.js"); !errors.Is(err, ErrURLNotAllowed) {
		t.Errorf("other origin: %v", err)
	}
	s.FetchEnabled = false
	if _, err := s.CheckResource("https://example.org/_astro/app.js"); !errors.Is(err, ErrFetchDisabled) {
		t.Errorf("disabled site: %v", err)
	}
}

func TestRenderSettingsAndRequestBudget(t *testing.T) {
	h := testSite("h", "https", "example.org", true)
	h.Limits = Limits{MaxPages: 600}
	if h.PageRequests() != 1 || h.MaxCrawlRequests() != 601 {
		t.Errorf("plain HTTP: %d per page, %d per crawl; want 1 and 601", h.PageRequests(), h.MaxCrawlRequests())
	}
	h.RenderSettle = time.Second
	if err := h.Validate(); err == nil {
		t.Error("render settings accepted on a plain-HTTP site")
	}

	b := testSite("b", "https", "example.org", true)
	b.Method, b.RenderWait, b.RateInterval = FetchBrowser, "main", 2*time.Second
	b.Limits = Limits{MaxPages: 121}
	if b.PageRequests() != 1+DefaultRenderMaxRequests {
		t.Errorf("default per-page requests = %d", b.PageRequests())
	}
	b.RenderMaxRequests = 40
	if b.PageRequests() != 41 || b.MaxCrawlRequests() != 121*41+1 {
		t.Errorf("browser: %d per page, %d per crawl", b.PageRequests(), b.MaxCrawlRequests())
	}
	b.RenderTimeout = 60 * time.Second // 40 requests at 2 s need 80 s
	if err := b.Validate(); err == nil {
		t.Error("a render timeout shorter than the page's rate-limited requests was accepted")
	}
	b.RenderTimeout = 120 * time.Second
	if err := b.Validate(); err != nil {
		t.Errorf("valid browser site: %v", err)
	}
	// A slow TLS handshake must fit in the render too (D-82).
	b.TLSHandshakeTimeout = 50 * time.Second // 80 s + 50 s > 120 s
	if err := b.Validate(); err == nil {
		t.Error("a render timeout without room for one slow TLS handshake was accepted")
	}
	b.TLSHandshakeTimeout = 30 * time.Second
	if err := b.Validate(); err != nil {
		t.Errorf("valid browser site with a 30 s handshake: %v", err)
	}
	b.TLSHandshakeTimeout = -time.Second
	if err := b.Validate(); err == nil {
		t.Error("negative TLS handshake timeout accepted")
	}
	b.TLSHandshakeTimeout = 0
	b.RenderSettle = -time.Second
	if err := b.Validate(); err == nil {
		t.Error("negative settle accepted")
	}
}
