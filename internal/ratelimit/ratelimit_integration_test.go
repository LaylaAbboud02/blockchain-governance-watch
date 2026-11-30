//go:build integration

package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.RunSerialized(m)) }

func client(t *testing.T) *redis.Client {
	t.Helper()
	opt := testenv.ResetRedis(t) // disposable loopback Redis, database 15 only
	c := redis.NewClient(&redis.Options{Addr: opt.Addr, DB: opt.DB})
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestRequestsAreSpacedByTheInterval(t *testing.T) {
	l := New(client(t), time.Second)
	const interval = 100 * time.Millisecond
	var times []time.Time
	for range 5 {
		if err := l.Wait(context.Background(), "example.test", interval); err != nil {
			t.Fatal(err)
		}
		times = append(times, time.Now())
	}
	for i := 1; i < len(times); i++ {
		if gap := times[i].Sub(times[i-1]); gap < interval-5*time.Millisecond {
			t.Errorf("request %d came %v after the previous one, want at least %v", i, gap, interval)
		}
	}
}

// TestRateIsSharedAcrossWorkers: 8 concurrent callers (stand-ins for
// workers) together never exceed one request per interval (POL-2).
func TestRateIsSharedAcrossWorkers(t *testing.T) {
	rdb := client(t)
	const interval = 50 * time.Millisecond
	const workers, perWorker = 8, 5

	var mu sync.Mutex
	var times []time.Time
	var wg sync.WaitGroup
	start := time.Now()
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l := New(rdb, 10*time.Second) // each worker has its own limiter value
			for range perWorker {
				if err := l.Wait(context.Background(), "shared.test", interval); err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				times = append(times, time.Now())
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	total := time.Since(start)

	// Slot k starts k intervals after slot 0, and no request starts before
	// its slot. (Consecutive gaps can look short when a goroutine wakes a
	// little late; that only delays a request, it never sends one early.)
	slices.SortFunc(times, func(a, b time.Time) int { return a.Compare(b) })
	for k := 1; k < len(times); k++ {
		if since := times[k].Sub(times[0]); since < time.Duration(k)*interval-20*time.Millisecond {
			t.Errorf("request %d came %v after the first, want at least %v (%d intervals)", k, since, time.Duration(k)*interval, k)
		}
		// A worker that woke late gave up its slot, so no two requests are
		// closer than the interval minus the tolerance.
		if gap := times[k].Sub(times[k-1]); gap < interval-LateTolerance-5*time.Millisecond {
			t.Errorf("requests %d and %d were %v apart, want at least %v", k-1, k, gap, interval-LateTolerance)
		}
	}
	if want := time.Duration(workers*perWorker-1) * interval; total < want-10*time.Millisecond {
		t.Errorf("%d requests took %v, want at least %v at one per %v", workers*perWorker, total, want, interval)
	}
}

func TestHostsAreIndependent(t *testing.T) {
	l := New(client(t), time.Second)
	if err := l.Wait(context.Background(), "a.test", time.Hour); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := l.Wait(context.Background(), "b.test", time.Hour); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 50*time.Millisecond {
		t.Error("another host had to wait")
	}
}

func TestBusyWhenTheSlotIsTooFarAway(t *testing.T) {
	l := New(client(t), 200*time.Millisecond)
	ctx := context.Background()
	if err := l.Wait(ctx, "busy.test", time.Second); err != nil {
		t.Fatal(err)
	}
	err := l.Wait(ctx, "busy.test", time.Second)
	var busy *BusyError
	if !errors.As(err, &busy) || busy.RetryAfter() < 700*time.Millisecond || busy.RetryAfter() > time.Second {
		t.Fatalf("Wait() = %v, want BusyError with about 1s to wait", err)
	}
	// Nothing was reserved: after the slot passes, the next request goes at once.
	time.Sleep(time.Second)
	start := time.Now()
	if err := l.Wait(ctx, "busy.test", time.Second); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Errorf("a refused reservation still delayed later requests")
	}
}

func TestWaitStopsWhenTheContextEnds(t *testing.T) {
	l := New(client(t), 10*time.Second)
	if err := l.Wait(context.Background(), "ctx.test", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := l.Wait(ctx, "ctx.test", 5*time.Second); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Wait() = %v, want the context's deadline error", err)
	}
}

func TestInvalidInterval(t *testing.T) {
	if err := New(client(t), 0).Wait(context.Background(), "x.test", 0); err == nil {
		t.Error("Wait() with a zero interval succeeded")
	}
}

// TestLateWakeDoesNotBunchRequests: a worker that wakes up late for its
// slot must not send its request right before the next worker's, which
// would put two requests at the server closer together than the interval.
// Measured at a local server.
func TestLateWakeDoesNotBunchRequests(t *testing.T) {
	rdb := client(t)
	const interval = 200 * time.Millisecond
	const oversleep = 150 * time.Millisecond

	var mu sync.Mutex
	var arrivals []time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		arrivals = append(arrivals, time.Now())
		mu.Unlock()
	}))
	defer srv.Close()
	get := func() {
		resp, err := http.Get(srv.URL)
		if err != nil {
			t.Error(err)
			return
		}
		_ = resp.Body.Close()
	}

	// Worker A reserves the first slot after a request already in flight,
	// then oversleeps by 150ms (a GC pause, an overloaded container...).
	ctx := context.Background()
	warm := New(rdb, 10*time.Second)
	if err := warm.Wait(ctx, srv.Listener.Addr().String(), interval); err != nil {
		t.Fatal(err)
	}
	get()
	late := New(rdb, 10*time.Second)
	var pauses atomic.Int32
	late.sleep = func(ctx context.Context, d time.Duration) error {
		if pauses.Add(1) == 1 { // one pause, then normal
			d += oversleep
		}
		return sleepCtx(ctx, d)
	}
	onTime := New(rdb, 10*time.Second)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if err := late.Wait(ctx, srv.Listener.Addr().String(), interval); err != nil {
			t.Error(err)
			return
		}
		get()
	}()
	time.Sleep(20 * time.Millisecond) // B reserves the slot after A's
	go func() {
		defer wg.Done()
		if err := onTime.Wait(ctx, srv.Listener.Addr().String(), interval); err != nil {
			t.Error(err)
			return
		}
		get()
	}()
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	slices.SortFunc(arrivals, func(a, b time.Time) int { return a.Compare(b) })
	if len(arrivals) != 3 {
		t.Fatalf("server received %d requests, want 3", len(arrivals))
	}
	for i := 1; i < len(arrivals); i++ {
		if gap := arrivals[i].Sub(arrivals[i-1]); gap < interval-LateTolerance-5*time.Millisecond {
			t.Errorf("requests %d and %d reached the server %v apart, want at least %v", i-1, i, gap, interval-LateTolerance)
		}
	}
	if pauses.Load() != 2 {
		t.Errorf("late worker slept %d times, want 2 (its first slot given up, a new one used)", pauses.Load())
	}
}

// TestAlwaysLateWorkerSendsNothing: a worker that keeps waking late gives up
// after a few slots and is told to retry later, instead of sending early.
func TestAlwaysLateWorkerSendsNothing(t *testing.T) {
	l := New(client(t), 10*time.Second)
	l.sleep = func(ctx context.Context, d time.Duration) error { return sleepCtx(ctx, d+50*time.Millisecond) }
	err := l.Wait(context.Background(), "late.test", 100*time.Millisecond)
	var busy *BusyError
	if !errors.As(err, &busy) || busy.RetryAfter() != 100*time.Millisecond {
		t.Errorf("Wait() = %v, want BusyError to retry after one interval", err)
	}
}

// TestClaimSpacesSendsAfterADelayedRequest (R-10): worker A takes the first
// slot but is held up for 80 ms before sending (for example a slow site-stop
// check); worker B takes the next slot on time. Without the claim, B would
// send 80 ms less than an interval after A. With it, B's send waits until an
// interval after A's.
func TestClaimSpacesSendsAfterADelayedRequest(t *testing.T) {
	l := New(client(t), time.Second)
	const host, interval, delay = "example.test", 200 * time.Millisecond, 80 * time.Millisecond
	ctx := context.Background()

	if err := l.Wait(ctx, host, interval); err != nil { // A: first slot
		t.Fatal(err)
	}
	bDone := make(chan time.Time, 1)
	errs := make(chan error, 1)
	go func() { // B: next slot, then claims at once
		if err := l.Wait(ctx, host, interval); err != nil {
			errs <- err
			return
		}
		if _, err := l.Claim(ctx, host, interval, nil); err != nil {
			errs <- err
			return
		}
		bDone <- time.Now()
	}()
	time.Sleep(delay) // A is held up after its slot
	if _, err := l.Claim(ctx, host, interval, nil); err != nil {
		t.Fatal(err)
	}
	aSent := time.Now()
	select {
	case err := <-errs:
		t.Fatal(err)
	case bSent := <-bDone:
		// The claims use Redis' clock; allow the reply's round trip.
		if gap := bSent.Sub(aSent); gap < interval-5*time.Millisecond {
			t.Errorf("B sent %v after A, want at least %v (A was %v late)", gap, interval, delay)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("B never claimed")
	}
}

// TestConcurrentClaimsAreSpaced: callers claiming at the same instant, with
// or without slots, all send, one interval apart in some order. With a max
// wait too short for all of them, the claimed sends are still spaced and
// the others get a BusyError (they send nothing and are retried later).
func TestConcurrentClaimsAreSpaced(t *testing.T) {
	const interval = 60 * time.Millisecond
	run := func(maxWait time.Duration, withSlot bool) (sent []time.Time, busy int) {
		l := New(client(t), maxWait)
		var mu sync.Mutex
		var wg sync.WaitGroup
		for range 6 {
			wg.Go(func() {
				if withSlot {
					if err := l.Wait(context.Background(), "example.test", interval); err != nil {
						t.Error(err)
						return
					}
				}
				_, err := l.Claim(context.Background(), "example.test", interval, nil)
				mu.Lock()
				defer mu.Unlock()
				var b *BusyError
				switch {
				case err == nil:
					sent = append(sent, time.Now())
				case errors.As(err, &b):
					busy++
				default:
					t.Error(err)
				}
			})
		}
		wg.Wait()
		slices.SortFunc(sent, func(a, b time.Time) int { return a.Compare(b) })
		for i := 1; i < len(sent); i++ {
			if gap := sent[i].Sub(sent[i-1]); gap < interval-5*time.Millisecond {
				t.Errorf("sends %d and %d %v apart, want at least %v", i-1, i, gap, interval)
			}
		}
		return sent, busy
	}
	for _, withSlot := range []bool{true, false} {
		if sent, busy := run(time.Second, withSlot); len(sent) != 6 || busy != 0 {
			t.Errorf("slots %v: %d sent, %d busy; want all 6 sent", withSlot, len(sent), busy)
		}
	}
	// 150 ms is enough for the first three claims (0, 60 and 120 ms) only.
	if sent, busy := run(150*time.Millisecond, false); len(sent) < 2 || len(sent) > 3 || len(sent)+busy != 6 {
		t.Errorf("short max wait: %d sent, %d busy; want 2-3 sent and the rest busy", len(sent), busy)
	}
}

// TestClaimTooFarAwayIsBusy: a claim that would wait longer than the max
// wait records nothing and reports when to retry.
func TestClaimTooFarAwayIsBusy(t *testing.T) {
	l := New(client(t), 100*time.Millisecond)
	ctx := context.Background()
	if _, err := l.Claim(ctx, "example.test", 2*time.Second, nil); err != nil {
		t.Fatal(err)
	}
	_, err := l.Claim(ctx, "example.test", 2*time.Second, nil)
	var busy *BusyError
	if !errors.As(err, &busy) || busy.RetryAfter() < time.Second {
		t.Fatalf("second claim = %v, want BusyError with a retry after about 2s", err)
	}
	if _, err := l.Claim(ctx, "example.test", 0, nil); err == nil {
		t.Fatal("Claim accepted a zero interval")
	}
}

// TestReleaseNumbersFollowReleaseOrder: the number Claim returns is assigned
// in the same atomic step as the release, so numbers increase in the order
// requests are actually released, also when workers contend (the site-wide
// stop judges consecutive throttling by these numbers).
func TestReleaseNumbersFollowReleaseOrder(t *testing.T) {
	l := New(client(t), 2*time.Second)
	const interval = 40 * time.Millisecond
	type release struct {
		seq int64
		at  time.Time
	}
	var mu sync.Mutex
	var got []release
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			seq, err := l.Claim(context.Background(), "example.test", interval, nil)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			got = append(got, release{seq, time.Now()})
			mu.Unlock()
		})
	}
	wg.Wait()
	slices.SortFunc(got, func(a, b release) int { return a.at.Compare(b.at) })
	for i, r := range got {
		if r.seq != int64(i+1) {
			t.Fatalf("release %d got number %d; numbers in release order: %v", i+1, r.seq, got)
		}
	}
}

// TestClaimRechecksAfterEveryWait: a request that must wait for its release
// runs the caller's check after each wait; when the check fails (the site
// was stopped meanwhile), nothing is released and no number is used. A
// request released at once is not rechecked.
func TestClaimRechecksAfterEveryWait(t *testing.T) {
	l := New(client(t), 2*time.Second)
	ctx := context.Background()
	const host, interval = "example.test", 150 * time.Millisecond
	var checks atomic.Int32
	count := func(context.Context) error { checks.Add(1); return nil }

	if seq, err := l.Claim(ctx, host, interval, count); err != nil || seq != 1 {
		t.Fatalf("first claim = %d, %v", seq, err)
	}
	if checks.Load() != 0 {
		t.Errorf("a request released at once was rechecked %d times", checks.Load())
	}
	// Released an interval after the first: one wait, one recheck.
	if seq, err := l.Claim(ctx, host, interval, count); err != nil || seq != 2 {
		t.Fatalf("second claim = %d, %v", seq, err)
	}
	if checks.Load() != 1 {
		t.Errorf("rechecks = %d, want 1 (one wait)", checks.Load())
	}
	// The check after the wait fails: nothing is released.
	stopped := errors.New("site stopped meanwhile")
	if _, err := l.Claim(ctx, host, interval, func(context.Context) error { return stopped }); !errors.Is(err, stopped) {
		t.Fatalf("claim with a failing recheck = %v, want the check's error", err)
	}
	// No number was used by the refused claim.
	if seq, err := l.Claim(ctx, host, interval, nil); err != nil || seq != 3 {
		t.Fatalf("claim after the refused one = %d, %v; want number 3", seq, err)
	}
}

// TestClaimFailsClosedWithoutRedis: nothing is released when Redis cannot
// be reached.
func TestClaimFailsClosedWithoutRedis(t *testing.T) {
	rdb := client(t)
	l := New(rdb, time.Second)
	_ = rdb.Close()
	if _, err := l.Claim(context.Background(), "example.test", time.Second, nil); err == nil {
		t.Fatal("Claim succeeded with Redis closed")
	}
	// The pilot state is unavailable too: nothing is released (D-77).
	if _, err := l.ClaimPilot(context.Background(), pilotHost, time.Second, "http://pilot.test/a", nil); err == nil {
		t.Fatal("ClaimPilot succeeded with Redis closed")
	}
}

// Pilot stages (D-77).

const pilotHost = "pilot.test"

func TestPilotBudgetIsExhaustedAtomically(t *testing.T) {
	c := client(t)
	l := New(c, time.Second)
	ctx := context.Background()
	urls := []string{"http://pilot.test/robots.txt", "http://pilot.test/a", "http://pilot.test/b"}
	if err := l.SetPilot(ctx, pilotHost, 3, "test stage", urls); err != nil {
		t.Fatal(err)
	}
	for i, u := range []string{urls[0], urls[1], urls[1]} { // a repeat (retry) counts too
		if _, err := l.ClaimPilot(ctx, pilotHost, time.Millisecond, u, nil); err != nil {
			t.Fatalf("release %d: %v", i+1, err)
		}
	}
	if _, err := l.ClaimPilot(ctx, pilotHost, time.Millisecond, urls[2], nil); !errors.Is(err, ErrPilotBudgetExhausted) || !errors.Is(err, sites.ErrPilotRefused) {
		t.Fatalf("4th release: %v, want ErrPilotBudgetExhausted", err)
	}
	p, ok, err := l.Pilot(ctx, pilotHost)
	if err != nil || !ok || p.Released != 3 || p.Budget != 3 {
		t.Errorf("stage = %+v, %v, %v; want 3 of 3 released", p, ok, err)
	}
	if n, _ := c.Get(ctx, seqKeyPrefix+pilotHost).Int(); n != 3 {
		t.Errorf("release counter = %d, want 3", n)
	}
	// No automatic reset: it stays exhausted.
	time.Sleep(20 * time.Millisecond)
	if _, err := l.ClaimPilot(ctx, pilotHost, time.Millisecond, urls[0], nil); !errors.Is(err, ErrPilotBudgetExhausted) {
		t.Errorf("later release: %v, want ErrPilotBudgetExhausted", err)
	}
}

func TestConcurrentPilotClaimsNeverExceedTheBudget(t *testing.T) {
	c := client(t)
	ctx := context.Background()
	const budget, workers, attempts = 5, 8, 4
	if err := New(c, time.Second).SetPilot(ctx, pilotHost, budget, "concurrency", []string{"http://pilot.test/x"}); err != nil {
		t.Fatal(err)
	}
	var released, refused atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l := New(c, 5*time.Second) // one limiter per worker, like separate containers
			for i := 0; i < attempts; i++ {
				_, err := l.ClaimPilot(ctx, pilotHost, 2*time.Millisecond, "http://pilot.test/x", nil)
				switch {
				case err == nil:
					released.Add(1)
				case errors.Is(err, ErrPilotBudgetExhausted):
					refused.Add(1)
				default:
					t.Errorf("unexpected error: %v", err)
				}
			}
		}()
	}
	wg.Wait()
	if released.Load() != budget || refused.Load() != workers*attempts-budget {
		t.Errorf("released %d, refused %d; want exactly %d released of %d attempts", released.Load(), refused.Load(), budget, workers*attempts)
	}
	if n, _ := c.Get(ctx, seqKeyPrefix+pilotHost).Int(); n != budget {
		t.Errorf("release counter = %d, want %d", n, budget)
	}
}

func TestPilotRefusesWithoutAStageAndUnlistedURLs(t *testing.T) {
	c := client(t)
	l := New(c, time.Second)
	ctx := context.Background()
	if _, err := l.ClaimPilot(ctx, pilotHost, time.Millisecond, "http://pilot.test/a", nil); !errors.Is(err, ErrNoPilotStage) {
		t.Errorf("no stage: %v, want ErrNoPilotStage (fail closed)", err)
	}
	if err := l.SetPilot(ctx, pilotHost, 10, "stage", []string{"http://pilot.test/a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.ClaimPilot(ctx, pilotHost, time.Millisecond, "http://pilot.test/b", nil); !errors.Is(err, ErrPilotURLNotAllowed) {
		t.Errorf("unlisted URL: %v, want ErrPilotURLNotAllowed", err)
	}
	if p, _, _ := l.Pilot(ctx, pilotHost); p.Released != 0 {
		t.Errorf("released %d after refusals, want 0", p.Released)
	}
	if n, err := c.Exists(ctx, seqKeyPrefix+pilotHost, sentKeyPrefix+pilotHost).Result(); err != nil || n != 0 {
		t.Errorf("refusals touched the limiter state (%d keys, %v)", n, err)
	}
	// A stage is never replaced implicitly; clearing is explicit.
	if err := l.SetPilot(ctx, pilotHost, 99, "other", []string{"http://pilot.test/b"}); err == nil {
		t.Error("an existing stage was replaced")
	}
	if err := l.ClearPilot(ctx, pilotHost); err != nil {
		t.Fatal(err)
	}
	if _, err := l.ClaimPilot(ctx, pilotHost, time.Millisecond, "http://pilot.test/a", nil); !errors.Is(err, ErrNoPilotStage) {
		t.Errorf("after clearing: %v, want ErrNoPilotStage", err)
	}
	// Other hosts and plain Claim are unaffected.
	if _, err := l.Claim(ctx, "other.test", time.Millisecond, nil); err != nil {
		t.Errorf("plain Claim: %v", err)
	}
}

// TestMalformedPilotStageFailsClosed (D-77): a stage whose budget or
// released count is missing, not an integer or negative releases nothing,
// and its fields are left as they are (never reset).
func TestMalformedPilotStageFailsClosed(t *testing.T) {
	c := client(t)
	l := New(c, time.Second)
	ctx := context.Background()
	const u = "http://pilot.test/a"
	for name, fields := range map[string][]string{
		"released missing":     {"budget", "5"},
		"budget missing":       {"released", "0"},
		"released not integer": {"budget", "5", "released", "abc"},
		"budget not integer":   {"budget", "x", "released", "0"},
		"budget fractional":    {"budget", "2.5", "released", "0"},
		"released negative":    {"budget", "5", "released", "-1"},
	} {
		if err := c.Del(ctx, pilotKeyPrefix+pilotHost, pilotURLsKeyPrefix+pilotHost, seqKeyPrefix+pilotHost, sentKeyPrefix+pilotHost).Err(); err != nil {
			t.Fatal(err)
		}
		args := []any{"stage", "malformed"}
		for _, f := range fields {
			args = append(args, f)
		}
		if err := c.HSet(ctx, pilotKeyPrefix+pilotHost, args...).Err(); err != nil {
			t.Fatal(err)
		}
		if err := c.SAdd(ctx, pilotURLsKeyPrefix+pilotHost, u).Err(); err != nil {
			t.Fatal(err)
		}
		before, _ := c.HGetAll(ctx, pilotKeyPrefix+pilotHost).Result()
		if _, err := l.ClaimPilot(ctx, pilotHost, time.Millisecond, u, nil); !errors.Is(err, ErrPilotStageMalformed) || !errors.Is(err, sites.ErrPilotRefused) {
			t.Errorf("%s: %v, want ErrPilotStageMalformed", name, err)
		}
		after, _ := c.HGetAll(ctx, pilotKeyPrefix+pilotHost).Result()
		if !reflect.DeepEqual(before, after) {
			t.Errorf("%s: stage changed from %v to %v", name, before, after)
		}
		if n, _ := c.Exists(ctx, seqKeyPrefix+pilotHost, sentKeyPrefix+pilotHost).Result(); n != 0 {
			t.Errorf("%s: a request was released", name)
		}
		if _, _, err := l.Pilot(ctx, pilotHost); !errors.Is(err, ErrPilotStageMalformed) {
			t.Errorf("%s: Pilot() = %v, want ErrPilotStageMalformed", name, err)
		}
	}
}

// TestScopeStageReleasesAnyURLWithinTheBudget (D-78): a scope-mode stage
// has no URL list (the fetcher's page-scope checks decide); it still
// requires the stage and stops at the budget, shared by all workers.
func TestScopeStageReleasesAnyURLWithinTheBudget(t *testing.T) {
	c := client(t)
	ctx := context.Background()
	l := New(c, 5*time.Second)
	if _, err := l.ClaimPilot(ctx, pilotHost, time.Millisecond, "http://pilot.test/any", nil); !errors.Is(err, ErrNoPilotStage) {
		t.Fatalf("no stage: %v, want ErrNoPilotStage", err)
	}
	if err := l.SetPilotScope(ctx, pilotHost, 6, "full crawl"); err != nil {
		t.Fatal(err)
	}
	if err := l.SetPilotScope(ctx, pilotHost, 99, "again"); err == nil {
		t.Error("an existing stage was replaced")
	}
	var released, refused atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			wl := New(c, 5*time.Second)
			for i := 0; i < 4; i++ {
				_, err := wl.ClaimPilot(ctx, pilotHost, 2*time.Millisecond, fmt.Sprintf("http://pilot.test/%d/%d", w, i), nil)
				switch {
				case err == nil:
					released.Add(1)
				case errors.Is(err, ErrPilotBudgetExhausted):
					refused.Add(1)
				default:
					t.Errorf("unexpected: %v", err)
				}
			}
		}(w)
	}
	wg.Wait()
	if released.Load() != 6 || refused.Load() != 10 {
		t.Errorf("released %d, refused %d; want 6 and 10", released.Load(), refused.Load())
	}
	p, ok, err := l.Pilot(ctx, pilotHost)
	if err != nil || !ok || p.Mode != PilotModeScope || p.Released != 6 || len(p.URLs) != 0 {
		t.Errorf("stage = %+v, %v, %v", p, ok, err)
	}
}

// TestUnknownPilotModeFailsClosed (D-78): a stage whose mode is neither
// "urls" nor "scope" releases nothing; a stage without a mode is a URL
// stage (the stricter default).
func TestUnknownPilotModeFailsClosed(t *testing.T) {
	c := client(t)
	ctx := context.Background()
	l := New(c, time.Second)
	if err := c.HSet(ctx, pilotKeyPrefix+pilotHost, "budget", 5, "released", 0, "stage", "x", "mode", "everything").Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := l.ClaimPilot(ctx, pilotHost, time.Millisecond, "http://pilot.test/a", nil); !errors.Is(err, ErrPilotStageMalformed) {
		t.Errorf("unknown mode: %v, want ErrPilotStageMalformed", err)
	}
	if err := c.HDel(ctx, pilotKeyPrefix+pilotHost, "mode").Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := l.ClaimPilot(ctx, pilotHost, time.Millisecond, "http://pilot.test/a", nil); !errors.Is(err, ErrPilotURLNotAllowed) {
		t.Errorf("no mode (URL stage, empty list): %v, want ErrPilotURLNotAllowed", err)
	}
	if p, _, _ := l.Pilot(ctx, pilotHost); p.Released != 0 {
		t.Errorf("released %d", p.Released)
	}
}
