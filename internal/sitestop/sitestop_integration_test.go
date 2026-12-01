//go:build integration

package sitestop

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/robots"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.RunSerialized(m)) }

var site = sites.Site{Name: "bips", Scheme: "https", Host: "bips.dev"}

type env struct {
	stops *Stops
	store *store.Store
	pool  *pgxpool.Pool
	rdb   *redis.Client
	// next stands in for the rate limiter's release numbers, which the
	// fetcher puts in each ticket in release order (fetch.Limiter.Claim).
	next *atomic.Int64
}

func newEnv(t *testing.T) env {
	t.Helper()
	pool := testenv.ResetDatabase(t)
	st := store.New(pool)
	opt := testenv.ResetRedis(t)
	rdb := redis.NewClient(&redis.Options{Addr: opt.Addr, DB: opt.DB})
	t.Cleanup(func() { _ = rdb.Close() })
	return env{stops: New(st, rdb, slog.New(slog.NewTextHandler(io.Discard, nil))), store: st, pool: pool, rdb: rdb,
		next: &atomic.Int64{}}
}

// release checks the stop as the fetcher does before a release, and returns
// the ticket of the next released request.
func (e env) release(t *testing.T) fetch.Ticket {
	t.Helper()
	if err := e.stops.Authorize(context.Background(), site); err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	return fetch.Ticket{Seq: e.next.Add(1)}
}

func status(code int) fetch.Response {
	return fetch.Response{URL: "https://bips.dev/9/", StatusCode: code, Header: http.Header{"Content-Type": {"text/html"}}}
}

// observe reports a response and returns whether the site is now stopped.
func (e env) observe(t *testing.T, tk fetch.Ticket, code int) bool {
	t.Helper()
	err := e.stops.Observe(context.Background(), site, tk, status(code))
	if err != nil && !errors.Is(err, fetch.ErrSiteStopped) {
		t.Fatalf("Observe: %v", err)
	}
	return err != nil
}

func (e env) stopped(t *testing.T) (store.SiteStop, bool) {
	t.Helper()
	s, ok, err := e.store.ActiveSiteStop(context.Background(), site.Name)
	if err != nil {
		t.Fatal(err)
	}
	return s, ok
}

// Authorize only checks: it writes nothing (release numbers come from the
// rate limiter, at the release), and it refuses a stopped site.
func TestAuthorizeChecksOnlyAndRefusesAStoppedSite(t *testing.T) {
	e := newEnv(t)
	a := e.release(t)
	_ = e.release(t)
	seqKey, _, _ := Keys(site.Name)
	if n, err := e.rdb.Exists(context.Background(), seqKey).Result(); err != nil || n != 0 {
		t.Errorf("Authorize wrote the sequence key (exists %d, %v); it must have no side effects", n, err)
	}
	if e.observe(t, a, 403) != true {
		t.Fatal("HTTP 403 did not stop the site")
	}
	err := e.stops.Authorize(context.Background(), site)
	var se *StoppedError
	if !errors.As(err, &se) || !errors.Is(err, fetch.ErrSiteStopped) || se.Stop.Kind != store.StopForbidden {
		t.Errorf("Authorize after a 403 = %v, want a forbidden stop", err)
	}
}

// Fail closed: if PostgreSQL cannot be reached, nothing is authorized. (A
// request whose release cannot be numbered because Redis is unreachable
// fails in the rate limiter's Claim, and is not sent either.)
func TestAuthorizeFailsClosed(t *testing.T) {
	pool := testenv.ResetDatabase(t)
	opt := testenv.ResetRedis(t)
	rdb := redis.NewClient(&redis.Options{Addr: opt.Addr, DB: opt.DB})
	defer func() { _ = rdb.Close() }()
	s := New(store.New(pool), rdb, slog.New(slog.NewTextHandler(io.Discard, nil)))
	pool.Close()
	if err := s.Authorize(context.Background(), site); err == nil {
		t.Error("Authorize with PostgreSQL closed succeeded")
	}
}

func TestTwoConsecutiveThrottlesStop(t *testing.T) {
	for _, codes := range [][2]int{{429, 429}, {503, 429}, {520, 502}} {
		e := newEnv(t)
		if e.observe(t, e.release(t), codes[0]) {
			t.Fatalf("%v: one throttling response stopped the site", codes)
		}
		if !e.observe(t, e.release(t), codes[1]) {
			t.Fatalf("%v: two consecutive throttling responses did not stop the site", codes)
		}
		if s, ok := e.stopped(t); !ok || s.Kind != store.StopThrottled || s.StatusCode != codes[1] {
			t.Errorf("%v: stop = %+v, %v", codes, s, ok)
		}
	}
}

// TestFirstServerErrorStopsAStrictSite (D-81): for a site with
// StopOnFirstServerError (Site B), one 429 or 5xx on any request, a script
// or data file as much as a page or robots.txt, stops the site at once; the
// rule for other sites is unchanged (TestTwoConsecutiveThrottlesStop).
func TestFirstServerErrorStopsAStrictSite(t *testing.T) {
	strict := sites.Site{Name: "forkcast", Scheme: "https", Host: "forkcast.org", StopOnFirstServerError: true}
	for _, tt := range []struct {
		url  string
		code int
	}{
		{"https://forkcast.org/robots.txt", 503},
		{"https://forkcast.org/_astro/CallPage.js", 500},
		{"https://forkcast.org/artifacts/acde/2026-11-27_249/tldr.json", 429},
		{"https://forkcast.org/calls/acde/249/", 501},
	} {
		e := newEnv(t)
		err := e.stops.Observe(context.Background(), strict, fetch.Ticket{Seq: 1},
			fetch.Response{URL: tt.url, StatusCode: tt.code, Header: http.Header{"Content-Type": {"application/json"}}})
		if !errors.Is(err, fetch.ErrSiteStopped) {
			t.Fatalf("%d on %s: Observe = %v, want a site stop", tt.code, tt.url, err)
		}
		s, ok, err := e.store.ActiveSiteStop(context.Background(), strict.Name)
		if err != nil || !ok || s.Kind != store.StopThrottled || s.URL != tt.url || s.StatusCode != tt.code {
			t.Errorf("%d on %s: stop = %+v, %v, %v", tt.code, tt.url, s, ok, err)
		}
		if err := e.stops.Authorize(context.Background(), strict); !errors.Is(err, fetch.ErrSiteStopped) {
			t.Errorf("%d on %s: Authorize after the stop = %v", tt.code, tt.url, err)
		}
	}
	// A 404 is not serious: no stop.
	e := newEnv(t)
	if err := e.stops.Observe(context.Background(), strict, fetch.Ticket{Seq: 1},
		fetch.Response{URL: "https://forkcast.org/artifacts/acde/2026-11-27_249/tldr.json", StatusCode: 404}); err != nil {
		t.Errorf("404: %v, want no stop", err)
	}
}

func TestASuccessSentBetweenThrottlesResets(t *testing.T) {
	e := newEnv(t)
	for _, code := range []int{429, 200, 503, 304, 429, 404} {
		if e.observe(t, e.release(t), code) {
			t.Fatalf("stopped at HTTP %d; every throttle was followed by a success", code)
		}
	}
	// 404 is neutral: it neither resets nor counts.
	if !e.observe(t, e.release(t), 429) {
		t.Error("429, 404, 429 did not stop the site")
	}
}

// Responses arriving out of order never delay a stop (D-51).
func TestOutOfOrderResponses(t *testing.T) {
	type arrival struct {
		req  int // index of the request in send order
		code int
	}
	tests := []struct {
		name    string
		order   []arrival
		stopAt  int // index in order at which the site stops; -1 for never
		comment string
	}{
		{"late success after two throttles", []arrival{{0, 429}, {2, 200}, {1, 429}}, 2,
			"requests 0 and 1 were consecutive throttles; the success of request 2 must not hide that"},
		{"late older success", []arrival{{1, 429}, {2, 429}, {0, 200}}, 1, "1 and 2 are consecutive"},
		{"later throttle arrives first", []arrival{{2, 429}, {0, 200}, {1, 429}}, 2, "1 and 2 are consecutive"},
		{"success in between arrives last", []arrival{{0, 429}, {2, 429}, {1, 200}}, 1,
			"not consecutive in send order, but the success was still on its way: stopping sooner is the safe side"},
		{"success in between arrives first", []arrival{{1, 200}, {0, 429}, {2, 429}}, -1, "never consecutive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			tickets := []fetch.Ticket{e.release(t), e.release(t), e.release(t)}
			got := -1
			for i, a := range tt.order {
				if e.observe(t, tickets[a.req], a.code) && got == -1 {
					got = i
				}
			}
			if got != tt.stopAt {
				t.Errorf("stopped at arrival %d, want %d (%s)", got, tt.stopAt, tt.comment)
			}
		})
	}
}

// Many workers seeing throttling at once record a single stop.
func TestConcurrentThrottlesRecordOneStop(t *testing.T) {
	e := newEnv(t)
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := e.stops.Authorize(context.Background(), site); err != nil {
				return // stopped meanwhile
			}
			_ = e.stops.Observe(context.Background(), site, fetch.Ticket{Seq: e.next.Add(1)}, status(429))
		}()
	}
	wg.Wait()
	var n int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM site_stops`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("%d stops recorded, want 1", n)
	}
}

// Resume clears the robots.txt cache and the throttling state before the
// PostgreSQL stop, and keeps the site stopped if that fails (D-53).
func TestResume(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if err := e.stops.Resume(ctx, site, "nothing to resume"); !errors.Is(err, ErrNotStopped) {
		t.Errorf("Resume of a running site = %v, want ErrNotStopped", err)
	}
	e.observe(t, e.release(t), 429)
	if !e.observe(t, e.release(t), 429) {
		t.Fatal("not stopped")
	}
	if err := e.rdb.Set(ctx, robots.CacheKey(site), `{"state":"allow_all"}`, time.Hour).Err(); err != nil {
		t.Fatal(err)
	}
	if err := e.stops.Resume(ctx, site, "   "); err == nil {
		t.Error("Resume without a note succeeded")
	}
	if err := e.stops.Resume(ctx, site, "throttling understood; resuming"); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	seq, throttled, ok := Keys(site.Name)
	if n := e.rdb.Exists(ctx, robots.CacheKey(site), seq, throttled, ok).Val(); n != 0 {
		t.Errorf("%d Redis keys left after resuming, want 0", n)
	}
	if _, stopped := e.stopped(t); stopped {
		t.Error("still stopped after Resume")
	}
	// One throttle after resuming does not stop the site again: the old one was cleared.
	if e.observe(t, e.release(t), 429) {
		t.Error("a single 429 after resuming stopped the site")
	}
}

func TestResumeKeepsTheSiteStoppedIfRedisFails(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, _, err := e.stops.Stop(ctx, site.Name, "complaint received"); err != nil {
		t.Fatal(err)
	}
	_ = e.rdb.Close()
	if err := e.stops.Resume(ctx, site, "reviewed"); err == nil {
		t.Fatal("Resume succeeded with Redis unavailable")
	}
	if s, ok := e.stopped(t); !ok || s.Kind != store.StopManual {
		t.Errorf("stop = %+v, %v; want the manual stop still active", s, ok)
	}
}

// Oversized or unreadable responses still stop the site with the real stop
// and fetcher: the body error does not hide the status or headers (D-51).
func TestOversizedResponsesStopTheSite(t *testing.T) {
	big := strings.Repeat("x", 4096)
	tests := map[string]struct {
		header http.Header
		status int
		twice  bool // throttling needs two
		kind   string
	}{
		"oversized 403":                   {nil, 403, false, store.StopForbidden},
		"oversized 429s":                  {nil, 429, true, store.StopThrottled},
		"challenge header, oversized 200": {http.Header{"Cf-Mitigated": {"challenge"}}, 200, false, store.StopChallenge},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				for k, v := range tt.header {
					w.Header()[k] = v
				}
				w.Header().Set("Content-Type", "text/html")
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(big))
			}))
			defer srv.Close()
			u, _ := url.Parse(srv.URL)
			local := sites.Site{Name: site.Name, Scheme: u.Scheme, Host: u.Host, Method: sites.FetchHTTP, FetchEnabled: true,
				Extract: func(string, []byte) (document.Document, error) { return document.Document{}, nil }}
			f, err := fetch.New(fetch.Options{Timeout: 5 * time.Second, MaxBytes: 1024, Contact: "test@example.org", Stopper: e.stops})
			if err != nil {
				t.Fatal(err)
			}
			n := 1
			if tt.twice {
				n = 2
			}
			var last error
			for range n {
				_, last = f.Fetch(context.Background(), local, srv.URL+"/9/")
			}
			if !errors.Is(last, fetch.ErrSiteStopped) {
				t.Fatalf("Fetch() err = %v, want the site stopped", last)
			}
			if s, ok := e.stopped(t); !ok || s.Kind != tt.kind || s.StatusCode != tt.status {
				t.Errorf("stop = %+v, %v; want %s with HTTP %d", s, ok, tt.kind, tt.status)
			}
		})
	}
}

// TestRenderedChallengeStopsTheSite (M5-B gate 1): a Turnstile widget that
// JavaScript put into a rendered page stops the site; an ordinary rendered
// page records nothing (no success, no throttling).
func TestRenderedChallengeStopsTheSite(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ordinary := []byte(`<!DOCTYPE html><html><head><title>Proposal</title></head><body><div id="root"><h2>Treasury</h2></div></body></html>`)
	if err := e.stops.ObserveRendered(ctx, site, "https://bips.dev/1/", ordinary); err != nil {
		t.Fatalf("ordinary page: %v", err)
	}
	if _, stopped := e.stopped(t); stopped {
		t.Fatal("an ordinary rendered page stopped the site")
	}
	_, _, ok := Keys(site.Name)
	if n, err := e.rdb.Exists(ctx, ok).Result(); err != nil || n != 0 {
		t.Fatalf("a rendered page recorded a success (%d, %v)", n, err)
	}

	challenge := []byte(`<!DOCTYPE html><html><body><div id="root">` +
		`<iframe src="https://challenges.cloudflare.com/cdn-cgi/challenge-platform/h/b/turnstile/if/ov2/av0"></iframe></div></body></html>`)
	err := e.stops.ObserveRendered(ctx, site, "https://bips.dev/2/", challenge)
	if !errors.Is(err, fetch.ErrSiteStopped) {
		t.Fatalf("challenge page: %v, want the site stopped", err)
	}
	stop, stopped := e.stopped(t)
	if !stopped || stop.Kind != store.StopChallenge || stop.URL != "https://bips.dev/2/" ||
		!strings.Contains(stop.Reason, "rendered page") {
		t.Fatalf("stop = %+v (%v)", stop, stopped)
	}
	if err := e.stops.Authorize(ctx, site); !errors.Is(err, fetch.ErrSiteStopped) {
		t.Errorf("Authorize after the challenge: %v, want the stop", err)
	}
}
