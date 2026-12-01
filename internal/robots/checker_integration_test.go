//go:build integration

package robots

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ratelimit"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.RunSerialized(m)) }

func redisClient(t *testing.T) *redis.Client {
	t.Helper()
	opt := testenv.ResetRedis(t) // disposable loopback Redis, database 15 only
	c := redis.NewClient(&redis.Options{Addr: opt.Addr, DB: opt.DB})
	t.Cleanup(func() { _ = c.Close() })
	return c
}

var site = sites.Site{
	Name: "test", Scheme: "http", Host: "robots.test:8080", Method: sites.FetchHTTP, FetchEnabled: true,
	Extract: func(string, []byte) (document.Document, error) { return document.Document{}, nil },
}

// fakeFetcher returns scripted robots.txt results, one per call (the last repeats).
type fakeFetcher struct {
	mu      sync.Mutex
	results []func() (*fetch.RobotsResult, error)
	calls   atomic.Int32
	delay   time.Duration
}

func (f *fakeFetcher) FetchRobots(context.Context, sites.Site) (*fetch.RobotsResult, error) {
	n := int(f.calls.Add(1))
	time.Sleep(f.delay)
	f.mu.Lock()
	defer f.mu.Unlock()
	i := min(n, len(f.results)) - 1
	return f.results[i]()
}

func status(code int, body string, retryAfter time.Duration) func() (*fetch.RobotsResult, error) {
	return func() (*fetch.RobotsResult, error) {
		return &fetch.RobotsResult{URL: "http://robots.test:8080/robots.txt", StatusCode: code, Body: []byte(body), RetryAfter: retryAfter}, nil
	}
}

func failure(err error) func() (*fetch.RobotsResult, error) {
	return func() (*fetch.RobotsResult, error) { return nil, err }
}

const disallowPrivate = "User-agent: *\nDisallow: /private/\n"

func TestRulesAreEnforcedAndCached(t *testing.T) {
	f := &fakeFetcher{results: []func() (*fetch.RobotsResult, error){status(200, disallowPrivate, 0)}}
	c := NewChecker(redisClient(t), f, Options{})
	ctx := context.Background()

	if err := c.Allow(ctx, site, "http://robots.test:8080/public/1/"); err != nil {
		t.Errorf("public URL: %v", err)
	}
	err := c.Allow(ctx, site, "http://robots.test:8080/private/1/")
	if !errors.Is(err, fetch.ErrDisallowed) {
		t.Errorf("private URL: %v, want ErrDisallowed", err)
	}
	var unavailable *fetch.UnavailableError
	if errors.As(err, &unavailable) {
		t.Error("an explicit Disallow was reported as unavailable")
	}
	// Queries are part of the matched target.
	if err := c.Allow(ctx, site, "http://robots.test:8080/search?q=private"); err != nil {
		t.Errorf("query URL: %v", err)
	}
	if n := f.calls.Load(); n != 1 {
		t.Errorf("robots.txt fetched %d times, want 1 (cached)", n)
	}
	// robots.txt itself never needs a check.
	if err := c.Allow(ctx, sites.Site{Scheme: "http", Host: "other.test"}, "http://other.test/robots.txt"); err != nil || f.calls.Load() != 1 {
		t.Errorf("/robots.txt: %v (fetches %d)", err, f.calls.Load())
	}
}

func TestClientErrorsAllowEverything(t *testing.T) {
	for _, code := range []int{400, 404, 410} {
		f := &fakeFetcher{results: []func() (*fetch.RobotsResult, error){status(code, "<html>not found</html>", 0)}}
		c := NewChecker(redisClient(t), f, Options{})
		if err := c.Allow(context.Background(), site, "http://robots.test:8080/anything/"); err != nil {
			t.Errorf("HTTP %d: %v, want allowed (RFC 9309 unavailable)", code, err)
		}
	}
}

// A robots.txt answered with 401 or 403 is never cached as allow-all
// (stricter than RFC 9309, D-53). With the site-wide stop the fetcher stops
// the site instead; without it, nothing is fetched for a short time.
func TestRobotsRefusedIsNotAllowAll(t *testing.T) {
	for _, code := range []int{401, 403} {
		f := &fakeFetcher{results: []func() (*fetch.RobotsResult, error){status(code, "<html>forbidden</html>", 0)}}
		rdb := redisClient(t)
		c := NewChecker(rdb, f, Options{UnavailableTTL: time.Minute})
		err := c.Allow(context.Background(), site, "http://robots.test:8080/anything/")
		var unavailable *fetch.UnavailableError
		if !errors.As(err, &unavailable) {
			t.Errorf("HTTP %d: Allow() = %v, want UnavailableError (nothing fetched)", code, err)
		}
		raw, err := rdb.Get(context.Background(), CacheKey(site)).Result()
		if err != nil || strings.Contains(raw, string(stateAllowAll)) {
			t.Errorf("HTTP %d: cached %q (%v), want not allow-all", code, raw, err)
		}
	}
}

// A stopped site (the fetcher refused robots.txt, or its response stopped
// the site) caches nothing: after a resume robots.txt is fetched again.
func TestStoppedSiteCachesNothing(t *testing.T) {
	stoppedErr := &fetch.Error{Kind: fetch.KindStopped, Retryable: true, Err: fetch.ErrSiteStopped}
	f := &fakeFetcher{results: []func() (*fetch.RobotsResult, error){failure(stoppedErr), status(200, "User-agent: *\nDisallow:\n", 0)}}
	rdb := redisClient(t)
	c := NewChecker(rdb, f, Options{})
	err := c.Allow(context.Background(), site, "http://robots.test:8080/page/")
	if !errors.Is(err, fetch.ErrSiteStopped) {
		t.Fatalf("Allow() = %v, want ErrSiteStopped", err)
	}
	if n := rdb.Exists(context.Background(), CacheKey(site)).Val(); n != 0 {
		t.Error("a stopped site's robots.txt result was cached")
	}
	if err := c.Allow(context.Background(), site, "http://robots.test:8080/page/"); err != nil {
		t.Errorf("after the stop: %v", err)
	}
	if n := f.calls.Load(); n != 2 {
		t.Errorf("robots.txt fetched %d times, want 2", n)
	}
}

func TestUnreachableRobotsBlocksTemporarily(t *testing.T) {
	tests := map[string]struct {
		result   func() (*fetch.RobotsResult, error)
		minAfter time.Duration
	}{
		"HTTP 503":              {status(503, "", 0), 400 * time.Millisecond},
		"HTTP 500":              {status(500, "", 0), 400 * time.Millisecond},
		"HTTP 429":              {status(429, "", 0), 400 * time.Millisecond},
		"Retry-After longer":    {status(503, "", 2*time.Second), 1900 * time.Millisecond},
		"network error":         {failure(&fetch.Error{Kind: fetch.KindNetwork, Retryable: true, Err: errors.New("connection refused")}), 400 * time.Millisecond},
		"timeout":               {failure(&fetch.Error{Kind: fetch.KindTimeout, Retryable: true, Err: context.DeadlineExceeded}), 400 * time.Millisecond},
		"redirect off the site": {failure(&fetch.Error{Kind: fetch.KindRefused, Err: fetch.ErrRedirectNotAllowed}), 400 * time.Millisecond},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			f := &fakeFetcher{results: []func() (*fetch.RobotsResult, error){tt.result}}
			c := NewChecker(redisClient(t), f, Options{UnavailableTTL: 500 * time.Millisecond})
			err := c.Allow(context.Background(), site, "http://robots.test:8080/page/")
			var unavailable *fetch.UnavailableError
			if !errors.As(err, &unavailable) {
				t.Fatalf("Allow() = %v, want UnavailableError (not fetched, retried later)", err)
			}
			if errors.Is(err, fetch.ErrDisallowed) {
				t.Error("unavailable robots.txt was reported as an explicit Disallow")
			}
			if unavailable.After < tt.minAfter {
				t.Errorf("After = %v, want at least %v", unavailable.After, tt.minAfter)
			}
			// Cached: a second check does not fetch again.
			_ = c.Allow(context.Background(), site, "http://robots.test:8080/other/")
			if n := f.calls.Load(); n != 1 {
				t.Errorf("robots.txt fetched %d times, want 1", n)
			}
		})
	}
}

func TestUnavailableRecoversAfterItsTTL(t *testing.T) {
	f := &fakeFetcher{results: []func() (*fetch.RobotsResult, error){status(503, "", 0), status(200, disallowPrivate, 0)}}
	c := NewChecker(redisClient(t), f, Options{UnavailableTTL: 300 * time.Millisecond})
	ctx := context.Background()
	var unavailable *fetch.UnavailableError
	if err := c.Allow(ctx, site, "http://robots.test:8080/page/"); !errors.As(err, &unavailable) {
		t.Fatalf("first check = %v", err)
	}
	time.Sleep(unavailable.After + 50*time.Millisecond)
	if err := c.Allow(ctx, site, "http://robots.test:8080/page/"); err != nil {
		t.Errorf("after the TTL: %v, want allowed", err)
	}
	if err := c.Allow(ctx, site, "http://robots.test:8080/private/x"); !errors.Is(err, fetch.ErrDisallowed) {
		t.Errorf("after the TTL: %v, want the new rules applied", err)
	}
	if n := f.calls.Load(); n != 2 {
		t.Errorf("fetches = %d, want 2", n)
	}
}

func TestOwnRateLimitIsNotCached(t *testing.T) {
	busy := &fetch.Error{Kind: fetch.KindRateLimited, Retryable: true, RetryAfter: time.Second,
		Err: &ratelimit.BusyError{Host: site.Host, Wait: time.Second}}
	f := &fakeFetcher{results: []func() (*fetch.RobotsResult, error){failure(busy), status(200, "", 0)}}
	c := NewChecker(redisClient(t), f, Options{})
	err := c.Allow(context.Background(), site, "http://robots.test:8080/page/")
	var be *ratelimit.BusyError
	if !errors.As(err, &be) {
		t.Fatalf("Allow() = %v, want the limiter's BusyError passed through", err)
	}
	if err := c.Allow(context.Background(), site, "http://robots.test:8080/page/"); err != nil {
		t.Errorf("second check = %v, want allowed after fetching again", err)
	}
	if n := f.calls.Load(); n != 2 {
		t.Errorf("fetches = %d, want 2 (a busy limiter says nothing about the site)", n)
	}
}

// TestSimultaneousMissesFetchOnce: many workers checking a site with no
// cached robots.txt at the same time send a single request (D-46).
func TestSimultaneousMissesFetchOnce(t *testing.T) {
	rdb := redisClient(t)
	f := &fakeFetcher{results: []func() (*fetch.RobotsResult, error){status(200, disallowPrivate, 0)}, delay: 300 * time.Millisecond}
	var wg sync.WaitGroup
	results := make([]error, 20)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Each goroutine has its own checker, like separate worker containers.
			c := NewChecker(rdb, f, Options{Poll: 20 * time.Millisecond})
			path := "/public/"
			if i%2 == 1 {
				path = "/private/"
			}
			results[i] = c.Allow(context.Background(), site, "http://robots.test:8080"+path+"x")
		}()
	}
	wg.Wait()
	if n := f.calls.Load(); n != 1 {
		t.Errorf("robots.txt fetched %d times by 20 simultaneous checks, want 1", n)
	}
	for i, err := range results {
		if i%2 == 0 && err != nil {
			t.Errorf("check %d (public): %v", i, err)
		}
		if i%2 == 1 && !errors.Is(err, fetch.ErrDisallowed) {
			t.Errorf("check %d (private): %v, want ErrDisallowed", i, err)
		}
	}
}

func TestAbandonedLockIsTakenOver(t *testing.T) {
	rdb := redisClient(t)
	// A worker took the lock and crashed before writing the cache.
	if err := rdb.Set(context.Background(), lockPrefix+origin(site), "crashed-worker", 300*time.Millisecond).Err(); err != nil {
		t.Fatal(err)
	}
	f := &fakeFetcher{results: []func() (*fetch.RobotsResult, error){status(200, "", 0)}}
	c := NewChecker(rdb, f, Options{Poll: 20 * time.Millisecond})
	start := time.Now()
	if err := c.Allow(context.Background(), site, "http://robots.test:8080/page/"); err != nil {
		t.Fatalf("Allow() = %v", err)
	}
	if took := time.Since(start); took < 250*time.Millisecond {
		t.Errorf("did not wait for the other worker's lock (%v)", took)
	}
	if n := f.calls.Load(); n != 1 {
		t.Errorf("fetches = %d, want 1", n)
	}
	if n, _ := rdb.Exists(context.Background(), lockPrefix+origin(site)).Result(); n != 0 {
		t.Error("lock not released after the fetch")
	}
}

func TestWaitingForAnotherWorkerIsBounded(t *testing.T) {
	rdb := redisClient(t)
	if err := rdb.Set(context.Background(), lockPrefix+origin(site), "slow-worker", time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	f := &fakeFetcher{results: []func() (*fetch.RobotsResult, error){status(200, "", 0)}}
	c := NewChecker(rdb, f, Options{MaxWait: 200 * time.Millisecond, Poll: 20 * time.Millisecond})
	var unavailable *fetch.UnavailableError
	if err := c.Allow(context.Background(), site, "http://robots.test:8080/page/"); !errors.As(err, &unavailable) {
		t.Errorf("Allow() = %v, want UnavailableError (retry later)", err)
	}
	if f.calls.Load() != 0 {
		t.Error("fetched while another worker held the lock")
	}
}

func TestSitesAreCachedSeparately(t *testing.T) {
	rdb := redisClient(t)
	strict := &fakeFetcher{results: []func() (*fetch.RobotsResult, error){status(200, "User-agent: *\nDisallow: /\n", 0)}}
	other := site
	other.Host = "open.test:8080"
	if err := NewChecker(rdb, strict, Options{}).Allow(context.Background(), site, "http://robots.test:8080/x"); !errors.Is(err, fetch.ErrDisallowed) {
		t.Fatalf("strict site: %v", err)
	}
	open := &fakeFetcher{results: []func() (*fetch.RobotsResult, error){status(404, "", 0)}}
	if err := NewChecker(rdb, open, Options{}).Allow(context.Background(), other, "http://open.test:8080/x"); err != nil {
		t.Errorf("open site: %v", err)
	}
}

func TestRedisFailureBlocksFetching(t *testing.T) {
	dead := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", DialTimeout: 100 * time.Millisecond, MaxRetries: -1})
	t.Cleanup(func() { _ = dead.Close() })
	f := &fakeFetcher{results: []func() (*fetch.RobotsResult, error){status(200, "", 0)}}
	err := NewChecker(dead, f, Options{}).Allow(context.Background(), site, "http://robots.test:8080/x")
	if err == nil {
		t.Fatal("Allow() succeeded without the cache")
	}
	if errors.Is(err, fetch.ErrDisallowed) {
		t.Error("a Redis failure was reported as a Disallow")
	}
}

// TestLockWinnerRechecksTheCache: a worker that missed the cache but takes
// the lock after another worker stored the result and released it must not
// fetch robots.txt again.
func TestLockWinnerRechecksTheCache(t *testing.T) {
	rdb := redisClient(t)
	f := &fakeFetcher{results: []func() (*fetch.RobotsResult, error){status(200, disallowPrivate, 0)}}
	other := NewChecker(rdb, f, Options{})
	c := NewChecker(rdb, f, Options{})
	// Between our cache miss and our lock attempt, another worker fetches,
	// caches the result and releases the lock.
	c.afterMiss = func() {
		if err := other.Allow(context.Background(), site, "http://robots.test:8080/x"); err != nil {
			t.Error(err)
		}
	}
	if err := c.Allow(context.Background(), site, "http://robots.test:8080/private/y"); !errors.Is(err, fetch.ErrDisallowed) {
		t.Errorf("Allow() = %v, want the other worker's rules applied", err)
	}
	if n := f.calls.Load(); n != 1 {
		t.Errorf("robots.txt fetched %d times, want 1", n)
	}
}

// TestRequiredRobotsTxtFailsClosed (D-60, D-79): for a site that requires a
// valid robots.txt, an HTML page served for /robots.txt (as gov.tools does)
// or a 404 refuses every page with ErrRobotsInvalid, kept only for the short
// TTL; a valid plain-text file is enforced as usual; a site without the
// requirement keeps RFC 9309's allow-all on 404.
func TestRequiredRobotsTxtFailsClosed(t *testing.T) {
	ctx := context.Background()
	strict := site
	strict.RequireRobotsTxt = true
	html := func() (*fetch.RobotsResult, error) {
		return &fetch.RobotsResult{URL: "http://robots.test:8080/robots.txt", StatusCode: 200, ContentType: "text/html",
			Body: []byte("<!DOCTYPE html><html><body>Page not found</body></html>")}, nil
	}
	plain := func() (*fetch.RobotsResult, error) {
		return &fetch.RobotsResult{URL: "http://robots.test:8080/robots.txt", StatusCode: 200, ContentType: "text/plain",
			Body: []byte(disallowPrivate)}, nil
	}
	for name, result := range map[string]func() (*fetch.RobotsResult, error){"HTML": html, "404": status(404, "", 0)} {
		rdb := redisClient(t)
		f := &fakeFetcher{results: []func() (*fetch.RobotsResult, error){result, plain}}
		c := NewChecker(rdb, f, Options{UnavailableTTL: 200 * time.Millisecond})
		if err := c.Allow(ctx, strict, "http://robots.test:8080/public/1/"); !errors.Is(err, fetch.ErrRobotsInvalid) {
			t.Fatalf("%s: Allow() = %v, want ErrRobotsInvalid", name, err)
		}
		if err := c.Allow(ctx, strict, "http://robots.test:8080/public/2/"); !errors.Is(err, fetch.ErrRobotsInvalid) {
			t.Errorf("%s: cached result: %v, want ErrRobotsInvalid", name, err)
		}
		if n := f.calls.Load(); n != 1 {
			t.Errorf("%s: robots.txt fetched %d times, want 1 (cached)", name, n)
		}
		if ttl := rdb.PTTL(ctx, CacheKey(strict)).Val(); ttl <= 0 || ttl > 200*time.Millisecond {
			t.Errorf("%s: cache TTL %v, want the short unavailable TTL", name, ttl)
		}
		time.Sleep(250 * time.Millisecond)
		if err := c.Allow(ctx, strict, "http://robots.test:8080/public/3/"); err != nil {
			t.Errorf("%s: after a valid robots.txt: %v", name, err)
		}
		if err := c.Allow(ctx, strict, "http://robots.test:8080/private/3/"); !errors.Is(err, fetch.ErrDisallowed) {
			t.Errorf("%s: valid robots.txt not enforced: %v", name, err)
		}
	}
	// Without the requirement, a 404 still allows everything (RFC 9309).
	f := &fakeFetcher{results: []func() (*fetch.RobotsResult, error){status(404, "", 0)}}
	if err := NewChecker(redisClient(t), f, Options{}).Allow(ctx, site, "http://robots.test:8080/x/"); err != nil {
		t.Errorf("404 without the requirement: %v", err)
	}
}
