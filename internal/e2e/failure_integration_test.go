//go:build integration

package e2e

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/testenv"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/worker"
)

// Failure scenarios FAIL-1 to FAIL-4 (Milestone 4, Checkpoint A), reproduced
// with the local test server's on-demand failures (internal/failsim, FAIL-5):
// page URLs such as "/1/?fail=503&times=1". They exercise the existing
// retry policy (D-39), task lifecycle (D-37) and Asynq's crash recovery, with
// the site-wide stop (D-51) active as in production: two consecutive 429 or
// 5xx responses stop the site, which is never resumed automatically, so the
// retry and dead-letter path for an always-failing URL is shown with a
// failure the stop does not count (a network timeout).

// helperWorkerEnv, when set to a fixture server URL, makes this test binary
// a worker process for TestFailWorkerKilledMidTask (see TestMain).
const helperWorkerEnv = "BGW_E2E_HELPER_WORKER_FIXTURE_URL"

// helperReady is the line the worker process prints once it is serving.
const helperReady = "worker-process-ready"

// deadLettered checks a crawl URL that used up its attempts: failed in
// PostgreSQL and archived in Asynq (the dead-letter queue) after exactly
// attempts runs, with the same last error in both, which names the cause.
func (p *pipeline) deadLettered(id int64, attempts int, cause string) {
	p.t.Helper()
	info := p.waitForTaskState(id, asynq.TaskStateArchived)
	cu := p.crawlURL(id)
	prefix := fmt.Sprintf("gave up after %d attempts: ", attempts)
	if cu.State != store.StateFailed || !strings.HasPrefix(cu.LastError, prefix) || !strings.Contains(cu.LastError, cause) {
		p.t.Errorf("crawl URL %d = %s %q, want failed with %q... naming %q", id, cu.State, cu.LastError, prefix, cause)
	}
	if info.Retried != attempts-1 || info.MaxRetry != attempts-1 {
		p.t.Errorf("archived task retried %d of %d times, want %d", info.Retried, info.MaxRetry, attempts-1)
	}
	if info.LastErr != cu.LastError {
		p.t.Errorf("archived task error %q differs from the row's %q", info.LastErr, cu.LastError)
	}
	if got, err := queue.ParseTask(asynq.NewTask(info.Type, info.Payload)); err != nil || got != id {
		p.t.Errorf("archived task payload = crawl URL %d (%v), want %d", got, err, id)
	}
}

// noStop checks that the site was never stopped.
func (p *pipeline) noStop() {
	p.t.Helper()
	if n := p.count(`SELECT count(*) FROM site_stops`); n != 0 {
		p.t.Errorf("%d site stops, want none", n)
	}
}

// gaps returns the time between consecutive requests.
func gaps(hits []time.Time) []time.Duration {
	var out []time.Duration
	for i := 1; i < len(hits); i++ {
		out = append(out, hits[i].Sub(hits[i-1]))
	}
	return out
}

// TestFailTimeoutThenSuccess (FAIL-2): a request that times out is retried
// with backoff and the next attempt succeeds. A timeout has no response, so
// nothing is stored for it and the site stop does not count it.
func TestFailTimeoutThenSuccess(t *testing.T) {
	p := newPipeline(t, options{workers: 2, maxRetry: 2, dispatch: true, fetchTimeout: 300 * time.Millisecond})
	p.fixtures.setPage("/1/", bipPage(1, "one"))

	crawlID, ids := p.submit("/1/?delay=1m&times=1")
	p.waitForCrawl(crawlID)

	if cu := p.crawlURL(ids[0]); cu.State != store.StateDone || cu.LastError != "" {
		t.Errorf("crawl URL = %s %q, want done with the timeout cleared", cu.State, cu.LastError)
	}
	if h := p.fixtures.hitCount("/1/"); h != 2 {
		t.Errorf("fetched %d times, want 2 (one timeout, one success)", h)
	}
	if n := p.count(`SELECT count(*) FROM fetches`); n != 1 {
		t.Errorf("fetches = %d, want 1 (the timeout stored nothing)", n)
	}
	if n := p.count(`SELECT count(*) FROM document_versions`); n != 1 {
		t.Errorf("versions = %d, want 1", n)
	}
	p.noStop()
}

// TestFailAlwaysTimingOutIsDeadLettered (FAIL-2, FAIL-4, POL-3): a URL that
// always times out is attempted exactly CRAWL_MAX_RETRY+1 times, with
// exponentially growing, jittered delays, then moves to the dead-letter
// queue with its URL, last error and attempt count, consistently in
// PostgreSQL and Asynq.
//
// The delays are real seconds because Asynq schedules retries in whole
// seconds (D-39): the n-th retry waits a random delay in [B·2ⁿ/2, B·2ⁿ]
// (equal jitter) and may become due up to 1 s early. With B = 2 s the third
// gap is at least 3 s, longer than the first can ever be (2.5 s), so the
// growth is shown whatever the jitter draws.
func TestFailAlwaysTimingOutIsDeadLettered(t *testing.T) {
	base := 2 * time.Second
	p := newPipeline(t, options{workers: 2, maxRetry: 3, dispatch: true,
		fetchTimeout: 100 * time.Millisecond, retryBase: base, retryMax: time.Minute})
	p.fixtures.setPage("/1/", bipPage(1, "never served in time"))

	crawlID, ids := p.submit("/1/?delay=1m")
	waitFor(t, 30*time.Second, "the crawl to finish", func() bool {
		sum, err := p.store.GetCrawlSummary(bgctx, crawlID)
		return err == nil && sum.Status == "finished"
	})
	p.deadLettered(ids[0], 4, "timeout")
	if !strings.Contains(p.crawlURL(ids[0]).LastError, p.fixtures.url("/1/?delay=1m")) {
		t.Errorf("last error %q does not name the URL", p.crawlURL(ids[0]).LastError)
	}

	hits := p.fixtures.hitTimes("/1/")
	if len(hits) != 4 {
		t.Fatalf("fetched %d times, want exactly 4 (MaxRetry 3 + 1)", len(hits))
	}
	for n, gap := range gaps(hits) {
		backoff := base << n
		lo := backoff/2 - time.Second                               // equal jitter, minus Asynq's whole-second schedule
		hi := backoff + 100*time.Millisecond + 500*time.Millisecond // plus the timeout and polling
		if gap < lo || gap > hi {
			t.Errorf("gap before retry %d = %v, want within [%v, %v]", n+1, gap, lo, hi)
		}
	}
	t.Logf("request gaps: %v", gaps(hits))

	// No response was ever received: nothing stored, nothing counted by the stop.
	if n := p.count(`SELECT count(*) FROM fetches`); n != 0 {
		t.Errorf("fetches = %d, want 0", n)
	}
	p.noStop()
	// Reconciliation agrees: the row is terminal, nothing is re-enqueued.
	p.ageQueued()
	if s := p.runOnce(); s.Reenqueued+s.FailedArchived+s.Refreshed != 0 {
		t.Errorf("reconciliation touched a dead-lettered row: %+v", s)
	}
}

// TestFailRetryAfterIsHonored (FAIL-3, POL-4): a single 429 or 503 with
// Retry-After, in seconds or as an HTTP date, is retried no earlier than the
// server asked, although the backoff alone would retry after about 20 ms.
// One throttling response followed by a success does not stop the site.
func TestFailRetryAfterIsHonored(t *testing.T) {
	p := newPipeline(t, options{workers: 2, maxRetry: 2, dispatch: true})
	p.fixtures.setPage("/1/", bipPage(1, "one"))
	p.fixtures.setPage("/2/", bipPage(2, "two"))

	// Seconds.
	crawlID, ids := p.submit("/1/?fail=429&retry_after=2&times=1")
	p.waitForCrawl(crawlID)
	hits := p.fixtures.hitTimes("/1/")
	if len(hits) != 2 {
		t.Fatalf("/1/ fetched %d times, want 2", len(hits))
	}
	if gap := hits[1].Sub(hits[0]); gap < 2*time.Second {
		t.Errorf("retried %v after 429 with Retry-After: 2, want at least 2s", gap)
	}
	if cu := p.crawlURL(ids[0]); cu.State != store.StateDone {
		t.Errorf("/1/ state = %s", cu.State)
	}

	// An HTTP date, after the success above (no two throttles in a row).
	notBefore := time.Now().Add(3 * time.Second).UTC().Truncate(time.Second)
	crawlID, ids = p.submit("/2/?fail=503&times=1&retry_after=" + url.QueryEscape(notBefore.Format(http.TimeFormat)))
	p.waitForCrawl(crawlID)
	hits = p.fixtures.hitTimes("/2/")
	if len(hits) != 2 {
		t.Fatalf("/2/ fetched %d times, want 2", len(hits))
	}
	if hits[1].Before(notBefore) {
		t.Errorf("retried at %v, before the Retry-After date %v", hits[1], notBefore)
	}
	if cu := p.crawlURL(ids[0]); cu.State != store.StateDone {
		t.Errorf("/2/ state = %s", cu.State)
	}
	p.noStop()
}

// TestFailRepeatedThrottlingStopsTheSite (FAIL-3, FAIL-4 with D-51): a URL
// that always answers 503 is retried once (after its Retry-After); the
// second consecutive 503 stops the whole site. The URL then waits as
// pending instead of going to the dead-letter queue, no retry is used, no
// further request is sent while the dispatcher keeps running, and the stop
// stays until a person resumes the site.
func TestFailRepeatedThrottlingStopsTheSite(t *testing.T) {
	p := newPipeline(t, options{workers: 2, maxRetry: 3, dispatch: true})
	p.fixtures.setPage("/1/", bipPage(1, "one"))

	crawlID, ids := p.submit("/1/?fail=503&retry_after=1")
	stop := p.waitForStop()
	p.waitForParked(crawlID)

	if stop.Kind != store.StopThrottled || stop.StatusCode != 503 {
		t.Errorf("stop = %+v, want throttled by 503", stop)
	}
	if h := p.fixtures.hitCount("/1/"); h != 2 {
		t.Errorf("fetched %d times, want 2 (the second consecutive 503 stops the site)", h)
	}
	if cu := p.crawlURL(ids[0]); cu.State != store.StatePending {
		t.Errorf("crawl URL = %s, want pending (waiting for a resume)", cu.State)
	}
	if _, err := p.taskInfo(ids[0]); !errors.Is(err, asynq.ErrTaskNotFound) {
		t.Errorf("task still exists (%v); a stopped URL's task completes", err)
	}
	p.noRetriesUsed()

	// Well past the Retry-After and any backoff: nothing is sent, nothing
	// fails, the crawl does not finish and the stop is not lifted.
	time.Sleep(2500 * time.Millisecond)
	if n := p.hitsAfter(stop.StoppedAt.Add(inFlightGrace)); n != 0 {
		t.Errorf("%d requests after the stop", n)
	}
	if active, ok, err := p.store.ActiveSiteStop(bgctx, testSiteName); err != nil || !ok || active.ID != stop.ID {
		t.Errorf("stop after waiting: %+v %v %v, want the same stop still active", active, ok, err)
	}
	sum, err := p.store.GetCrawlSummary(bgctx, crawlID)
	if err != nil || sum.Status == "finished" || sum.States[store.StateFailed] != 0 {
		t.Errorf("crawl = %+v (%v), want unfinished with no failed URL", sum, err)
	}
}

// TestFailWorkerShutdownMidTask (FAIL-1, graceful: docker stop): a worker
// stopped while its fetch is in flight returns the task to the queue after
// its shutdown timeout, without using a retry or writing anything; another
// worker completes it. Nothing is lost or duplicated.
func TestFailWorkerShutdownMidTask(t *testing.T) {
	p := newPipeline(t, options{maxRetry: 3, dispatch: true})
	p.fixtures.setPage("/1/", bipPage(1, "one"))
	first := p.startWorker(p.handler)

	crawlID, ids := p.submit("/1/?delay=1m&times=1")
	waitFor(t, 10*time.Second, "the first worker's request", func() bool { return p.fixtures.hitCount("/1/") == 1 })
	first.Shutdown() // waits ShutdownTimeout (2s), then requeues the active task

	info, err := p.taskInfo(ids[0])
	if err != nil || info.State != asynq.TaskStatePending || info.Retried != 0 {
		t.Fatalf("task after shutdown = %+v (%v), want pending with no retry used", info, err)
	}
	if cu := p.crawlURL(ids[0]); cu.State != store.StateQueued {
		t.Errorf("crawl URL = %s, want still queued", cu.State)
	}

	p.startWorker(p.handler)
	p.waitForCrawl(crawlID)
	p.exactlyOnce(ids[0], 2)
}

// exactlyOnce checks that an interrupted crawl URL was completed exactly
// once: done, one fetch, one page, one version, its task gone and nothing
// archived, after requests HTTP requests (at-least-once delivery).
func (p *pipeline) exactlyOnce(id int64, requests int) {
	p.t.Helper()
	if cu := p.crawlURL(id); cu.State != store.StateDone || cu.LastError != "" {
		p.t.Errorf("crawl URL = %s %q, want done", cu.State, cu.LastError)
	}
	if h := p.fixtures.hitCount("/1/"); h != requests {
		p.t.Errorf("fetched %d times, want %d", h, requests)
	}
	for _, q := range []string{`SELECT count(*) FROM fetches`, `SELECT count(*) FROM pages`, `SELECT count(*) FROM document_versions`} {
		if n := p.count(q); n != 1 {
			p.t.Errorf("%s = %d, want 1", q, n)
		}
	}
	if _, err := p.taskInfo(id); !errors.Is(err, asynq.ErrTaskNotFound) {
		p.t.Errorf("task still exists after completion (%v)", err)
	}
	p.noRetriesUsed()
}

// TestFailWorkerKilledMidTask (FAIL-1, docker kill): a worker process is
// killed with SIGKILL while its fetch is in flight, so it cannot return the
// task. Asynq recovers the task once its lease has expired (30 s after the
// last heartbeat, picked up by another server's recoverer, which looks for
// leases expired at least 30 s ago once a minute), and another worker
// completes it. Nothing is lost or duplicated. Takes about a minute.
//
// The killed worker is a child process of this test (this test binary,
// re-run as TestFailHelperWorkerProcess), not a Docker container.
func TestFailWorkerKilledMidTask(t *testing.T) {
	if testing.Short() {
		t.Skip("waits about a minute for Asynq's crash recovery")
	}
	p := newPipeline(t, options{maxRetry: 3, dispatch: true})
	p.fixtures.setPage("/1/", bipPage(1, "one"))

	child := startWorkerProcess(t, p.fixtures.URL)
	crawlID, ids := p.submit("/1/?delay=1m&times=1")
	waitFor(t, 10*time.Second, "the worker process's request", func() bool { return p.fixtures.hitCount("/1/") == 1 })
	p.waitForTaskState(ids[0], asynq.TaskStateActive)

	if err := child.Process.Kill(); err != nil {
		t.Fatalf("killing the worker process: %v", err)
	}
	_ = child.Wait() // "signal: killed"
	killed := time.Now()

	// The task is orphaned: still active in Redis, its row still queued.
	if info, err := p.taskInfo(ids[0]); err != nil || info.State != asynq.TaskStateActive {
		t.Fatalf("task after the kill = %+v (%v), want still active", info, err)
	}
	if cu := p.crawlURL(ids[0]); cu.State != store.StateQueued {
		t.Errorf("crawl URL = %s, want still queued", cu.State)
	}

	p.startWorker(p.handler) // the surviving worker
	waitFor(t, 150*time.Second, "the killed worker's task to be recovered and completed", func() bool {
		sum, err := p.store.GetCrawlSummary(bgctx, crawlID)
		return err == nil && sum.Status == "finished"
	})
	t.Logf("recovered and completed %v after the kill", time.Since(killed).Round(time.Second))
	p.exactlyOnce(ids[0], 2)
}

// startWorkerProcess starts this test binary as a separate worker process
// serving the test queue for the fixture server at fixtureURL, and waits
// until it is serving. The process is killed when the test ends.
func startWorkerProcess(t *testing.T, fixtureURL string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestFailHelperWorkerProcess$", "-test.timeout=3m")
	cmd.Env = append(os.Environ(), helperWorkerEnv+"="+fixtureURL)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting the worker process: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("worker process stderr:\n%s", stderr.String())
		}
	})
	ready := make(chan bool, 1)
	go func() {
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			if sc.Text() == helperReady {
				ready <- true
			}
		}
		ready <- false
	}()
	select {
	case ok := <-ready:
		if !ok {
			t.Fatalf("worker process exited before serving; stderr:\n%s", stderr.String())
		}
	case <-time.After(30 * time.Second):
		t.Fatal("worker process did not start serving")
	}
	return cmd
}

// TestFailHelperWorkerProcess is the worker process of
// TestFailWorkerKilledMidTask: the production handler and server
// configuration (with the site-wide stop) against the test database and the
// fixture server named in helperWorkerEnv. It never resets any data and
// serves until it is killed. Skipped in a normal test run.
func TestFailHelperWorkerProcess(t *testing.T) {
	fixtureURL := os.Getenv(helperWorkerEnv)
	if fixtureURL == "" {
		t.Skip("runs only as the worker process of TestFailWorkerKilledMidTask")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testenv.DatabaseURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	addr := os.Getenv(testenv.RedisAddrEnv)
	if err := testenv.CheckRedisAddr(addr); err != nil {
		t.Fatal(err)
	}
	rdb := redis.NewClient(&redis.Options{Addr: addr, DB: testenv.RedisDB})
	defer func() { _ = rdb.Close() }()

	registry, err := sites.NewRegistry(bips.Site(), localSite(t, fixtureURL, time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	opts := options{concurrency: 1}.withDefaults()
	logger := testLogger()
	h, _ := newHandler(t, store.New(pool), rdb, registry, opts, logger)
	srv, mux := worker.NewServer(asynq.RedisClientOpt{Addr: addr, DB: testenv.RedisDB}, h, serverOptions(opts), logger)
	if err := srv.Start(mux); err != nil {
		t.Fatal(err)
	}
	fmt.Println(helperReady)
	select {} // until killed (or -test.timeout)
}
