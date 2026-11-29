//go:build integration

package e2e

// Regression tests for the PR #19 review: the site-wide stop must stay fail
// closed while a request waits for its send time, and throttling must be
// judged in the order requests are actually released. They use the real
// Redis limiter, site-wide stop and PostgreSQL store with local servers.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ratelimit"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sitestop"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

// orderServer answers each path with a fixed status after an optional
// delay, and counts requests per path.
type orderServer struct {
	*httptest.Server
	mu     sync.Mutex
	hits   map[string]int
	status map[string]int
	delay  map[string]time.Duration
}

func newOrderServer(t *testing.T) *orderServer {
	t.Helper()
	s := &orderServer{hits: map[string]int{}, status: map[string]int{}, delay: map[string]time.Duration{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.hits[r.URL.Path]++
		status, delay := s.status[r.URL.Path], s.delay[r.URL.Path]
		s.mu.Unlock()
		time.Sleep(delay)
		if status == 0 {
			status = http.StatusOK
		}
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(status)
		_, _ = w.Write([]byte("<html><body><p>page</p></body></html>"))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *orderServer) count(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits[path]
}

func orderSite(t *testing.T, serverURL string, rate time.Duration) sites.Site {
	t.Helper()
	u, err := url.Parse(serverURL)
	if err != nil {
		t.Fatal(err)
	}
	return sites.Site{Name: "order-" + u.Port(), Scheme: u.Scheme, Host: u.Host, Method: sites.FetchHTTP,
		FetchEnabled: true, RateInterval: rate,
		Extract: func(string, []byte) (document.Document, error) { return document.Document{}, nil }}
}

// pausingStopper pauses once, right after a stop check (a worker
// descheduled between its check and its release).
type pausingStopper struct {
	fetch.Stopper
	pauseNext atomic.Int64 // nanoseconds to pause after the next Authorize, then 0
}

func (s *pausingStopper) Authorize(ctx context.Context, site sites.Site) error {
	err := s.Stopper.Authorize(ctx, site)
	if d := time.Duration(s.pauseNext.Swap(0)); d > 0 {
		time.Sleep(d)
	}
	return err
}

func orderFetcher(t *testing.T, p *pipeline, stopper fetch.Stopper) *fetch.Fetcher {
	t.Helper()
	f, err := fetch.New(fetch.Options{Timeout: 5 * time.Second, MaxBytes: 1 << 20, Contact: "e2e@example.org",
		Limiter: ratelimit.New(p.rdb, 10*time.Second), Stopper: stopper})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// TestStopDuringTheSendTimeWaitSendsNothing (review issue 1): a request
// passes the stop check, then waits for its send time because another
// worker has just sent to the host. The site is stopped during that wait.
// The request must not be sent.
func TestStopDuringTheSendTimeWaitSendsNothing(t *testing.T) {
	p := newPipeline(t, options{})
	srv := newOrderServer(t)
	const interval = 800 * time.Millisecond
	site := orderSite(t, srv.URL, interval)
	f := orderFetcher(t, p, sitestop.New(p.store, p.rdb, testLogger()))

	// Another worker: a request just sent to the host.
	if _, err := f.Fetch(bgctx, site, srv.URL+"/first"); err != nil {
		t.Fatal(err)
	}
	// This request's slot is free only after the interval, so make the slot
	// free now and let only the send-time claim make it wait.
	if err := p.rdb.Del(bgctx, "bgw:rate:"+site.Host).Err(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := f.Fetch(bgctx, site, srv.URL+"/second")
		done <- err
	}()
	time.Sleep(interval / 4) // the request is waiting for its send time
	if _, _, err := p.store.StopSite(bgctx, store.SiteStop{Site: site.Name, Kind: store.StopManual,
		Reason: "stopped by hand during the wait"}); err != nil {
		t.Fatal(err)
	}
	err := <-done
	if !errors.Is(err, fetch.ErrSiteStopped) {
		t.Errorf("fetch = %v, want the site stop", err)
	}
	if n := srv.count("/second"); n != 0 {
		t.Errorf("request sent %d time(s) after the site was stopped", n)
	}
}

// releaseOutOfOrder runs X, then A and B, where A is authorized first but
// paused before its release, so B is released (sent) before A. It returns
// whether the site was stopped.
func releaseOutOfOrder(t *testing.T, statusX, statusA, statusB int, delayB time.Duration) bool {
	t.Helper()
	p := newPipeline(t, options{})
	srv := newOrderServer(t)
	srv.status["/x"], srv.status["/a"], srv.status["/b"] = statusX, statusA, statusB
	srv.delay["/b"] = delayB
	site := orderSite(t, srv.URL, 10*time.Millisecond)
	stops := sitestop.New(p.store, p.rdb, testLogger())
	ps := &pausingStopper{Stopper: stops}
	f := orderFetcher(t, p, ps)

	if _, err := f.Fetch(bgctx, site, srv.URL+"/x"); err != nil && !errors.Is(err, fetch.ErrSiteStopped) {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	ps.pauseNext.Store(int64(300 * time.Millisecond)) // A pauses after its stop check
	wg.Go(func() { _, _ = f.Fetch(bgctx, site, srv.URL+"/a") })
	time.Sleep(50 * time.Millisecond)
	wg.Go(func() { _, _ = f.Fetch(bgctx, site, srv.URL+"/b") }) // B is released first
	wg.Wait()
	if srv.count("/a") != 1 || srv.count("/b") != 1 {
		t.Fatalf("requests: a %d, b %d; want one each", srv.count("/a"), srv.count("/b"))
	}
	_, stopped, err := p.store.ActiveSiteStop(bgctx, site.Name)
	if err != nil {
		t.Fatal(err)
	}
	return stopped
}

// TestThrottlingIsJudgedInReleaseOrder (review issue 2): requests are
// released in the order X, B, A, although A was authorized before B.
//
// Missed stop: X and B are throttled (503), A succeeds quickly while B's
// response is slow. In release order X and B are consecutive throttling
// responses, so the site must stop.
//
// False stop: X and A are throttled, B succeeds. In release order a
// success (B) lies between them, so the site must not stop.
func TestThrottlingIsJudgedInReleaseOrder(t *testing.T) {
	for _, c := range []struct {
		name                      string
		statusX, statusA, statusB int
		delayB                    time.Duration
		wantStop                  bool
	}{
		{"missed stop", 503, 200, 503, 400 * time.Millisecond, true},
		{"false stop", 503, 503, 200, 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := releaseOutOfOrder(t, c.statusX, c.statusA, c.statusB, c.delayB); got != c.wantStop {
				t.Errorf("site stopped = %v, want %v (requests released X, B, A)", got, c.wantStop)
			}
		})
	}
}
