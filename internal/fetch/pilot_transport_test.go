package fetch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// pilotLimiter releases every pilot request and counts them.
type pilotLimiter struct {
	mu     sync.Mutex
	claims []string
}

func (*pilotLimiter) Wait(context.Context, string, time.Duration) error { return nil }

func (l *pilotLimiter) Claim(context.Context, string, time.Duration, func(context.Context) error) (int64, error) {
	panic("a pilot-only site must not use Claim")
}

func (l *pilotLimiter) ClaimPilot(_ context.Context, _ string, _ time.Duration, url string, _ func(context.Context) error) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.claims = append(l.claims, url)
	return int64(len(l.claims)), nil
}

// reuseKillingServer closes the connection without answering the first
// time /2/ arrives on a connection that already served a request: the case
// in which Go's transport silently retries an idempotent request.
type reuseKillingServer struct {
	*httptest.Server
	mu    sync.Mutex
	seen  map[string]bool // remote addresses (connections) that served a request
	hits  map[string]int  // requests received per path, killed ones included
	conns map[string]bool
}

func newReuseKillingServer(t *testing.T) *reuseKillingServer {
	t.Helper()
	s := &reuseKillingServer{seen: map[string]bool{}, hits: map[string]int{}, conns: map[string]bool{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.hits[r.URL.Path]++
		reused := s.seen[r.RemoteAddr]
		s.seen[r.RemoteAddr] = true
		s.conns[r.RemoteAddr] = true
		kill := r.URL.Path == "/2/" && reused && s.hits["/2/"] == 1
		s.mu.Unlock()
		if kill {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body>ok</body></html>"))
	}))
	t.Cleanup(s.Close)
	return s
}

// TestPilotTransportNeverRetriesImplicitly (D-77): for a normal site Go's
// transport re-sends a GET by itself when a reused connection is closed;
// for a pilot-only site every request uses a fresh connection, so the
// server receives each released request exactly once.
func TestPilotTransportNeverRetriesImplicitly(t *testing.T) {
	// Normal site: the implicit retry exists (behavior unchanged).
	normal := newReuseKillingServer(t)
	f := newFetcher(t, Options{})
	site := localSite(t, normal.URL)
	for _, p := range []string{"/1/", "/2/"} {
		if _, err := f.Fetch(context.Background(), site, normal.URL+p); err != nil {
			t.Fatalf("normal site %s: %v", p, err)
		}
	}
	normal.mu.Lock()
	retried := normal.hits["/2/"]
	normal.mu.Unlock()
	if retried != 2 {
		t.Fatalf("normal site: /2/ received %d times; the test expects Go's implicit retry on a reused connection", retried)
	}

	// Pilot-only site: no connection reuse, no implicit retry.
	srv := newReuseKillingServer(t)
	limiter := &pilotLimiter{}
	f = newFetcher(t, Options{Limiter: limiter})
	pilot := localSite(t, srv.URL)
	pilot.PilotOnly, pilot.RateInterval = true, time.Millisecond
	for _, p := range []string{"/1/", "/2/", "/3/"} {
		if _, err := f.Fetch(context.Background(), pilot, srv.URL+p); err != nil {
			t.Fatalf("pilot site %s: %v", p, err)
		}
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.hits["/1/"] != 1 || srv.hits["/2/"] != 1 || srv.hits["/3/"] != 1 {
		t.Errorf("pilot site requests = %v, want each path exactly once", srv.hits)
	}
	if len(srv.conns) != 3 {
		t.Errorf("pilot site used %d connections for 3 requests, want 3 (no reuse)", len(srv.conns))
	}
	if len(limiter.claims) != 3 {
		t.Errorf("pilot claims = %v, want 3", limiter.claims)
	}

	tr := newPilotTransport()
	if !tr.DisableKeepAlives || tr.ForceAttemptHTTP2 || tr.TLSNextProto == nil || len(tr.TLSNextProto) != 0 {
		t.Errorf("pilot transport: keep-alives disabled %v, HTTP/2 forced %v, TLSNextProto %v; want true, false, empty non-nil",
			tr.DisableKeepAlives, tr.ForceAttemptHTTP2, tr.TLSNextProto)
	}
	if f.transportFor(localSite(t, srv.URL)) != f.transport {
		t.Error("a normal site does not use the shared transport")
	}
}
