package fetch

// Tests of the robots.txt gate and rate-limiter hooks with fakes; the real
// implementations are tested in internal/robots, internal/ratelimit and
// internal/e2e. All servers are local httptest servers.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
)

type fakeGate struct {
	mu      sync.Mutex
	checked []string
	decide  func(url string) error
}

func (g *fakeGate) Allow(_ context.Context, _ sites.Site, url string) error {
	g.mu.Lock()
	g.checked = append(g.checked, url)
	g.mu.Unlock()
	if g.decide == nil {
		return nil
	}
	return g.decide(url)
}

type fakeLimiter struct {
	mu       sync.Mutex
	calls    []string // Wait calls
	claims   []string // Claim calls
	delay    time.Duration
	err      error // returned by Wait
	claimErr error // returned by Claim
}

func (l *fakeLimiter) Wait(_ context.Context, host string, interval time.Duration) error {
	l.mu.Lock()
	l.calls = append(l.calls, fmt.Sprintf("%s every %v", host, interval))
	l.mu.Unlock()
	time.Sleep(l.delay)
	return l.err
}

func (l *fakeLimiter) Claim(_ context.Context, host string, interval time.Duration, _ func(context.Context) error) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.claims = append(l.claims, fmt.Sprintf("%s every %v", host, interval))
	if l.claimErr != nil {
		return 0, l.claimErr
	}
	return int64(len(l.claims)), nil
}

// claimLimiter fails the claims for which fail(n) returns an error; n
// counts claims from 1.
type claimLimiter struct {
	mu     sync.Mutex
	n      int
	claims []string
	fail   func(n int) error
}

func (l *claimLimiter) Wait(context.Context, string, time.Duration) error { return nil }

func (l *claimLimiter) Claim(_ context.Context, host string, _ time.Duration, _ func(context.Context) error) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.n++
	l.claims = append(l.claims, host)
	if err := l.fail(l.n); err != nil {
		return 0, err
	}
	return int64(l.n), nil
}

// A redirect whose send cannot be claimed is not followed: the first
// request is sent, the redirect target is not requested.
func TestUnclaimedRedirectIsNotFollowed(t *testing.T) {
	srv := newCountingServer(t, redirecting)
	limiter := &claimLimiter{fail: func(n int) error {
		if n == 2 {
			return busy{after: 2 * time.Second}
		}
		return nil
	}}
	_, err := newFetcher(t, Options{Limiter: limiter}).Fetch(context.Background(), limitedSite(t, srv.URL), srv.URL+"/9")
	wantFetchError(t, err, KindRateLimited, true)
	if srv.count("/9") != 1 || srv.count("/9/") != 0 {
		t.Errorf("requests: /9 %d, /9/ %d; want the first only", srv.count("/9"), srv.count("/9/"))
	}
}

// robots.txt is not requested without a claimed send time either.
func TestUnclaimedRobotsTxtIsNotSent(t *testing.T) {
	srv := newCountingServer(t, htmlHandler(page))
	limiter := &claimLimiter{fail: func(int) error { return busy{after: time.Second} }}
	_, err := newFetcher(t, Options{Limiter: limiter}).FetchRobots(context.Background(), limitedSite(t, srv.URL))
	wantFetchError(t, err, KindRateLimited, true)
	if srv.count("/robots.txt") != 0 || len(limiter.claims) != 1 {
		t.Errorf("robots.txt requested %d times after %d claims; want 0 after 1", srv.count("/robots.txt"), len(limiter.claims))
	}
}

// A send that cannot be claimed in time (the previous request to the host
// was too recent for too long) is not sent; it is retried after the delay.
func TestUnclaimedSendIsNotSent(t *testing.T) {
	srv := newCountingServer(t, htmlHandler(page))
	limiter := &fakeLimiter{claimErr: busy{after: 3 * time.Second}}
	_, err := newFetcher(t, Options{Limiter: limiter}).Fetch(context.Background(), limitedSite(t, srv.URL), srv.URL+"/9/")
	wantFetchError(t, err, KindRateLimited, true)
	var fe *Error
	if errors.As(err, &fe) && fe.RetryAfter != 3*time.Second {
		t.Errorf("RetryAfter = %v, want 3s", fe.RetryAfter)
	}
	if srv.count("/9/") != 0 {
		t.Error("request sent without a claimed send time")
	}
	if len(limiter.calls) != 1 || len(limiter.claims) != 1 {
		t.Errorf("waits %v, claims %v; want one each", limiter.calls, limiter.claims)
	}
}

type busy struct{ after time.Duration }

func (b busy) Error() string             { return "busy" }
func (b busy) RetryAfter() time.Duration { return b.after }

func limitedSite(t *testing.T, serverURL string) sites.Site {
	s := localSite(t, serverURL)
	s.RateInterval = 250 * time.Millisecond
	return s
}

type countingServer struct {
	*httptest.Server
	hits sync.Map // path -> *atomic.Int32
}

func newCountingServer(t *testing.T, h http.HandlerFunc) *countingServer {
	cs := &countingServer{}
	cs.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := cs.hits.LoadOrStore(r.URL.Path, &atomic.Int32{})
		n.(*atomic.Int32).Add(1)
		h(w, r)
	}))
	t.Cleanup(cs.Close)
	return cs
}

func (cs *countingServer) count(path string) int32 {
	n, ok := cs.hits.Load(path)
	if !ok {
		return 0
	}
	return n.(*atomic.Int32).Load()
}

func redirecting(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/9":
		http.Redirect(w, r, "/9/", http.StatusMovedPermanently)
	case "/old/":
		http.Redirect(w, r, "/private/x/", http.StatusFound)
	default:
		htmlHandler(page)(w, r)
	}
}

func TestGateAndLimiterCoverEveryRedirect(t *testing.T) {
	srv := newCountingServer(t, redirecting)
	gate, lim := &fakeGate{}, &fakeLimiter{}
	site := limitedSite(t, srv.URL)
	r, err := newFetcher(t, Options{Gate: gate, Limiter: lim}).Fetch(context.Background(), site, srv.URL+"/9")
	if err != nil || r.Outcome != OK || r.FinalURL != srv.URL+"/9/" {
		t.Fatalf("Fetch() = %+v, %v", r, err)
	}
	if want := []string{srv.URL + "/9", srv.URL + "/9/"}; fmt.Sprint(gate.checked) != fmt.Sprint(want) {
		t.Errorf("gate checked %v, want %v", gate.checked, want)
	}
	want := site.Host + " every 250ms"
	if len(lim.calls) != 2 || lim.calls[0] != want || lim.calls[1] != want {
		t.Errorf("limiter calls = %v, want 2 x %q", lim.calls, want)
	}
}

func TestDisallowedURLIsNeverRequested(t *testing.T) {
	srv := newCountingServer(t, redirecting)
	gate := &fakeGate{decide: func(u string) error {
		if strings.Contains(u, "/private/") {
			return ErrDisallowed
		}
		return nil
	}}
	f := newFetcher(t, Options{Gate: gate, Limiter: &fakeLimiter{}})
	site := limitedSite(t, srv.URL)

	_, err := f.Fetch(context.Background(), site, srv.URL+"/private/a/")
	wantFetchError(t, err, KindDisallowed, false)
	if !errors.Is(err, ErrDisallowed) {
		t.Errorf("error = %v, want ErrDisallowed", err)
	}
	// A redirect into a disallowed path stops before the target.
	_, err = f.Fetch(context.Background(), site, srv.URL+"/old/")
	wantFetchError(t, err, KindDisallowed, false)
	if srv.count("/private/a/") != 0 || srv.count("/private/x/") != 0 || srv.count("/old/") != 1 {
		t.Errorf("hits: /private/a/ %d, /private/x/ %d, /old/ %d; want 0, 0, 1",
			srv.count("/private/a/"), srv.count("/private/x/"), srv.count("/old/"))
	}
}

func TestUnavailableRobotsAndBusyLimiterAreRetried(t *testing.T) {
	srv := newCountingServer(t, htmlHandler(page))
	site := limitedSite(t, srv.URL)
	tests := map[string]struct {
		opts       Options
		kind       Kind
		retryAfter time.Duration
	}{
		"robots.txt unavailable": {Options{Gate: &fakeGate{decide: func(string) error {
			return &UnavailableError{Err: errors.New("HTTP 503"), After: 90 * time.Second}
		}}, Limiter: &fakeLimiter{}}, KindUnavailable, 90 * time.Second},
		"gate cannot decide (e.g. Redis down)": {Options{Gate: &fakeGate{decide: func(string) error {
			return errors.New("redis: connection refused")
		}}, Limiter: &fakeLimiter{}}, KindPolicy, 0},
		"limiter busy":  {Options{Limiter: &fakeLimiter{err: busy{after: 50 * time.Second}}}, KindRateLimited, 50 * time.Second},
		"limiter fails": {Options{Limiter: &fakeLimiter{err: errors.New("redis: timeout")}}, KindPolicy, 0},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := newFetcher(t, tt.opts).Fetch(context.Background(), site, srv.URL+"/9/")
			wantFetchError(t, err, tt.kind, true)
			var fe *Error
			errors.As(err, &fe)
			if fe.RetryAfter != tt.retryAfter {
				t.Errorf("RetryAfter = %v, want %v", fe.RetryAfter, tt.retryAfter)
			}
		})
	}
	if n := srv.count("/9/"); n != 0 {
		t.Errorf("server received %d requests, want 0", n)
	}
}

func TestBusyLimiterOnARedirect(t *testing.T) {
	srv := newCountingServer(t, redirecting)
	calls := 0
	lim := &fakeLimiter{}
	limiter := limiterFunc(func(ctx context.Context, host string, d time.Duration) error {
		calls++
		if calls > 1 {
			return busy{after: 3 * time.Second}
		}
		return lim.Wait(ctx, host, d)
	})
	_, err := newFetcher(t, Options{Limiter: limiter}).Fetch(context.Background(), limitedSite(t, srv.URL), srv.URL+"/9")
	wantFetchError(t, err, KindRateLimited, true)
	if srv.count("/9/") != 0 {
		t.Error("redirect target requested without a slot")
	}
}

type limiterFunc func(ctx context.Context, host string, d time.Duration) error

func (f limiterFunc) Wait(ctx context.Context, host string, d time.Duration) error {
	return f(ctx, host, d)
}

func (limiterFunc) Claim(context.Context, string, time.Duration, func(context.Context) error) (int64, error) {
	return 1, nil
}

func TestSiteWithoutRateIsRefusedWhenLimiting(t *testing.T) {
	srv := newCountingServer(t, htmlHandler(page))
	_, err := newFetcher(t, Options{Limiter: &fakeLimiter{}}).Fetch(context.Background(), localSite(t, srv.URL), srv.URL+"/")
	wantFetchError(t, err, KindRefused, false)
	if srv.count("/") != 0 {
		t.Error("request sent to a site without a rate limit")
	}
}

func TestWaitingForASlotIsNotPartOfTheFetchTimeout(t *testing.T) {
	srv := newCountingServer(t, htmlHandler(page))
	f := newFetcher(t, Options{Timeout: 200 * time.Millisecond, Limiter: &fakeLimiter{delay: 400 * time.Millisecond}})
	if _, err := f.Fetch(context.Background(), limitedSite(t, srv.URL), srv.URL+"/"); err != nil {
		t.Errorf("Fetch() after waiting 400ms for a slot with a 200ms timeout = %v", err)
	}
}

func TestFetchRobots(t *testing.T) {
	big := strings.Repeat("# filler\n", MaxRobotsBytes/9+100)
	var gotAccept string
	srv := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotAccept = r.Header.Get("Accept")
		switch r.Header.Get("X-Case") {
		case "busy":
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusServiceUnavailable)
		case "missing":
			http.NotFound(w, r)
		case "big":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(big))
		default:
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nDisallow: /private/\n"))
		}
	})
	gate := &fakeGate{decide: func(string) error { return ErrDisallowed }} // must not be consulted
	lim := &fakeLimiter{}
	site := limitedSite(t, srv.URL)

	tr := &headerTransport{base: http.DefaultTransport}
	f := newFetcher(t, Options{Gate: gate, Limiter: lim})
	f.transport = tr

	for c, check := range map[string]func(*RobotsResult){
		"ok": func(r *RobotsResult) {
			if r.StatusCode != 200 || string(r.Body) != "User-agent: *\nDisallow: /private/\n" || r.URL != srv.URL+"/robots.txt" {
				t.Errorf("ok: %+v", r)
			}
		},
		"missing": func(r *RobotsResult) {
			if r.StatusCode != 404 {
				t.Errorf("missing: status %d", r.StatusCode)
			}
		},
		"busy": func(r *RobotsResult) {
			if r.StatusCode != 503 || r.RetryAfter != 120*time.Second {
				t.Errorf("busy: status %d, RetryAfter %v", r.StatusCode, r.RetryAfter)
			}
		},
		"big": func(r *RobotsResult) {
			if len(r.Body) != MaxRobotsBytes {
				t.Errorf("big: read %d bytes, want the first %d", len(r.Body), MaxRobotsBytes)
			}
		},
	} {
		tr.value = c
		r, err := f.FetchRobots(context.Background(), site)
		if err != nil {
			t.Fatalf("%s: FetchRobots() = %v", c, err)
		}
		check(r)
	}
	if len(gate.checked) != 0 {
		t.Errorf("robots.txt was gated: %v", gate.checked)
	}
	if len(lim.calls) != 4 {
		t.Errorf("limiter calls = %d, want one per robots.txt request", len(lim.calls))
	}
	if !strings.HasPrefix(gotAccept, "text/plain") {
		t.Errorf("Accept = %q", gotAccept)
	}
}

func TestFetchRobotsRedirects(t *testing.T) {
	other := newCountingServer(t, htmlHandler("User-agent: *\nDisallow: /\n"))
	srv := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			http.Redirect(w, r, "/robots-real.txt", http.StatusMovedPermanently)
		case "/robots-real.txt":
			_, _ = w.Write([]byte("User-agent: *\nAllow: /\n"))
		}
	})
	lim := &fakeLimiter{}
	r, err := newFetcher(t, Options{Limiter: lim}).FetchRobots(context.Background(), limitedSite(t, srv.URL))
	if err != nil || r.StatusCode != 200 || !strings.Contains(string(r.Body), "Allow: /") {
		t.Fatalf("same-site redirect: %+v, %v", r, err)
	}
	if len(lim.calls) != 2 {
		t.Errorf("limiter calls = %d, want 2 (request and redirect)", len(lim.calls))
	}

	away := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/robots.txt", http.StatusFound)
	})
	_, err = newFetcher(t, Options{}).FetchRobots(context.Background(), localSite(t, away.URL))
	wantFetchError(t, err, KindRefused, false)
	if other.count("/robots.txt") != 0 {
		t.Error("cross-site robots.txt redirect was followed")
	}
}

func TestFetchRobotsRespectsTheLiveFetchGate(t *testing.T) {
	srv := newCountingServer(t, htmlHandler(""))
	site := localSite(t, srv.URL)
	site.FetchEnabled = false
	_, err := newFetcher(t, Options{}).FetchRobots(context.Background(), site)
	wantFetchError(t, err, KindRefused, false)
	if srv.count("/robots.txt") != 0 {
		t.Error("robots.txt fetched from a disabled site")
	}
}

// headerTransport adds X-Case to requests so one test server can play several roles.
type headerTransport struct {
	base  http.RoundTripper
	value string
}

func (h *headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("X-Case", h.value)
	return h.base.RoundTrip(r)
}
