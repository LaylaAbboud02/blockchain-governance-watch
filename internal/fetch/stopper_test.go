package fetch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
)

// fakeStopper records the order of authorizations and observed responses.
// authorize and observe, if set, decide the outcome of each call.
type fakeStopper struct {
	mu        sync.Mutex
	events    *[]string // shared with a recording limiter, when set
	seq       int64
	observed  []Response
	tickets   []Ticket
	authorize func(n int) error // n counts authorizations from 1
	observe   func(r Response) error
}

func (s *fakeStopper) record(e string) {
	if s.events != nil {
		*s.events = append(*s.events, e)
	}
}

func (s *fakeStopper) Authorize(_ context.Context, _ sites.Site) (Ticket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	s.record("authorize")
	if s.authorize != nil {
		if err := s.authorize(int(s.seq)); err != nil {
			return Ticket{}, err
		}
	}
	return Ticket{Seq: s.seq}, nil
}

func (s *fakeStopper) Observe(ctx context.Context, _ sites.Site, t Ticket, r Response) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.record(fmt.Sprintf("observe %d", r.StatusCode))
	s.observed = append(s.observed, r)
	s.tickets = append(s.tickets, t)
	if s.observe != nil {
		return s.observe(r)
	}
	return nil
}

type recordingLimiter struct{ events *[]string }

func (l recordingLimiter) Wait(context.Context, string, time.Duration) error {
	*l.events = append(*l.events, "wait")
	return nil
}

var errStopped = fmt.Errorf("%w: test stop", ErrSiteStopped)

// The stop is checked immediately before every request: after the
// rate-limit wait, for the first request, each redirect and robots.txt.
func TestStopIsCheckedRightBeforeEveryRequest(t *testing.T) {
	srv := newCountingServer(t, redirecting)
	var events []string
	st := &fakeStopper{events: &events}
	f := newFetcher(t, Options{Limiter: recordingLimiter{&events}, Stopper: st})
	site := limitedSite(t, srv.URL)
	if _, err := f.Fetch(context.Background(), site, srv.URL+"/9"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.FetchRobots(context.Background(), site); err != nil {
		t.Fatal(err)
	}
	want := "[wait authorize wait authorize observe 200 wait authorize observe 200]"
	if got := fmt.Sprint(events); got != want {
		t.Errorf("events = %s, want %s", got, want)
	}
	// The final response is reported with the ticket of the redirect, not the first request.
	if len(st.tickets) != 2 || st.tickets[0].Seq != 2 || st.tickets[1].Seq != 3 {
		t.Errorf("tickets = %v, want [{2} {3}]", st.tickets)
	}
}

func TestStoppedSiteSendsNothing(t *testing.T) {
	srv := newCountingServer(t, redirecting)
	st := &fakeStopper{authorize: func(int) error { return errStopped }}
	f := newFetcher(t, Options{Stopper: st})
	site := localSite(t, srv.URL)
	_, err := f.Fetch(context.Background(), site, srv.URL+"/9/")
	var fe *Error
	if !errors.As(err, &fe) || fe.Kind != KindStopped || !errors.Is(err, ErrSiteStopped) {
		t.Fatalf("Fetch() err = %v, want KindStopped", err)
	}
	_, err = f.FetchRobots(context.Background(), site)
	if !errors.As(err, &fe) || fe.Kind != KindStopped {
		t.Fatalf("FetchRobots() err = %v, want KindStopped", err)
	}
	if n := srv.count("/9/") + srv.count("/robots.txt"); n != 0 {
		t.Errorf("server got %d requests, want 0", n)
	}
}

// A stop that becomes visible between a request and its redirect stops the
// redirect from being sent.
func TestStopBeforeARedirect(t *testing.T) {
	srv := newCountingServer(t, redirecting)
	st := &fakeStopper{authorize: func(n int) error {
		if n > 1 {
			return errStopped
		}
		return nil
	}}
	_, err := newFetcher(t, Options{Stopper: st}).Fetch(context.Background(), localSite(t, srv.URL), srv.URL+"/9")
	var fe *Error
	if !errors.As(err, &fe) || fe.Kind != KindStopped {
		t.Fatalf("Fetch() err = %v, want KindStopped", err)
	}
	if srv.count("/9") != 1 || srv.count("/9/") != 0 {
		t.Errorf("hits /9 = %d, /9/ = %d; want 1, 0", srv.count("/9"), srv.count("/9/"))
	}
}

// If the stop cannot be checked, nothing is sent and the fetch is retried.
func TestStopCheckFailureSendsNothing(t *testing.T) {
	srv := newCountingServer(t, htmlHandler(page))
	st := &fakeStopper{authorize: func(int) error { return errors.New("database unreachable") }}
	_, err := newFetcher(t, Options{Stopper: st}).Fetch(context.Background(), localSite(t, srv.URL), srv.URL+"/9/")
	var fe *Error
	if !errors.As(err, &fe) || fe.Kind != KindPolicy || !fe.Retryable {
		t.Fatalf("Fetch() err = %v, want retryable KindPolicy", err)
	}
	if srv.count("/9/") != 0 {
		t.Error("a request was sent although the stop could not be checked")
	}
}

// A response that stops the site is reported to the stopper and not used.
func TestResponseThatStopsTheSite(t *testing.T) {
	srv := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("<p>busy</p>"))
	})
	st := &fakeStopper{observe: func(Response) error { return errStopped }}
	site := localSite(t, srv.URL)
	r, err := newFetcher(t, Options{Stopper: st}).Fetch(context.Background(), site, srv.URL+"/9/")
	var fe *Error
	if r != nil || !errors.As(err, &fe) || fe.Kind != KindStopped {
		t.Fatalf("Fetch() = %v, %v; want KindStopped", r, err)
	}
	o := st.observed[0]
	if o.StatusCode != 503 || string(o.Body) != "<p>busy</p>" || o.RetryAfter != 120*time.Second ||
		o.Header.Get("Retry-After") != "120" || o.URL != srv.URL+"/9/" {
		t.Errorf("observed %+v", o)
	}

	// robots.txt: a stop is not a result the robots.txt checker could cache.
	_, err = newFetcher(t, Options{Stopper: st}).FetchRobots(context.Background(), site)
	if !errors.As(err, &fe) || fe.Kind != KindStopped {
		t.Fatalf("FetchRobots() err = %v, want KindStopped", err)
	}
}

// If the stop rules cannot be applied, the response is not used (fail closed).
func TestObserveFailureIsRetried(t *testing.T) {
	srv := newCountingServer(t, htmlHandler(page))
	st := &fakeStopper{observe: func(Response) error { return errors.New("redis unreachable") }}
	_, err := newFetcher(t, Options{Stopper: st}).Fetch(context.Background(), localSite(t, srv.URL), srv.URL+"/9/")
	var fe *Error
	if !errors.As(err, &fe) || fe.Kind != KindPolicy || !fe.Retryable {
		t.Fatalf("Fetch() err = %v, want retryable KindPolicy", err)
	}
}

// A stop is recorded even if the worker starts shutting down while it is
// being reported.
func TestObserveOutlivesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := newCountingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})
	var observeErr error
	st := &fakeStopper{observe: func(Response) error {
		cancel() // shutdown begins while the stop is being recorded
		return errStopped
	}}
	st2 := ctxCheckingStopper{fakeStopper: st, err: &observeErr}
	_, err := newFetcher(t, Options{Stopper: st2}).Fetch(ctx, localSite(t, srv.URL), srv.URL+"/9/")
	var fe *Error
	if !errors.As(err, &fe) || fe.Kind != KindStopped {
		t.Fatalf("Fetch() err = %v, want KindStopped", err)
	}
	if observeErr != nil {
		t.Errorf("Observe ran with a canceled context: %v", observeErr)
	}
}

// ctxCheckingStopper records whether Observe's context was canceled after
// the inner stopper ran.
type ctxCheckingStopper struct {
	*fakeStopper
	err *error
}

func (s ctxCheckingStopper) Observe(ctx context.Context, site sites.Site, t Ticket, r Response) error {
	err := s.fakeStopper.Observe(ctx, site, t, r)
	*s.err = ctx.Err()
	return err
}

// Fail closed: a real site is never fetched without the site-wide stop.
func TestRealSiteRequiresAStopper(t *testing.T) {
	srv := newCountingServer(t, htmlHandler(page))
	f, err := New(Options{Timeout: 5 * time.Second, MaxBytes: 1 << 20, Contact: testContact})
	if err != nil {
		t.Fatal(err)
	}
	remote := localSite(t, srv.URL) // not marked Local
	if _, err := f.Fetch(context.Background(), remote, srv.URL+"/9/"); !errors.Is(err, ErrNoStopper) {
		t.Errorf("Fetch() err = %v, want ErrNoStopper", err)
	}
	if _, err := f.FetchRobots(context.Background(), remote); !errors.Is(err, ErrNoStopper) {
		t.Errorf("FetchRobots() err = %v, want ErrNoStopper", err)
	}
	if srv.count("/9/")+srv.count("/robots.txt") != 0 {
		t.Error("a request was sent")
	}
	local := remote
	local.Local = true
	if _, err := f.Fetch(context.Background(), local, srv.URL+"/9/"); err != nil {
		t.Errorf("local site: %v", err)
	}
}
