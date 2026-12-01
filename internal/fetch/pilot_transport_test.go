package fetch

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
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

	tr := f.pilotTransport
	if tr.TLSClientConfig == nil || tr.TLSClientConfig.ClientSessionCache == nil {
		t.Error("pilot transport: no TLS session cache (D-82)")
	}
	if !tr.DisableKeepAlives || tr.ForceAttemptHTTP2 || tr.TLSNextProto == nil || len(tr.TLSNextProto) != 0 {
		t.Errorf("pilot transport: keep-alives disabled %v, HTTP/2 forced %v, TLSNextProto %v; want true, false, empty non-nil",
			tr.DisableKeepAlives, tr.ForceAttemptHTTP2, tr.TLSNextProto)
	}
	if f.transportFor(localSite(t, srv.URL)) != f.transport {
		t.Error("a normal site does not use the shared transport")
	}
}

// tlsServer is a local HTTPS server that records, per request, whether its
// connection resumed a TLS session, and counts accepted connections.
// Accept waits delay before handing a connection to TLS, so the client's
// handshake takes at least that long.
type tlsServer struct {
	*httptest.Server
	delay    time.Duration
	mu       sync.Mutex
	hits     map[string]int
	resumed  []bool
	accepted int
}

type delayListener struct {
	net.Listener
	s *tlsServer
}

func (l delayListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.s.mu.Lock()
		l.s.accepted++
		l.s.mu.Unlock()
		time.Sleep(l.s.delay)
	}
	return c, err
}

func newTLSServer(t *testing.T, delay time.Duration) *tlsServer {
	t.Helper()
	s := &tlsServer{delay: delay, hits: map[string]int{}}
	s.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.hits[r.URL.Path]++
		s.resumed = append(s.resumed, r.TLS.DidResume)
		s.mu.Unlock()
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body>ok</body></html>"))
	}))
	s.Listener = delayListener{Listener: s.Listener, s: s}
	s.StartTLS()
	t.Cleanup(s.Close)
	return s
}

// trust makes a transport accept the test server's certificate.
func trust(t *testing.T, rt http.RoundTripper, s *tlsServer) {
	t.Helper()
	tr, ok := rt.(*http.Transport)
	if !ok {
		t.Fatalf("transport %T", rt)
	}
	pool := x509.NewCertPool()
	pool.AddCert(s.Certificate())
	tr.TLSClientConfig.RootCAs = pool
}

func pilotSite(t *testing.T, serverURL string, handshake time.Duration) sites.Site {
	t.Helper()
	s := localSite(t, serverURL)
	s.PilotOnly, s.RateInterval, s.TLSHandshakeTimeout = true, time.Millisecond, handshake
	return s
}

// TestPilotTLSSessionsResume (D-82): pilot connections stay fresh (one per
// request, each request received once, one budget claim each), but every
// connection after the first resumes the TLS session.
func TestPilotTLSSessionsResume(t *testing.T) {
	srv := newTLSServer(t, 0)
	limiter := &pilotLimiter{}
	f := newFetcher(t, Options{Limiter: limiter})
	site := pilotSite(t, srv.URL, 0)
	trust(t, f.transportFor(site), srv)
	for _, p := range []string{"/1/", "/2/", "/3/"} {
		if _, err := f.Fetch(context.Background(), site, srv.URL+p); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.hits["/1/"] != 1 || srv.hits["/2/"] != 1 || srv.hits["/3/"] != 1 || srv.accepted != 3 {
		t.Errorf("server saw %v on %d connections, want each path once on 3 connections", srv.hits, srv.accepted)
	}
	if want := []bool{false, true, true}; !slices.Equal(srv.resumed, want) {
		t.Errorf("resumed = %v, want %v", srv.resumed, want)
	}
	if len(limiter.claims) != 3 {
		t.Errorf("claims = %v, want 3", limiter.claims)
	}
}

// TestSiteTLSHandshakeTimeout (D-82): a site's own handshake timeout
// governs its connections. A handshake slower than it fails as a timeout
// after one connection and one claim, with no request and no retry; a
// longer timeout lets the same slow server answer once.
func TestSiteTLSHandshakeTimeout(t *testing.T) {
	srv := newTLSServer(t, 300*time.Millisecond)

	limiter := &pilotLimiter{}
	f := newFetcher(t, Options{Limiter: limiter})
	short := pilotSite(t, srv.URL, 100*time.Millisecond)
	trust(t, f.transportFor(short), srv)
	_, err := f.Fetch(context.Background(), short, srv.URL+"/1/")
	var fe *Error
	if !errors.As(err, &fe) || fe.Kind != KindTimeout {
		t.Fatalf("short handshake timeout: err = %v, want a %s error", err, KindTimeout)
	}
	time.Sleep(400 * time.Millisecond) // let the server finish with the abandoned connection
	srv.mu.Lock()
	if srv.accepted != 1 || len(srv.hits) != 0 || len(limiter.claims) != 1 {
		t.Errorf("short: %d connection(s), hits %v, %d claim(s); want 1, none, 1", srv.accepted, srv.hits, len(limiter.claims))
	}
	srv.mu.Unlock()

	long := pilotSite(t, srv.URL, 3*time.Second)
	trust(t, f.transportFor(long), srv)
	if _, err := f.Fetch(context.Background(), long, srv.URL+"/2/"); err != nil {
		t.Fatalf("long handshake timeout: %v", err)
	}
	srv.mu.Lock()
	if srv.accepted != 2 || srv.hits["/2/"] != 1 || len(limiter.claims) != 2 {
		t.Errorf("long: %d connection(s), hits %v, %d claim(s); want 2, /2/ once, 2", srv.accepted, srv.hits, len(limiter.claims))
	}
	srv.mu.Unlock()

	// The site's transport is the pilot transport with only the timeout
	// changed, kept for later requests, sharing the TLS sessions.
	tr := f.transportFor(long).(*http.Transport)
	if tr != f.transportFor(long) || tr == f.pilotTransport || tr.TLSHandshakeTimeout != 3*time.Second ||
		!tr.DisableKeepAlives || tr.ForceAttemptHTTP2 || len(tr.TLSNextProto) != 0 || tr.TLSNextProto == nil ||
		tr.TLSClientConfig.ClientSessionCache != f.tlsSessions {
		t.Errorf("site transport: %+v", tr)
	}
	// The whole fetch's bound grows by the extra handshake time only.
	if got := f.fetchTimeout(pilotSite(t, srv.URL, 30*time.Second)); got != f.timeout+20*time.Second {
		t.Errorf("fetch timeout with a 30 s handshake = %v, want %v", got, f.timeout+20*time.Second)
	}
	if got := f.fetchTimeout(localSite(t, srv.URL)); got != f.timeout {
		t.Errorf("default fetch timeout = %v, want %v", got, f.timeout)
	}
	// A normal site with its own handshake timeout gets a copy of the shared transport.
	normal := localSite(t, srv.URL)
	normal.TLSHandshakeTimeout = 3 * time.Second
	if nt := f.transportFor(normal).(*http.Transport); nt.DisableKeepAlives || nt.TLSHandshakeTimeout != 3*time.Second {
		t.Errorf("normal site transport: keep-alives disabled %v, handshake %v", nt.DisableKeepAlives, nt.TLSHandshakeTimeout)
	}
}
