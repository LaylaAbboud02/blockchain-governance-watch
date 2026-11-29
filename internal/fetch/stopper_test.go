package fetch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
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
	checks    int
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

func (s *fakeStopper) Authorize(_ context.Context, _ sites.Site) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checks++
	s.record("authorize")
	if s.authorize != nil {
		return s.authorize(s.checks)
	}
	return nil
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

// Claim releases at once, numbering releases from 1.
func (l recordingLimiter) Claim(context.Context, string, time.Duration, func(context.Context) error) (int64, error) {
	*l.events = append(*l.events, "claim")
	n := 0
	for _, e := range *l.events {
		if e == "claim" {
			n++
		}
	}
	return int64(n), nil
}

var errStopped = fmt.Errorf("%w: test stop", ErrSiteStopped)

// The stop is checked right before every request: after the rate-limit
// wait, for the first request, each redirect and robots.txt; only the send
// time claim comes after it, as the very last step (R-10).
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
	want := "[wait authorize claim wait authorize claim observe 200 wait authorize claim observe 200]"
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

// --- Responses whose body is rejected are still reported (D-51) ---

// abortAfter writes a response that declares a longer body than it sends,
// then breaks the connection: reading the body fails.
func abortAfter(status int, header http.Header) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range header {
			w.Header()[k] = v
		}
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(status)
		_, _ = w.Write([]byte("<p>partial"))
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		panic(http.ErrAbortHandler)
	}
}

// oversized serves a body larger than the fetcher's limit, with or without
// a Content-Length.
func oversized(status int, header http.Header, withLength bool) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range header {
			w.Header()[k] = v
		}
		body := strings.Repeat("x", 4096)
		if withLength {
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func TestRejectedBodiesAreStillObserved(t *testing.T) {
	html := http.Header{"Content-Type": {"text/html"}}
	challenge := http.Header{"Content-Type": {"text/html"}, "Cf-Mitigated": {"challenge"}}
	throttled := http.Header{"Content-Type": {"text/html"}, "Retry-After": {"30"}}
	tests := map[string]struct {
		handler http.HandlerFunc
		status  int
		want    Kind // the error when the stopper does not stop the site
	}{
		"403 over Content-Length":         {oversized(403, html, true), 403, KindTooLarge},
		"403 over the limit, no length":   {oversized(403, html, false), 403, KindTooLarge},
		"429 over Content-Length":         {oversized(429, throttled, true), 429, KindTooLarge},
		"503 over the limit, no length":   {oversized(503, throttled, false), 503, KindTooLarge},
		"challenge header, oversized 200": {oversized(200, challenge, true), 200, KindTooLarge},
		"403 body read fails":             {abortAfter(403, html), 403, KindNetwork},
		"503 body read fails":             {abortAfter(503, throttled), 503, KindNetwork},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			srv := newCountingServer(t, tt.handler)
			site := localSite(t, srv.URL)

			// Not stopped: the original error is kept, and the response was
			// reported exactly once with its status and headers.
			st := &fakeStopper{}
			_, err := newFetcher(t, Options{MaxBytes: 1024, Stopper: st}).Fetch(context.Background(), site, srv.URL+"/9/")
			var fe *Error
			if !errors.As(err, &fe) || fe.Kind != tt.want {
				t.Fatalf("Fetch() err = %v, want %s", err, tt.want)
			}
			if len(st.observed) != 1 {
				t.Fatalf("observed %d times, want exactly once", len(st.observed))
			}
			o := st.observed[0]
			if o.StatusCode != tt.status || o.Header.Get("Content-Type") != "text/html" || len(o.Body) > 1024 {
				t.Errorf("observed status %d, headers %v, %d body bytes", o.StatusCode, o.Header, len(o.Body))
			}
			if tt.status >= 500 || tt.status == 429 {
				if o.RetryAfter != 30*time.Second {
					t.Errorf("observed Retry-After %v, want 30s", o.RetryAfter)
				}
			}

			// Stopped by that response: the stop wins over the body error.
			stop := &fakeStopper{observe: func(Response) error { return errStopped }}
			_, err = newFetcher(t, Options{MaxBytes: 1024, Stopper: stop}).Fetch(context.Background(), site, srv.URL+"/9/")
			if !errors.As(err, &fe) || fe.Kind != KindStopped || len(stop.observed) != 1 {
				t.Errorf("stopping response: err = %v, observed %d; want KindStopped, once", err, len(stop.observed))
			}
		})
	}
}

// robots.txt: a 403 or 503 whose body cannot be read is still reported once.
func TestRobotsReadFailureIsStillObserved(t *testing.T) {
	for _, status := range []int{403, 503} {
		srv := newCountingServer(t, abortAfter(status, http.Header{"Content-Type": {"text/plain"}}))
		site := localSite(t, srv.URL)
		st := &fakeStopper{}
		_, err := newFetcher(t, Options{Stopper: st}).FetchRobots(context.Background(), site)
		var fe *Error
		if !errors.As(err, &fe) || fe.Kind != KindNetwork || len(st.observed) != 1 || st.observed[0].StatusCode != status {
			t.Errorf("HTTP %d: err = %v, observed %d; want KindNetwork, observed once", status, err, len(st.observed))
		}
		stop := &fakeStopper{observe: func(Response) error { return errStopped }}
		_, err = newFetcher(t, Options{Stopper: stop}).FetchRobots(context.Background(), site)
		if !errors.As(err, &fe) || fe.Kind != KindStopped {
			t.Errorf("HTTP %d stopping: err = %v, want KindStopped", status, err)
		}
	}
}

// A normal page is still reported once, with its full body.
func TestSuccessIsObservedOnce(t *testing.T) {
	srv := newCountingServer(t, htmlHandler(page))
	st := &fakeStopper{}
	r, err := newFetcher(t, Options{Stopper: st}).Fetch(context.Background(), localSite(t, srv.URL), srv.URL+"/9/")
	if err != nil || r.Outcome != OK {
		t.Fatalf("Fetch() = %v, %v", r, err)
	}
	if len(st.observed) != 1 || string(st.observed[0].Body) != page {
		t.Errorf("observed %d responses, want once with the full body", len(st.observed))
	}
}

// waitingLimiter makes every release wait once, calling the recheck, as the
// real limiter does after a wait.
type waitingLimiter struct{ n int64 }

func (*waitingLimiter) Wait(context.Context, string, time.Duration) error { return nil }

func (l *waitingLimiter) Claim(ctx context.Context, _ string, _ time.Duration, recheck func(context.Context) error) (int64, error) {
	if recheck != nil {
		if err := recheck(ctx); err != nil {
			return 0, err
		}
	}
	l.n++
	return l.n, nil
}

// The stop is checked again after a wait for the release: a site stopped
// during the wait sends nothing, for pages and robots.txt alike (review of
// PR #19, issue 1).
func TestStopIsRecheckedAfterTheReleaseWait(t *testing.T) {
	srv := newCountingServer(t, htmlHandler(page))
	// The first check passes; the check after the wait finds the site stopped.
	st := &fakeStopper{authorize: func(n int) error {
		if n%2 == 0 {
			return errStopped
		}
		return nil
	}}
	f := newFetcher(t, Options{Limiter: &waitingLimiter{}, Stopper: st})
	site := limitedSite(t, srv.URL)
	_, err := f.Fetch(context.Background(), site, srv.URL+"/9/")
	wantFetchError(t, err, KindStopped, true)
	_, err = f.FetchRobots(context.Background(), site)
	wantFetchError(t, err, KindStopped, true)
	if srv.count("/9/") != 0 || srv.count("/robots.txt") != 0 {
		t.Errorf("requests sent after the site was stopped during the wait")
	}
	if st.checks != 4 {
		t.Errorf("stop checks = %d, want 4 (before and after each wait)", st.checks)
	}
}
