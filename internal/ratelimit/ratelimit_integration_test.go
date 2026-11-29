//go:build integration

package ratelimit

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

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
		if err := l.Claim(ctx, host, interval); err != nil {
			errs <- err
			return
		}
		bDone <- time.Now()
	}()
	time.Sleep(delay) // A is held up after its slot
	if err := l.Claim(ctx, host, interval); err != nil {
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
				err := l.Claim(context.Background(), "example.test", interval)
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
	if err := l.Claim(ctx, "example.test", 2*time.Second); err != nil {
		t.Fatal(err)
	}
	err := l.Claim(ctx, "example.test", 2*time.Second)
	var busy *BusyError
	if !errors.As(err, &busy) || busy.RetryAfter() < time.Second {
		t.Fatalf("second claim = %v, want BusyError with a retry after about 2s", err)
	}
	if err := l.Claim(ctx, "example.test", 0); err == nil {
		t.Fatal("Claim accepted a zero interval")
	}
}
