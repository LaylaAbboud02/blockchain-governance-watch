package fetch

// All tests use local httptest servers on 127.0.0.1; nothing contacts a real site.

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
)

const (
	testContact = "test@example.org"
	testUA      = "BlockchainGovernanceWatch/0.1 (+https://github.com/LaylaAbboud02/blockchain-governance-watch; test@example.org)"
)

const page = "<html><head><title>T</title></head><body><p>hello</p></body></html>"

// localSite returns a fetch-enabled site for an httptest server.
func localSite(t *testing.T, serverURL string) sites.Site {
	t.Helper()
	u, err := url.Parse(serverURL)
	if err != nil {
		t.Fatal(err)
	}
	s := sites.Site{
		Name: "local-" + u.Port(), Scheme: u.Scheme, Host: u.Host, Method: sites.FetchHTTP, FetchEnabled: true,
		Extract: func(string, []byte) (document.Document, error) { return document.Document{}, nil },
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	return s
}

func newFetcher(t *testing.T, opts Options) *Fetcher {
	t.Helper()
	if opts.Timeout == 0 {
		opts.Timeout = 5 * time.Second
	}
	if opts.MaxBytes == 0 {
		opts.MaxBytes = 1 << 20
	}
	if opts.Contact == "" {
		opts.Contact = testContact
	}
	if opts.Stopper == nil {
		// Test sites are not marked Local, so they need a site stop (D-51).
		opts.Stopper = &fakeStopper{}
	}
	f, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func htmlHandler(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(body))
	}
}

func wantFetchError(t *testing.T, err error, kind Kind, retryable bool) {
	t.Helper()
	var fe *Error
	if !errors.As(err, &fe) {
		t.Fatalf("error = %v (%T), want *fetch.Error", err, err)
	}
	if fe.Kind != kind || fe.Retryable != retryable {
		t.Fatalf("error kind/retryable = %s/%v, want %s/%v (%v)", fe.Kind, fe.Retryable, kind, retryable, fe)
	}
	if IsRetryable(err) != retryable {
		t.Fatalf("IsRetryable() = %v, want %v", !retryable, retryable)
	}
}

func TestUserAgent(t *testing.T) {
	if got := UserAgent(""); got != "BlockchainGovernanceWatch/0.1 (+https://github.com/LaylaAbboud02/blockchain-governance-watch)" {
		t.Errorf("UserAgent(\"\") = %q", got)
	}
	if got := UserAgent("test@example.org"); got != testUA {
		t.Errorf("UserAgent(contact) = %q", got)
	}
}

func TestNewRejectsInvalidOptions(t *testing.T) {
	for name, opts := range map[string]Options{
		"no timeout":         {MaxBytes: 1},
		"no max bytes":       {Timeout: time.Second},
		"negative redirects": {Timeout: time.Second, MaxBytes: 1, MaxRedirects: -1},
	} {
		if _, err := New(opts); err == nil {
			t.Errorf("%s: New() error = nil", name)
		}
	}
}

func TestFetchOK(t *testing.T) {
	var gotUA, gotAccept string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA, gotAccept = r.UserAgent(), r.Header.Get("Accept")
		w.Header().Set("ETag", `W/"v1"`)
		w.Header().Set("Last-Modified", "Thu, 26 Nov 2026 05:46:21 GMT")
		htmlHandler(page)(w, r)
	}))
	defer srv.Close()

	before := time.Now().UTC()
	r, err := newFetcher(t, Options{}).Fetch(context.Background(), localSite(t, srv.URL), srv.URL+"/9/#frag")
	if err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}
	if gotUA != testUA {
		t.Errorf("User-Agent = %q, want %q", gotUA, testUA)
	}
	if gotAccept != "text/html,application/xhtml+xml" {
		t.Errorf("Accept = %q", gotAccept)
	}
	if r.Outcome != OK || r.StatusCode != 200 || string(r.Body) != page {
		t.Errorf("Result = %s %d %q", r.Outcome, r.StatusCode, r.Body)
	}
	if r.RequestedURL != srv.URL+"/9/" || r.FinalURL != r.RequestedURL {
		t.Errorf("RequestedURL/FinalURL = %q/%q, want %s/9/ for both", r.RequestedURL, r.FinalURL, srv.URL)
	}
	if r.ContentType != "text/html; charset=utf-8" || r.ETag != `W/"v1"` || r.LastModified == "" {
		t.Errorf("metadata = %q %q %q", r.ContentType, r.ETag, r.LastModified)
	}
	if r.FetchedAt.Before(before) || r.FetchedAt.Location() != time.UTC {
		t.Errorf("FetchedAt = %v", r.FetchedAt)
	}
}

func TestFetchRefusesBeforeAnyRequest(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		htmlHandler(page)(w, r)
	}))
	defer srv.Close()
	f := newFetcher(t, Options{})
	site := localSite(t, srv.URL)

	disabled := site
	disabled.FetchEnabled = false
	_, err := f.Fetch(context.Background(), disabled, srv.URL+"/9/")
	wantFetchError(t, err, KindRefused, false)
	if !errors.Is(err, sites.ErrFetchDisabled) {
		t.Errorf("error = %v, want ErrFetchDisabled", err)
	}

	other := httptest.NewServer(htmlHandler(page))
	defer other.Close()
	_, err = f.Fetch(context.Background(), site, other.URL+"/9/")
	wantFetchError(t, err, KindRefused, false)
	if !errors.Is(err, sites.ErrURLNotAllowed) {
		t.Errorf("error = %v, want ErrURLNotAllowed", err)
	}

	browser := site
	browser.Method = "browser"
	_, err = f.Fetch(context.Background(), browser, srv.URL+"/9/")
	wantFetchError(t, err, KindRefused, false)

	if n := hits.Load(); n != 0 {
		t.Errorf("server received %d requests, want 0", n)
	}
}

func TestFetchStatusClassification(t *testing.T) {
	tests := []struct {
		status      int
		contentType string
		want        Outcome
	}{
		{200, "text/html; charset=utf-8", OK},
		{200, "application/xhtml+xml", OK},
		{200, "application/json", Permanent},
		{200, "", Permanent},
		{204, "text/html", Permanent},
		{304, "text/html", NotModified},
		{400, "text/html", Permanent},
		{401, "text/html", Permanent},
		{403, "text/html", Permanent},
		{404, "text/html", Permanent},
		{410, "text/html", Permanent},
		{408, "text/html", Retryable},
		{429, "text/html", Retryable},
		{500, "text/html", Retryable},
		{501, "text/html", Permanent}, // Not Implemented
		{502, "text/html", Retryable},
		{503, "text/html", Retryable},
		{504, "text/html", Retryable},
		{505, "text/html", Permanent}, // HTTP Version Not Supported
		{507, "text/html", Retryable}, // Insufficient Storage
		{511, "text/html", Permanent}, // Network Authentication Required (login wall)
		{520, "text/html", Retryable}, // Cloudflare: unknown error from the origin
		{522, "text/html", Retryable}, // Cloudflare: connection to the origin timed out
		{599, "text/html", Retryable}, // highest valid status code
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status, _ := strconv.Atoi(r.URL.Query().Get("status"))
		if ct := r.URL.Query().Get("ct"); ct != "" {
			w.Header().Set("Content-Type", ct)
		} else {
			w.Header()["Content-Type"] = nil // suppress content sniffing
		}
		w.WriteHeader(status)
		if status != 204 && status != 304 {
			_, _ = w.Write([]byte(page))
		}
	}))
	defer srv.Close()
	f := newFetcher(t, Options{})
	site := localSite(t, srv.URL)

	for _, tt := range tests {
		q := url.Values{"status": {strconv.Itoa(tt.status)}, "ct": {tt.contentType}}
		r, err := f.Fetch(context.Background(), site, srv.URL+"/p?"+q.Encode())
		if err != nil {
			t.Errorf("%d %q: Fetch() error = %v", tt.status, tt.contentType, err)
			continue
		}
		if r.StatusCode != tt.status || r.Outcome != tt.want {
			t.Errorf("%d %q: got %d %s, want %s", tt.status, tt.contentType, r.StatusCode, r.Outcome, tt.want)
		}
		if tt.want != OK && r.Reason == "" {
			t.Errorf("%d %q: Reason is empty", tt.status, tt.contentType)
		}
	}
}

func TestFetchKeepsBodyOfPermanentResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("<p>not found</p>"))
	}))
	defer srv.Close()

	r, err := newFetcher(t, Options{}).Fetch(context.Background(), localSite(t, srv.URL), srv.URL+"/missing/")
	if err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}
	if r.Outcome != Permanent || string(r.Body) != "<p>not found</p>" {
		t.Errorf("Result = %s %q, want permanent with body (stored as a raw fetch, D-23)", r.Outcome, r.Body)
	}
}

func TestFetchRetryAfter(t *testing.T) {
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	tests := map[string]time.Duration{
		"":                              0,
		"120":                           120 * time.Second,
		" 5 ":                           5 * time.Second,
		"0":                             0,
		"-3":                            0,
		"1.5":                           0,
		"soon":                          0,
		"Thu, 26 Nov 2026 12:01:30 GMT": 90 * time.Second,
		"Thu, 26 Nov 2026 11:00:00 GMT": 0, // in the past

		// Long delays are kept exactly, never shortened or dropped (D-39).
		"21601":                         6*time.Hour + time.Second,
		"25200":                         7 * time.Hour,
		"86401":                         24*time.Hour + time.Second,
		"604800":                        7 * 24 * time.Hour,
		"999999999":                     999999999 * time.Second,
		"Thu, 26 Nov 2026 19:00:00 GMT": 7 * time.Hour,
		"Fri, 27 Nov 2026 12:00:01 GMT": 24*time.Hour + time.Second,
		"Sat, 26 Dec 2026 12:00:00 GMT": 30 * 24 * time.Hour,
		// Too large for a time.Duration: as long as possible, never shorter.
		"9223372037":                    maxDuration,
		"99999999999999999999":          maxDuration,
		"Fri, 01 Jan 9999 00:00:00 GMT": maxDuration,
	}
	for v, want := range tests {
		if got := parseRetryAfter(v, now); got != want {
			t.Errorf("parseRetryAfter(%q) = %v, want %v", v, got, want)
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	r, err := newFetcher(t, Options{}).Fetch(context.Background(), localSite(t, srv.URL), srv.URL+"/")
	if err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}
	if r.Outcome != Retryable || r.RetryAfter != 30*time.Second {
		t.Errorf("429 result = %s, RetryAfter %v; want retryable, 30s", r.Outcome, r.RetryAfter)
	}
}

func TestFetchKeepsRetryAfterLongerThanSixHours(t *testing.T) {
	headers := map[string]string{
		"/numeric": "25200",                                                     // 7 hours
		"/date":    time.Now().UTC().Add(8 * time.Hour).Format(http.TimeFormat), // about 8 hours
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", headers[r.URL.Path])
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	f := newFetcher(t, Options{})
	site := localSite(t, srv.URL)

	r, err := f.Fetch(context.Background(), site, srv.URL+"/numeric")
	if err != nil || r.Outcome != Retryable || r.RetryAfter != 7*time.Hour {
		t.Errorf("numeric 7h: outcome %v, RetryAfter %v, err %v; want retryable, exactly 7h", r.Outcome, r.RetryAfter, err)
	}
	r, err = f.Fetch(context.Background(), site, srv.URL+"/date")
	if err != nil || r.Outcome != Retryable || r.RetryAfter < 8*time.Hour-5*time.Second || r.RetryAfter > 8*time.Hour {
		t.Errorf("HTTP date +8h: outcome %v, RetryAfter %v, err %v; want retryable, about 8h", r.Outcome, r.RetryAfter, err)
	}
}

func TestFetchTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	start := time.Now()
	_, err := newFetcher(t, Options{Timeout: 200 * time.Millisecond}).Fetch(context.Background(), localSite(t, srv.URL), srv.URL+"/slow")
	wantFetchError(t, err, KindTimeout, true)
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("Fetch took %v, want about the 200ms timeout", elapsed)
	}
}

func TestFetchTimeoutCoversSlowBody(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<p>start"))
		w.(http.Flusher).Flush()
		select { // never finish the body
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	_, err := newFetcher(t, Options{Timeout: 200 * time.Millisecond}).Fetch(context.Background(), localSite(t, srv.URL), srv.URL+"/drip")
	wantFetchError(t, err, KindTimeout, true)
}

func TestFetchCallerCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	_, err := newFetcher(t, Options{}).Fetch(ctx, localSite(t, srv.URL), srv.URL+"/")
	wantFetchError(t, err, KindCancelled, true)
}

func TestFetchSizeLimit(t *testing.T) {
	big := strings.Repeat("x", 2048)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/streamed" {
			// No Content-Length: the limit must stop the read itself.
			w.(http.Flusher).Flush()
		}
		_, _ = w.Write([]byte(big))
	}))
	defer srv.Close()
	f := newFetcher(t, Options{MaxBytes: 1024})
	site := localSite(t, srv.URL)

	for _, path := range []string{"/declared", "/streamed"} {
		_, err := f.Fetch(context.Background(), site, srv.URL+path)
		wantFetchError(t, err, KindTooLarge, false)
		if !errors.Is(err, ErrTooLarge) {
			t.Errorf("%s: error = %v, want ErrTooLarge", path, err)
		}
	}

	exact := newFetcher(t, Options{MaxBytes: int64(len(big))})
	if r, err := exact.Fetch(context.Background(), site, srv.URL+"/streamed"); err != nil || len(r.Body) != len(big) {
		t.Errorf("body of exactly MaxBytes: err = %v", err)
	}
}

func TestFetchSizeLimitAppliesAfterDecompression(t *testing.T) {
	var compressed bytes.Buffer
	zw := gzip.NewWriter(&compressed)
	_, _ = zw.Write(bytes.Repeat([]byte("a"), 64<<10)) // 64 KiB, compresses to well under 1 KiB
	_ = zw.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			t.Errorf("Accept-Encoding = %q, want gzip", r.Header.Get("Accept-Encoding"))
		}
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(compressed.Bytes())
	}))
	defer srv.Close()
	site := localSite(t, srv.URL)

	r, err := newFetcher(t, Options{MaxBytes: 1 << 20}).Fetch(context.Background(), site, srv.URL+"/")
	if err != nil || len(r.Body) != 64<<10 {
		t.Fatalf("gzip page: err = %v, body %d bytes; want decompressed 64 KiB", err, len(r.Body))
	}
	if int64(compressed.Len()) >= 32<<10 {
		t.Fatalf("test setup: compressed size %d is not small", compressed.Len())
	}
	_, err = newFetcher(t, Options{MaxBytes: 32 << 10}).Fetch(context.Background(), site, srv.URL+"/")
	wantFetchError(t, err, KindTooLarge, false)
}

func TestFetchFollowsSameSiteRedirect(t *testing.T) {
	var uas []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uas = append(uas, r.UserAgent())
		if r.URL.Path == "/9" {
			http.Redirect(w, r, "/9/", http.StatusMovedPermanently)
			return
		}
		htmlHandler(page)(w, r)
	}))
	defer srv.Close()

	r, err := newFetcher(t, Options{}).Fetch(context.Background(), localSite(t, srv.URL), srv.URL+"/9")
	if err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}
	if r.RequestedURL != srv.URL+"/9" || r.FinalURL != srv.URL+"/9/" || r.Outcome != OK {
		t.Errorf("Requested/Final/Outcome = %q/%q/%s", r.RequestedURL, r.FinalURL, r.Outcome)
	}
	if len(uas) != 2 || uas[0] != testUA || uas[1] != testUA {
		t.Errorf("User-Agents = %q, want ours on both requests", uas)
	}
}

func TestFetchRefusesCrossSiteRedirect(t *testing.T) {
	var otherHits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherHits.Add(1)
		htmlHandler(page)(w, r)
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/9/", http.StatusFound)
	}))
	defer srv.Close()

	_, err := newFetcher(t, Options{}).Fetch(context.Background(), localSite(t, srv.URL), srv.URL+"/9/")
	wantFetchError(t, err, KindRefused, false)
	if !errors.Is(err, ErrRedirectNotAllowed) {
		t.Errorf("error = %v, want ErrRedirectNotAllowed", err)
	}
	if n := otherHits.Load(); n != 0 {
		t.Errorf("other site received %d requests, want 0", n)
	}
}

func TestFetchRefusesHTTPSDowngrade(t *testing.T) {
	// The TLS server redirects to plain HTTP on the same host and port.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://"+r.Host+"/9/", http.StatusFound)
	}))
	defer srv.Close()

	f := newFetcher(t, Options{})
	f.transport = srv.Client().Transport // trust the test certificate
	_, err := f.Fetch(context.Background(), localSite(t, srv.URL), srv.URL+"/9/")
	wantFetchError(t, err, KindRefused, false)
	if !errors.Is(err, ErrRedirectNotAllowed) {
		t.Errorf("error = %v, want ErrRedirectNotAllowed", err)
	}
}

func TestFetchRedirectLimit(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		http.Redirect(w, r, "/hop/"+strconv.Itoa(int(n)), http.StatusFound)
	}))
	defer srv.Close()

	_, err := newFetcher(t, Options{MaxRedirects: 3}).Fetch(context.Background(), localSite(t, srv.URL), srv.URL+"/")
	wantFetchError(t, err, KindRefused, false)
	if !errors.Is(err, ErrTooManyRedirects) {
		t.Errorf("error = %v, want ErrTooManyRedirects", err)
	}
	if n := hits.Load(); n != 4 { // the first request plus 3 redirects
		t.Errorf("server received %d requests, want 4", n)
	}
}

func TestFetchUntrustedCertificate(t *testing.T) {
	srv := httptest.NewTLSServer(htmlHandler(page))
	defer srv.Close()

	// The default transport does not trust the test certificate.
	_, err := newFetcher(t, Options{}).Fetch(context.Background(), localSite(t, srv.URL), srv.URL+"/")
	wantFetchError(t, err, KindTLS, false)
}

func TestFetchConnectionRefused(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := "http://" + ln.Addr().String()
	_ = ln.Close() // nothing listens on this port any more

	_, err = newFetcher(t, Options{}).Fetch(context.Background(), localSite(t, addr), addr+"/")
	wantFetchError(t, err, KindNetwork, true)
}

// TestContactRequiredForRealSites: without CRAWLER_CONTACT the fetcher
// contacts only local sites; any other site, robots.txt included, is refused
// before a request is sent (D-33, D-50).
func TestContactRequiredForRealSites(t *testing.T) {
	var hits atomic.Int32
	var gotUA atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		gotUA.Store(r.UserAgent())
		htmlHandler(page)(w, r)
	}))
	defer srv.Close()
	remote := localSite(t, srv.URL) // not marked Local: treated as a real site
	noContact, err := New(Options{Timeout: 5 * time.Second, MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}

	_, err = noContact.Fetch(context.Background(), remote, srv.URL+"/9/")
	wantFetchError(t, err, KindRefused, false)
	if !errors.Is(err, sites.ErrContactRequired) {
		t.Errorf("page: err = %v, want ErrContactRequired", err)
	}
	if _, err := noContact.FetchRobots(context.Background(), remote); !errors.Is(err, sites.ErrContactRequired) {
		t.Errorf("robots.txt: err = %v, want ErrContactRequired", err)
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("%d requests reached the server without a contact", n)
	}

	local := remote
	local.Local = true
	if _, err := noContact.Fetch(context.Background(), local, srv.URL+"/9/"); err != nil {
		t.Errorf("local site without a contact: %v", err)
	}
	if ua := gotUA.Load(); ua != UserAgent("") {
		t.Errorf("local site User-Agent = %v", ua)
	}

	if _, err := newFetcher(t, Options{}).Fetch(context.Background(), remote, srv.URL+"/9/"); err != nil {
		t.Errorf("remote site with a contact: %v", err)
	}
	if ua := gotUA.Load(); ua != testUA {
		t.Errorf("User-Agent = %v, want the contact in it", ua)
	}
}
