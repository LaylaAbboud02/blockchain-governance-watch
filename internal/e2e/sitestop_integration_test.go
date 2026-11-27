//go:build integration

package e2e

import (
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hibiken/asynq"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/robots"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/submit"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/testenv"
)

// Site-wide stops end to end (D-51 to D-53): several workers, the real
// fetcher, robots.txt checker, rate limiter, dispatcher and site stop,
// against local test servers only.

func (p *pipeline) testSite() sites.Site {
	p.t.Helper()
	s, ok := p.registry.Lookup(testSiteName)
	if !ok {
		p.t.Fatal("test site not registered")
	}
	return s
}

func (p *pipeline) waitForStop() store.SiteStop {
	p.t.Helper()
	var stop store.SiteStop
	waitFor(p.t, 10*time.Second, "the site to stop", func() bool {
		var ok bool
		var err error
		stop, ok, err = p.store.ActiveSiteStop(bgctx, testSiteName)
		return err == nil && ok
	})
	return stop
}

// waitForParked waits until no row is queued any more: every task of the
// stopped site has run and parked its row (or finished before the stop).
func (p *pipeline) waitForParked(crawlID int64) {
	p.t.Helper()
	waitFor(p.t, 15*time.Second, "every queued row to be parked", func() bool {
		return p.count(`SELECT count(*) FROM crawl_urls WHERE crawl_id = $1 AND state = 'queued'`, crawlID) == 0
	})
}

func (p *pipeline) resume(note string) {
	p.t.Helper()
	if err := p.stops.Resume(bgctx, p.testSite(), note); err != nil {
		p.t.Fatalf("Resume: %v", err)
	}
}

// noRetriesUsed checks that the stop archived nothing and left no task
// waiting for a retry.
func (p *pipeline) noRetriesUsed() {
	p.t.Helper()
	// After a Redis loss the queue may not be registered: then it holds nothing.
	missing := func(err error) bool {
		return errors.Is(err, asynq.ErrQueueNotFound) || strings.Contains(err.Error(), "does not exist")
	}
	archived, err := p.inspector.ListArchivedTasks(queue.Name)
	if err != nil && !missing(err) {
		p.t.Fatal(err)
	}
	retrying, err := p.inspector.ListRetryTasks(queue.Name)
	if err != nil && !missing(err) {
		p.t.Fatal(err)
	}
	if len(archived) != 0 || len(retrying) != 0 {
		p.t.Errorf("queue: %d archived, %d retrying; want none (a stop uses no retries)", len(archived), len(retrying))
	}
}

func (p *pipeline) hitsAfter(t time.Time) int {
	n := 0
	for _, h := range p.fixtures.allHits() {
		if h.After(t) {
			n++
		}
	}
	return n
}

func bipPaths(n int) []string {
	paths := make([]string, n)
	for i := range paths {
		paths[i] = "/" + strconv.Itoa(i+1) + "/"
	}
	return paths
}

// inFlightGrace is how long after a stop is committed a request authorized
// just before it may still reach the server (D-51: the stop is checked
// immediately before each request, but a request already past that check is
// not recalled). Local requests take well under this.
const inFlightGrace = 200 * time.Millisecond

// TestForbiddenPageStopsTheSite: one 403 stops the whole site for all four
// workers; every other URL waits (none fails, no retry is used, even with
// no retries left), and after a resume the crawl completes.
func TestForbiddenPageStopsTheSite(t *testing.T) {
	p := newPipeline(t, options{workers: 4, concurrency: 2, maxRetry: 0, dispatch: true, rate: 20 * time.Millisecond})
	paths := bipPaths(20)
	for i, path := range paths {
		p.fixtures.setPage(path, bipPage(i+1, "page"))
	}
	p.fixtures.setScript("/5/", reply{status: http.StatusForbidden})

	crawlID, ids := p.submit(paths...)
	stop := p.waitForStop()
	p.waitForParked(crawlID)

	if stop.Kind != store.StopForbidden || stop.URL != p.fixtures.url("/5/") || stop.StatusCode != 403 {
		t.Errorf("stop = %+v", stop)
	}
	if n := p.count(`SELECT count(*) FROM site_stops`); n != 1 {
		t.Errorf("%d stops recorded, want 1", n)
	}
	if n := p.count(`SELECT count(*) FROM crawl_urls WHERE state = 'failed'`); n != 0 {
		t.Errorf("%d failed URLs, want 0 (they wait instead)", n)
	}
	if cu := p.crawlURL(ids[4]); cu.State != store.StatePending {
		t.Errorf("the 403 URL is %s, want pending (waiting)", cu.State)
	}
	if n := p.hitsAfter(stop.StoppedAt.Add(inFlightGrace)); n != 0 {
		t.Errorf("%d requests reached the server after the stop was committed", n)
	}
	before := len(p.fixtures.allHits())
	time.Sleep(300 * time.Millisecond)
	if after := len(p.fixtures.allHits()); after != before {
		t.Errorf("%d requests while stopped", after-before)
	}
	p.noRetriesUsed()
	if sum, err := p.store.GetCrawlSummary(bgctx, crawlID); err != nil || sum.Status != "running" {
		t.Errorf("crawl status = %q, %v; want running while stopped", sum.Status, err)
	}

	robotsBefore := p.fixtures.hitCount("/robots.txt")
	p.resume("403 investigated")
	sum := p.waitForCrawl(crawlID)
	if sum.States[store.StateDone] != len(paths) {
		t.Errorf("states after resume = %v, want all %d done", sum.States, len(paths))
	}
	if h := p.fixtures.hitCount("/5/"); h != 2 {
		t.Errorf("/5/ fetched %d times, want 2 (the 403, then once after the resume)", h)
	}
	if p.fixtures.hitCount("/robots.txt") != robotsBefore+1 {
		t.Error("robots.txt was not fetched again after the resume")
	}
	p.noRetriesUsed()
}

// TestThrottlingStopsTheSite: two consecutive 429s stop the site.
func TestThrottlingStopsTheSite(t *testing.T) {
	p := newPipeline(t, options{workers: 4, concurrency: 2, maxRetry: 3, dispatch: true, rate: 20 * time.Millisecond})
	paths := bipPaths(8)
	for i, path := range paths {
		p.fixtures.setPage(path, bipPage(i+1, "page"))
		p.fixtures.setScript(path, reply{status: http.StatusTooManyRequests, retryAfter: "1"})
	}
	crawlID, _ := p.submit(paths...)
	stop := p.waitForStop()
	p.waitForParked(crawlID)

	if stop.Kind != store.StopThrottled || stop.StatusCode != 429 {
		t.Errorf("stop = %+v", stop)
	}
	if n := p.hitsAfter(stop.StoppedAt.Add(inFlightGrace)); n != 0 {
		t.Errorf("%d requests after the stop was committed", n)
	}
	if n := p.count(`SELECT count(*) FROM crawl_urls WHERE state = 'failed'`); n != 0 {
		t.Errorf("%d failed URLs, want 0", n)
	}
	// Each 429 was answered once; nothing was retried while stopped.
	if total := len(p.fixtures.allHits()) - p.fixtures.hitCount("/robots.txt"); total > len(paths) {
		t.Errorf("%d page requests while throttled, want at most %d", total, len(paths))
	}
	p.noRetriesUsed()

	// The server recovers; otherwise it would throttle (and stop) again.
	for _, path := range paths {
		p.fixtures.setScript(path)
	}
	p.resume("throttling understood")
	sum := p.waitForCrawl(crawlID)
	if sum.States[store.StateDone] != len(paths) {
		t.Errorf("states after resume = %v", sum.States)
	}
}

// TestChallengeStopsTheSite: a bot challenge stops the site even when it is
// served with HTTP 200, and is never worked around (COMP-5).
func TestChallengeStopsTheSite(t *testing.T) {
	challenge, err := os.ReadFile("../sitestop/testdata/cf-interstitial.html")
	if err != nil {
		t.Fatal(err)
	}
	p := newPipeline(t, options{workers: 2, dispatch: true, rate: 20 * time.Millisecond})
	paths := bipPaths(4)
	for i, path := range paths {
		p.fixtures.setPage(path, bipPage(i+1, "page"))
	}
	p.fixtures.setScript("/2/", reply{status: http.StatusOK, body: string(challenge)})
	p.fixtures.setScript("/3/", reply{status: http.StatusForbidden, header: http.Header{"Cf-Mitigated": {"challenge"}}})

	crawlID, _ := p.submit(paths...)
	stop := p.waitForStop()
	p.waitForParked(crawlID)
	if stop.Kind != store.StopChallenge {
		t.Errorf("stop = %+v, want a challenge stop", stop)
	}
	if n := p.count(`SELECT count(*) FROM document_versions WHERE title LIKE 'Just a moment%'`); n != 0 {
		t.Error("the challenge page was stored as a document")
	}
	if n := p.count(`SELECT count(*) FROM crawl_urls WHERE state = 'failed'`); n != 0 {
		t.Errorf("%d failed URLs, want 0", n)
	}
}

// TestRobotsForbiddenStopsTheSite: a 403 on robots.txt stops the site
// instead of being cached as "allow everything"; no page is fetched. After
// the resume robots.txt is fetched again before any page (D-53).
func TestRobotsForbiddenStopsTheSite(t *testing.T) {
	p := newPipeline(t, options{workers: 2, concurrency: 2, dispatch: true})
	paths := bipPaths(3)
	for i, path := range paths {
		p.fixtures.setPage(path, bipPage(i+1, "page"))
	}
	p.fixtures.setScript("/robots.txt", reply{status: http.StatusForbidden})

	crawlID, _ := p.submit(paths...)
	stop := p.waitForStop()
	p.waitForParked(crawlID)
	if stop.Kind != store.StopForbidden || stop.URL != p.fixtures.url("/robots.txt") {
		t.Errorf("stop = %+v, want the robots.txt 403", stop)
	}
	for _, path := range paths {
		if h := p.fixtures.hitCount(path); h != 0 {
			t.Errorf("%s fetched %d times while robots.txt was refused", path, h)
		}
	}
	if n := p.rdb.Exists(bgctx, robots.CacheKey(p.testSite())).Val(); n != 0 {
		t.Error("the refused robots.txt was cached")
	}
	if h := p.fixtures.hitCount("/robots.txt"); h != 1 {
		t.Errorf("robots.txt fetched %d times, want 1", h)
	}

	p.resume("robots.txt access restored")
	sum := p.waitForCrawl(crawlID)
	if sum.States[store.StateDone] != len(paths) {
		t.Errorf("states after resume = %v", sum.States)
	}
	if h := p.fixtures.hitCount("/robots.txt"); h != 2 {
		t.Errorf("robots.txt fetched %d times, want 2 (again after the resume)", h)
	}
}

// TestLongRetryAfterStopsTheSite: a Retry-After longer than the crawler
// waits stops the site; the URL waits instead of failing (D-51, D-52).
func TestLongRetryAfterStopsTheSite(t *testing.T) {
	p := newPipeline(t, options{workers: 1, maxRetry: 3, dispatch: true})
	p.fixtures.setPage("/1/", bipPage(1, "one"))
	p.fixtures.setScript("/1/", reply{status: http.StatusTooManyRequests, retryAfter: "25200"})
	crawlID, ids := p.submit("/1/")
	stop := p.waitForStop()
	p.waitForParked(crawlID)
	if stop.Kind != store.StopRetryAfter {
		t.Errorf("stop = %+v", stop)
	}
	if cu := p.crawlURL(ids[0]); cu.State != store.StatePending {
		t.Errorf("row = %+v, want pending", cu)
	}
	p.noRetriesUsed()
}

// TestManualStopAndSubmission: a person can stop a site; new crawls are
// refused until it is resumed.
func TestManualStopAndSubmission(t *testing.T) {
	p := newPipeline(t, options{workers: 1, dispatch: true})
	p.fixtures.setPage("/1/", bipPage(1, "one"))
	if _, _, err := p.stops.Stop(bgctx, testSiteName, "complaint from the site owner"); err != nil {
		t.Fatal(err)
	}
	_, _, _, _, err := submit.Crawl(bgctx, p.store, p.registry, []string{p.fixtures.url("/1/")}, submit.Defaults())
	if !errors.Is(err, submit.ErrSiteStopped) {
		t.Fatalf("submitting to a stopped site: %v, want ErrSiteStopped", err)
	}
	p.resume("complaint resolved")
	crawlID, _ := p.submit("/1/")
	p.waitForCrawl(crawlID)
}

// --- Races between a stop, the queue and the dispatcher (rounds by hand) ---

// TestResumeWhileOldTaskIsCompleting: a worker parked a row but its task is
// not yet removed from the queue when the site is resumed. The dispatcher's
// enqueue then conflicts with the old task ID; the row stays queued, and
// once the old task is gone it is enqueued again. No work is lost.
func TestResumeWhileOldTaskIsCompleting(t *testing.T) {
	p := newPipeline(t, options{maxRetry: 2, staleAfter: time.Minute})
	p.fixtures.setPage("/1/", bipPage(1, "one"))
	crawlID, ids := p.submit("/1/")
	if s := p.runOnce(); s.Enqueued != 1 {
		t.Fatalf("round = %+v", s)
	}

	// A worker saw the stop and parked the row; its task still exists.
	if _, _, err := p.stops.Stop(bgctx, testSiteName, "test"); err != nil {
		t.Fatal(err)
	}
	if ok, err := p.store.ParkCrawlURL(bgctx, ids[0]); err != nil || !ok {
		t.Fatalf("ParkCrawlURL = %v, %v", ok, err)
	}
	if s := p.runOnce(); s.Claimed != 0 {
		t.Errorf("claimed a stopped site's row: %+v", s)
	}

	// Resumed in that window: the claim conflicts with the old task ID.
	p.resume("resumed quickly")
	if s := p.runOnce(); s.Claimed != 1 || s.Enqueued != 0 || s.Refreshed != 1 {
		t.Errorf("round after resume = %+v, want the conflict resolved as runnable", s)
	}
	if cu := p.crawlURL(ids[0]); cu.State != store.StateQueued {
		t.Errorf("row = %s, want queued", cu.State)
	}

	// The old task now completes (its handler returned nil) and is removed.
	if err := p.inspector.DeleteTask(queue.Name, queue.TaskID(ids[0])); err != nil {
		t.Fatal(err)
	}
	p.ageQueued()
	if s := p.runOnce(); s.Reenqueued != 1 {
		t.Errorf("round = %+v, want the row enqueued again", s)
	}
	info, err := p.taskInfo(ids[0])
	if err != nil || info.Retried != 0 {
		t.Fatalf("new task = %+v, %v; want a fresh task", info, err)
	}
	p.startWorker(p.handler)
	waitFor(t, 10*time.Second, "the row to finish", func() bool { return p.crawlURL(ids[0]).State == store.StateDone })
	if s := p.runOnce(); s.Finished != 1 {
		t.Errorf("crawl %d not finished: %+v", crawlID, s)
	}
	if h := p.fixtures.hitCount("/1/"); h != 1 {
		t.Errorf("fetched %d times, want 1", h)
	}
}

// TestLeftoverTaskNeverFetchesAParkedRow: if the old task does run after
// the resume but before the dispatcher claims the row, it finds a pending
// row and does nothing; the dispatcher's own task fetches it once.
func TestLeftoverTaskNeverFetchesAParkedRow(t *testing.T) {
	p := newPipeline(t, options{maxRetry: 2, staleAfter: time.Minute})
	p.fixtures.setPage("/1/", bipPage(1, "one"))
	_, ids := p.submit("/1/")
	p.runOnce()
	if _, _, err := p.stops.Stop(bgctx, testSiteName, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.store.ParkCrawlURL(bgctx, ids[0]); err != nil {
		t.Fatal(err)
	}
	p.resume("resumed")
	p.startWorker(p.handler) // runs the leftover task: the row is pending
	waitFor(t, 10*time.Second, "the leftover task to run", func() bool {
		_, err := p.taskInfo(ids[0])
		return errors.Is(err, asynq.ErrTaskNotFound)
	})
	if h := p.fixtures.hitCount("/1/"); h != 0 {
		t.Fatalf("the leftover task fetched a parked row %d times", h)
	}
	if cu := p.crawlURL(ids[0]); cu.State != store.StatePending {
		t.Fatalf("row = %s, want pending", cu.State)
	}
	if s := p.runOnce(); s.Claimed != 1 || s.Enqueued != 1 {
		t.Errorf("round = %+v", s)
	}
	waitFor(t, 10*time.Second, "the row to finish", func() bool { return p.crawlURL(ids[0]).State == store.StateDone })
	if h := p.fixtures.hitCount("/1/"); h != 1 {
		t.Errorf("fetched %d times, want 1", h)
	}
}

// TestTaskLossDuringAStop: Redis loses every task while the site is
// stopped. Reconciliation re-creates the tasks of queued rows, they park
// without a request, and the crawl completes after the resume.
func TestTaskLossDuringAStop(t *testing.T) {
	p := newPipeline(t, options{maxRetry: 0, staleAfter: time.Minute})
	paths := bipPaths(3)
	for i, path := range paths {
		p.fixtures.setPage(path, bipPage(i+1, "x"))
	}
	crawlID, _ := p.submit(paths...)
	if s := p.runOnce(); s.Enqueued != 3 {
		t.Fatalf("round = %+v", s)
	}
	if _, _, err := p.stops.Stop(bgctx, testSiteName, "test"); err != nil {
		t.Fatal(err)
	}
	testenv.ResetRedis(t) // the queue loses every task (test DB 15 only)
	p.ageQueued()
	if s := p.runOnce(); s.Reenqueued != 3 || s.Claimed != 0 {
		t.Errorf("round = %+v, want 3 re-enqueued and none claimed", s)
	}
	p.startWorker(p.handler)
	p.waitForParked(crawlID)
	if n := len(p.fixtures.allHits()); n != 0 {
		t.Errorf("%d requests while stopped", n)
	}
	if s := p.runOnce(); s.Claimed != 0 {
		t.Errorf("claimed while stopped: %+v", s)
	}
	p.noRetriesUsed()

	p.resume("resumed")
	waitFor(t, 15*time.Second, "the crawl to finish", func() bool {
		p.runOnce()
		sum, err := p.store.GetCrawlSummary(bgctx, crawlID)
		return err == nil && sum.Status == "finished"
	})
	if n := p.count(`SELECT count(*) FROM crawl_urls WHERE state = 'done'`); n != 3 {
		t.Errorf("%d rows done, want 3", n)
	}
}

// TestRetryWaitingAcrossAStop: a task waiting for its Retry-After when the
// site is stopped and resumed still never runs early; one that comes due
// while the site is stopped waits without using its retries.
func TestRetryWaitingAcrossAStop(t *testing.T) {
	t.Run("resumed before the retry is due", func(t *testing.T) {
		p := newPipeline(t, options{workers: 1, maxRetry: 2, dispatch: true})
		p.fixtures.setPage("/1/", bipPage(1, "one"))
		p.fixtures.setScript("/1/", reply{status: http.StatusTooManyRequests, retryAfter: "1"})
		crawlID, ids := p.submit("/1/")
		p.waitForTaskState(ids[0], asynq.TaskStateRetry)
		if _, _, err := p.stops.Stop(bgctx, testSiteName, "test"); err != nil {
			t.Fatal(err)
		}
		p.resume("resumed")
		p.waitForCrawl(crawlID)
		hits := p.fixtures.hitTimes("/1/")
		if len(hits) != 2 || hits[1].Sub(hits[0]) < 950*time.Millisecond {
			t.Errorf("hits %v, want 2, at least 1s apart (Retry-After honored)", hits)
		}
	})
	t.Run("due while stopped", func(t *testing.T) {
		p := newPipeline(t, options{workers: 1, maxRetry: 1, dispatch: true})
		p.fixtures.setPage("/1/", bipPage(1, "one"))
		p.fixtures.setScript("/1/", reply{status: http.StatusTooManyRequests, retryAfter: "1"})
		crawlID, ids := p.submit("/1/")
		p.waitForTaskState(ids[0], asynq.TaskStateRetry)
		if _, _, err := p.stops.Stop(bgctx, testSiteName, "test"); err != nil {
			t.Fatal(err)
		}
		// The retry comes due, runs its last attempt while stopped, and parks.
		waitFor(t, 10*time.Second, "the retry to run and park", func() bool {
			_, err := p.taskInfo(ids[0])
			return errors.Is(err, asynq.ErrTaskNotFound) && p.crawlURL(ids[0]).State == store.StatePending
		})
		if h := p.fixtures.hitCount("/1/"); h != 1 {
			t.Errorf("fetched %d times while stopped, want only the first 429", h)
		}
		p.noRetriesUsed()
		p.resume("resumed")
		p.waitForCrawl(crawlID)
		if cu := p.crawlURL(ids[0]); cu.State != store.StateDone {
			t.Errorf("row = %+v, want done after the resume", cu)
		}
	})
}
