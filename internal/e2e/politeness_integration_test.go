//go:build integration

package e2e

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hibiken/asynq"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ratelimit"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

// TestRobotsDisallowIsEnforced: disallowed URLs, including redirect targets,
// are never requested; robots.txt is fetched once for all workers (D-45, D-46).
func TestRobotsDisallowIsEnforced(t *testing.T) {
	p := newPipeline(t, options{workers: 3, maxRetry: 3, dispatch: true})
	p.fixtures.setPage("/robots.txt", []byte("User-agent: *\nDisallow: /private/\n"))
	p.fixtures.setPage("/1/", bipPage(1, "public"))
	p.fixtures.setPage("/private/2/", bipPage(2, "secret"))
	p.fixtures.setRedirect("/3/", "/private/3/")
	p.fixtures.setPage("/private/3/", bipPage(3, "secret"))

	crawlID, ids := p.crawl(p.fixtures, 10, 0, "/1/", "/private/2/", "/3/")
	p.waitForCrawl(crawlID)

	if cu := p.crawlURL(ids[0]); cu.State != store.StateDone {
		t.Errorf("/1/: %+v, want done", cu)
	}
	for i, path := range []string{"/private/2/", "/3/"} {
		cu := p.crawlURL(ids[i+1])
		if cu.State != store.StateFailed || !strings.Contains(cu.LastError, "disallowed by robots.txt") {
			t.Errorf("%s: %+v, want failed: disallowed by robots.txt", path, cu)
		}
		// An explicit Disallow is permanent: archived without retries.
		if info := p.waitForTaskState(ids[i+1], asynq.TaskStateArchived); info.Retried != 0 {
			t.Errorf("%s: retried %d times", path, info.Retried)
		}
	}
	for path, want := range map[string]int{"/robots.txt": 1, "/1/": 1, "/private/2/": 0, "/3/": 1, "/private/3/": 0} {
		if n := p.fixtures.hitCount(path); n != want {
			t.Errorf("%s requested %d times, want %d", path, n, want)
		}
	}
	if n := p.count(`SELECT count(*) FROM fetches`); n != 1 {
		t.Errorf("fetches = %d, want 1 (nothing stored for disallowed URLs)", n)
	}
}

// TestUnavailableRobotsDelaysPagesThenRecovers: while robots.txt answers 503
// no page is requested; after its Retry-After, robots.txt is fetched again
// and the pages are crawled (D-45).
func TestUnavailableRobotsDelaysPagesThenRecovers(t *testing.T) {
	p := newPipeline(t, options{workers: 2, maxRetry: 3, dispatch: true})
	p.fixtures.setScript("/robots.txt", reply{status: 503, retryAfter: "1"})
	p.fixtures.setPage("/robots.txt", []byte("User-agent: *\nAllow: /\n"))
	p.fixtures.setPage("/1/", bipPage(1, "one"))
	p.fixtures.setPage("/2/", bipPage(2, "two"))

	crawlID, ids := p.crawl(p.fixtures, 10, 0, "/1/", "/2/")
	p.waitForCrawl(crawlID)
	for _, id := range ids {
		if cu := p.crawlURL(id); cu.State != store.StateDone {
			t.Errorf("crawl URL %d: %+v, want done after robots.txt recovered", id, cu)
		}
	}
	robots := p.fixtures.hitTimes("/robots.txt")
	if len(robots) != 2 {
		t.Fatalf("robots.txt requested %d times, want 2 (503, then 200)", len(robots))
	}
	if gap := robots[1].Sub(robots[0]); gap < time.Second {
		t.Errorf("robots.txt re-requested after %v, before its Retry-After of 1s", gap)
	}
	for _, path := range []string{"/1/", "/2/"} {
		hits := p.fixtures.hitTimes(path)
		if len(hits) != 1 || hits[0].Before(robots[1]) {
			t.Errorf("%s requested at %v, want once and only after robots.txt became available (%v)", path, hits, robots[1])
		}
	}
}

// TestUnavailableRobotsExhaustsRetries: a robots.txt that never becomes
// available blocks the site; each URL fails only after its last attempt.
func TestUnavailableRobotsExhaustsRetries(t *testing.T) {
	// The retry machinery itself (D-37, D-39), without the site-wide stop, which
	// would stop the site after two consecutive throttling responses (see sitestop_integration_test.go).
	p := newPipeline(t, options{workers: 2, maxRetry: 2, dispatch: true, noStop: true})
	var always []reply
	for range 50 {
		always = append(always, reply{status: 500})
	}
	p.fixtures.setScript("/robots.txt", always...)
	p.fixtures.setPage("/1/", bipPage(1, "never fetched"))

	crawlID, ids := p.crawl(p.fixtures, 10, 0, "/1/")
	p.waitForCrawl(crawlID)
	cu := p.crawlURL(ids[0])
	if cu.State != store.StateFailed || !strings.HasPrefix(cu.LastError, "gave up after 3 attempts") ||
		!strings.Contains(cu.LastError, "robots.txt unavailable") {
		t.Errorf("row = %+v", cu)
	}
	if info := p.waitForTaskState(ids[0], asynq.TaskStateArchived); info.Retried != 2 {
		t.Errorf("task retried %d times, want 2", info.Retried)
	}
	if n := p.fixtures.hitCount("/1/"); n != 0 {
		t.Errorf("page requested %d times while robots.txt was unavailable, want 0", n)
	}
	if n := p.count(`SELECT count(*) FROM fetches`); n != 0 {
		t.Errorf("fetches = %d, want 0", n)
	}
}

// TestRateLimitIsSharedByAllWorkers: four worker servers together send at
// most one request per interval to the host, robots.txt included (POL-2).
func TestRateLimitIsSharedByAllWorkers(t *testing.T) {
	checkSharedRateLimit(t, 0)
}

// TestRateLimitHoldsWhenARequestIsDelayedAfterItsSlot is the deterministic
// form of R-10: the first request (robots.txt) is held up for 60 ms between
// its rate-limit slot and its send (a slow site-stop authorization, like a
// cold or stalled PostgreSQL or Redis call). The next request must still
// not follow it closer than the interval; it is sent later instead.
func TestRateLimitHoldsWhenARequestIsDelayedAfterItsSlot(t *testing.T) {
	checkSharedRateLimit(t, 60*time.Millisecond)
}

// checkSharedRateLimit crawls 8 pages with four worker servers and checks the
// request spacing measured at the server. slowFirst delays the first request
// after its slot.
func checkSharedRateLimit(t *testing.T, slowFirst time.Duration) {
	const interval = 150 * time.Millisecond
	p := newPipeline(t, options{workers: 4, concurrency: 2, dispatch: true, rate: interval, slowFirstAuthorize: slowFirst})
	const pages = 8
	var paths []string
	for n := 1; n <= pages; n++ {
		path := "/" + strconv.Itoa(n) + "/"
		paths = append(paths, path)
		p.fixtures.setPage(path, bipPage(n, "x"))
	}

	crawlID, _ := p.crawl(p.fixtures, 100, 0, paths...)
	sum := p.waitForCrawl(crawlID)
	if sum.States[store.StateDone] != pages {
		t.Fatalf("states = %v", sum.States)
	}
	hits := p.fixtures.allHits()
	if len(hits) != pages+1 {
		t.Fatalf("server received %d requests, want %d pages + robots.txt", len(hits), pages)
	}
	// The k-th request never arrives before k intervals after the first
	// (a request may arrive a little late, never early).
	for k := 1; k < len(hits); k++ {
		if since := hits[k].Sub(hits[0]); since < time.Duration(k)*interval-20*time.Millisecond {
			t.Errorf("request %d arrived %v after the first, want at least %v", k, since, time.Duration(k)*interval)
		}
		// And no two requests reach the server closer together than the
		// interval minus the limiter's late tolerance (plus a little jitter).
		if gap := hits[k].Sub(hits[k-1]); gap < interval-ratelimit.LateTolerance-10*time.Millisecond {
			t.Errorf("requests %d and %d arrived %v apart, want at least %v", k-1, k, gap, interval-ratelimit.LateTolerance)
		}
	}
	if span := hits[len(hits)-1].Sub(hits[0]); span < time.Duration(pages)*interval-20*time.Millisecond {
		t.Errorf("%d requests spanned %v, want at least %v", len(hits), span, time.Duration(pages)*interval)
	}
	busy := 0
	for _, c := range p.processed {
		if c.Load() > 0 {
			busy++
		}
	}
	if busy < 2 {
		t.Errorf("tasks per worker server = %v; the test needs several workers competing for the host", counts(p))
	}
}
