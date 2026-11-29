//go:build integration

package e2e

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

	"github.com/hibiken/asynq"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/dispatcher"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/submit"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/testenv"
)

var bgctx = context.Background()

// claim moves every pending row to queued, as the dispatcher does before it
// enqueues their tasks, for tests that run the handler directly.
func (p *pipeline) claim() {
	p.t.Helper()
	if _, err := p.store.ClaimPending(bgctx, 1000); err != nil {
		p.t.Fatal(err)
	}
}

func (p *pipeline) submit(paths ...string) (int64, []int64) {
	p.t.Helper()
	urls := make([]string, len(paths))
	for i, path := range paths {
		urls[i] = p.fixtures.url(path)
	}
	crawlID, ids, site, _, err := submit.Crawl(bgctx, p.store, p.registry, urls, submit.Defaults())
	if err != nil {
		p.t.Fatalf("submitting crawl: %v", err)
	}
	if site.Name != testSiteName {
		p.t.Fatalf("site = %q", site.Name)
	}
	return crawlID, ids
}

// TestCrawlsTheBIPFixturesEndToEnd: submission -> dispatcher -> Asynq ->
// workers -> fetcher -> BIPs adapter -> PostgreSQL, for the three saved pages.
func TestCrawlsTheBIPFixturesEndToEnd(t *testing.T) {
	p := newPipeline(t, options{workers: 2, dispatch: true})
	pages, err := bips.Fixtures()
	if err != nil {
		t.Fatal(err)
	}
	for path, body := range pages {
		p.fixtures.setPage(path, body)
	}

	crawlID, ids := p.submit("/3/", "/9/", "/173/")
	sum := p.waitForCrawl(crawlID)
	if sum.States[store.StateDone] != 3 || len(sum.States) != 1 {
		t.Fatalf("crawl states = %v, want 3 done", sum.States)
	}
	if n := p.count(`SELECT count(*) FROM fetches WHERE status_code = 200`); n != 3 {
		t.Errorf("fetches = %d, want 3", n)
	}
	wantTitles := map[string]string{
		"/3/":   "BIP 3: Updated BIP Process",
		"/9/":   "BIP 9: Version bits with timeout and delay",
		"/173/": "BIP 173: Base32 address format for native v0-16 witness outputs",
	}
	for path, title := range wantTitles {
		var got string
		var version int
		var bip float64
		err := p.pool.QueryRow(bgctx, `
			SELECT dv.title, dv.version, (dv.fields->>'bip')::float
			FROM document_versions dv JOIN pages pg ON pg.id = dv.page_id
			WHERE pg.url = $1`, p.fixtures.url(path)).Scan(&got, &version, &bip)
		if err != nil || got != title || version != 1 {
			t.Errorf("%s: title %q version %d (%v), want %q v1", path, got, version, err, title)
		}
		if strconv.Itoa(int(bip)) != strings.Trim(path, "/") {
			t.Errorf("%s: bip field = %v", path, bip)
		}
		if n := p.fixtures.hitCount(path); n != 1 {
			t.Errorf("%s fetched %d times, want 1", path, n)
		}
	}
	for _, id := range ids {
		// Completed tasks are not retained, so the task ID is free again.
		if _, err := p.taskInfo(id); !errors.Is(err, asynq.ErrTaskNotFound) {
			t.Errorf("task for crawl URL %d: %v, want not found after completion", id, err)
		}
	}
	if !p.fixtures.uas["BlockchainGovernanceWatch/0.1 (+https://github.com/LaylaAbboud02/blockchain-governance-watch; e2e@example.org)"] || len(p.fixtures.uas) != 1 {
		t.Errorf("User-Agents seen = %v", p.fixtures.uas)
	}
}

func TestRecrawlVersionsOnlyChangedPages(t *testing.T) {
	p := newPipeline(t, options{workers: 2, dispatch: true})
	p.fixtures.setPage("/1/", bipPage(1, "one"))
	p.fixtures.setPage("/2/", bipPage(2, "two"))

	first, _ := p.submit("/1/", "/2/")
	p.waitForCrawl(first)
	second, _ := p.submit("/1/", "/2/")
	p.waitForCrawl(second)
	if n := p.count(`SELECT count(*) FROM document_versions`); n != 2 {
		t.Errorf("after an unchanged re-crawl: %d versions, want 2", n)
	}
	if n := p.count(`SELECT count(*) FROM fetches`); n != 4 {
		t.Errorf("fetches = %d, want 4 (raw HTML kept for every crawl)", n)
	}

	p.fixtures.setPage("/2/", bipPage(2, "two, revised"))
	third, _ := p.submit("/1/", "/2/")
	p.waitForCrawl(third)
	if n := p.count(`SELECT max(version) FROM document_versions dv JOIN pages pg ON pg.id = dv.page_id WHERE pg.url = $1`, p.fixtures.url("/2/")); n != 2 {
		t.Errorf("changed page: latest version %d, want 2", n)
	}
	if n := p.count(`SELECT max(version) FROM document_versions dv JOIN pages pg ON pg.id = dv.page_id WHERE pg.url = $1`, p.fixtures.url("/1/")); n != 1 {
		t.Errorf("unchanged page: latest version %d, want 1", n)
	}
}

// TestSeveralWorkersShareTheQueue stands in for several worker containers:
// four independent Asynq servers consume one queue.
func TestSeveralWorkersShareTheQueue(t *testing.T) {
	p := newPipeline(t, options{workers: 4, concurrency: 2, dispatch: true})
	p.fixtures.delay = 30 * time.Millisecond
	const n = 40
	paths := make([]string, n)
	for i := range n {
		paths[i] = "/" + strconv.Itoa(i+1) + "/"
		p.fixtures.setPage(paths[i], bipPage(i+1, "page "+strconv.Itoa(i+1)))
	}

	crawlID, _ := p.submit(paths...)
	sum := p.waitForCrawl(crawlID)
	if sum.States[store.StateDone] != n {
		t.Fatalf("states = %v, want %d done", sum.States, n)
	}
	if v := p.count(`SELECT count(*) FROM document_versions`); v != n {
		t.Errorf("versions = %d, want %d", v, n)
	}
	for _, path := range paths {
		if h := p.fixtures.hitCount(path); h != 1 {
			t.Errorf("%s fetched %d times, want 1", path, h)
		}
	}
	busy := 0
	total := int64(0)
	for _, c := range p.processed {
		if c.Load() > 0 {
			busy++
		}
		total += c.Load()
	}
	if busy < 2 || total != n {
		t.Errorf("tasks per worker server = %v (total %d); want work spread over several servers", counts(p), total)
	}
}

func counts(p *pipeline) []int64 {
	out := make([]int64, len(p.processed))
	for i, c := range p.processed {
		out[i] = c.Load()
	}
	return out
}

// TestDuplicateTaskRunsAreIdempotent runs the real handler for the same crawl
// URL several times, in sequence and concurrently, as at-least-once delivery may.
func TestDuplicateTaskRunsAreIdempotent(t *testing.T) {
	p := newPipeline(t, options{})
	p.fixtures.setPage("/1/", bipPage(1, "one"))
	p.fixtures.setPage("/2/", bipPage(2, "two"))
	_, ids := p.submit("/1/", "/2/")
	p.claim() // a task acts only on a queued row (D-52)

	task, _ := queue.NewTask(ids[0])
	for range 2 {
		if err := p.handler.ProcessTask(bgctx, task); err != nil {
			t.Fatalf("ProcessTask() = %v", err)
		}
	}
	if h := p.fixtures.hitCount("/1/"); h != 1 {
		t.Errorf("sequential duplicate fetched %d times, want 1 (finished rows are skipped)", h)
	}

	task2, _ := queue.NewTask(ids[1])
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := p.handler.ProcessTask(bgctx, task2); err != nil {
				t.Errorf("concurrent ProcessTask() = %v", err)
			}
		}()
	}
	wg.Wait()

	for _, id := range ids {
		if cu := p.crawlURL(id); cu.State != store.StateDone {
			t.Errorf("crawl URL %d state = %s", id, cu.State)
		}
		if n := p.count(`SELECT count(*) FROM fetches WHERE crawl_url_id = $1`, id); n != 1 {
			t.Errorf("crawl URL %d: %d fetches, want 1", id, n)
		}
	}
	if n := p.count(`SELECT count(*) FROM document_versions`); n != 2 {
		t.Errorf("versions = %d, want 2", n)
	}
}

func TestRetryableFailureThenSuccess(t *testing.T) {
	// The retry machinery itself (D-37, D-39), without the site-wide stop, which
	// would stop the site after two consecutive throttling responses (see sitestop_integration_test.go).
	p := newPipeline(t, options{workers: 1, maxRetry: 3, dispatch: true, noStop: true})
	p.fixtures.setPage("/1/", bipPage(1, "one"))
	p.fixtures.setScript("/1/", reply{status: 503}, reply{status: 502})

	crawlID, ids := p.submit("/1/")
	p.waitForCrawl(crawlID)
	cu := p.crawlURL(ids[0])
	if cu.State != store.StateDone || cu.LastError != "" {
		t.Errorf("crawl URL = %+v, want done with the attempt error cleared", cu)
	}
	if h := p.fixtures.hitCount("/1/"); h != 3 {
		t.Errorf("fetched %d times, want 3 (two failures, one success)", h)
	}
	// Temporary failures are not stored as fetches (D-23).
	if n := p.count(`SELECT count(*) FROM fetches`); n != 1 {
		t.Errorf("fetches = %d, want 1", n)
	}
}

// TestRetriesAreExhaustedExactly checks Asynq's retry semantics end to end:
// MaxRetry 2 means exactly 3 runs, then PostgreSQL says failed and Asynq has
// archived the task, and both agree.
func TestRetriesAreExhaustedExactly(t *testing.T) {
	// The retry machinery itself (D-37, D-39), without the site-wide stop, which
	// would stop the site after two consecutive throttling responses (see sitestop_integration_test.go).
	p := newPipeline(t, options{workers: 2, maxRetry: 2, dispatch: true, noStop: true})
	p.fixtures.setPage("/1/", bipPage(1, "never served"))
	p.fixtures.setScript("/1/", reply{status: 503}, reply{status: 503}, reply{status: 503}, reply{status: 503}, reply{status: 503})

	crawlID, ids := p.submit("/1/")
	p.waitForCrawl(crawlID)
	info := p.waitForTaskState(ids[0], asynq.TaskStateArchived)

	if h := p.fixtures.hitCount("/1/"); h != 3 {
		t.Errorf("fetched %d times, want exactly 3 (MaxRetry 2 + 1)", h)
	}
	cu := p.crawlURL(ids[0])
	if cu.State != store.StateFailed || cu.LastError != "gave up after 3 attempts: HTTP 503" {
		t.Errorf("crawl URL = %+v", cu)
	}
	if info.Retried != 2 || info.MaxRetry != 2 || !strings.Contains(info.LastErr, "gave up after 3 attempts: HTTP 503") {
		t.Errorf("archived task: retried %d/%d, last error %q", info.Retried, info.MaxRetry, info.LastErr)
	}
	// The final response is the failed fetch; earlier attempts stored none.
	if n := p.count(`SELECT count(*) FROM fetches WHERE crawl_url_id = $1 AND status_code = 503`, ids[0]); n != 1 {
		t.Errorf("503 fetches = %d, want 1", n)
	}
	if n := p.count(`SELECT count(*) FROM document_versions`); n != 0 {
		t.Errorf("versions = %d, want 0", n)
	}
	// Reconciliation agrees: the row is terminal, nothing is re-enqueued.
	p.ageQueued()
	if s := p.runOnce(); s.Reenqueued+s.FailedArchived+s.Refreshed != 0 {
		t.Errorf("reconciliation touched a terminal row: %+v", s)
	}
}

func TestRetryAfterIsHonored(t *testing.T) {
	p := newPipeline(t, options{workers: 1, maxRetry: 2, dispatch: true})
	p.fixtures.setPage("/1/", bipPage(1, "one"))
	p.fixtures.setScript("/1/", reply{status: 429, retryAfter: "1"})

	crawlID, ids := p.submit("/1/")
	p.waitForCrawl(crawlID)
	hits := p.fixtures.hitTimes("/1/")
	if len(hits) != 2 {
		t.Fatalf("fetched %d times, want 2", len(hits))
	}
	// The backoff alone would retry after about 20ms.
	if gap := hits[1].Sub(hits[0]); gap < 950*time.Millisecond {
		t.Errorf("retried %v after a 429 with Retry-After: 1, want at least 1s", gap)
	}
	if cu := p.crawlURL(ids[0]); cu.State != store.StateDone {
		t.Errorf("state = %s", cu.State)
	}
}

// TestRetryAfterLongerThanSixHours: a long Retry-After, numeric or HTTP
// date, is never retried early; the row fails with the requested delay in its
// reason, the response is kept, and the task is archived after one request (D-39).
func TestRetryAfterLongerThanSixHours(t *testing.T) {
	// The D-39 fallback without the site-wide stop; with it, such a response
	// stops the site (TestLongRetryAfterStopsTheSite).
	p := newPipeline(t, options{workers: 1, maxRetry: 3, dispatch: true, noStop: true})
	p.fixtures.setPage("/1/", bipPage(1, "one"))
	p.fixtures.setPage("/2/", bipPage(2, "two"))
	p.fixtures.setScript("/1/", reply{status: 429, retryAfter: "25200"}) // 7 hours
	p.fixtures.setScript("/2/", reply{status: 503, retryAfter: time.Now().UTC().Add(8 * time.Hour).Format(http.TimeFormat)})

	crawlID, ids := p.submit("/1/", "/2/")
	p.waitForCrawl(crawlID)
	for i, path := range []string{"/1/", "/2/"} {
		cu := p.crawlURL(ids[i])
		if cu.State != store.StateFailed || !strings.Contains(cu.LastError, "Retry-After") || !strings.Contains(cu.LastError, "not retried") {
			t.Errorf("%s: row = %+v, want failed because of the long Retry-After", path, cu)
		}
		if h := p.fixtures.hitCount(path); h != 1 {
			t.Errorf("%s fetched %d times, want 1 (never retried early)", path, h)
		}
		if info := p.waitForTaskState(ids[i], asynq.TaskStateArchived); info.Retried != 0 {
			t.Errorf("%s: task retried %d times", path, info.Retried)
		}
		if n := p.count(`SELECT count(*) FROM fetches WHERE crawl_url_id = $1`, ids[i]); n != 1 {
			t.Errorf("%s: %d fetches, want 1", path, n)
		}
	}
	if reason := p.crawlURL(ids[0]).LastError; !strings.Contains(reason, "7h0m0s") {
		t.Errorf("numeric Retry-After reason = %q, want the 7h delay", reason)
	}
}

func TestPermanentFailuresAreArchivedAtOnce(t *testing.T) {
	p := newPipeline(t, options{workers: 2, maxRetry: 3, dispatch: true})
	p.fixtures.setPage("/5/", bipPage(6, "preamble says BIP 6")) // number mismatch: invalid document
	// /404/ is not served at all.

	crawlID, ids := p.submit("/404/", "/5/")
	p.waitForCrawl(crawlID)

	notFound := p.crawlURL(ids[0])
	if notFound.State != store.StateFailed || notFound.LastError != "HTTP 404" {
		t.Errorf("404 row = %+v", notFound)
	}
	invalid := p.crawlURL(ids[1])
	if invalid.State != store.StateFailed || !strings.Contains(invalid.LastError, "invalid document") ||
		!strings.Contains(invalid.LastError, "does not match the URL") {
		t.Errorf("invalid row = %+v", invalid)
	}
	for i, path := range []string{"/404/", "/5/"} {
		if h := p.fixtures.hitCount(path); h != 1 {
			t.Errorf("%s fetched %d times, want 1 (no retries)", path, h)
		}
		info := p.waitForTaskState(ids[i], asynq.TaskStateArchived)
		if info.Retried != 0 {
			t.Errorf("%s: task retried %d times, want 0", path, info.Retried)
		}
		// The response is kept as the raw fetch of the failed outcome (D-23).
		if n := p.count(`SELECT count(*) FROM fetches WHERE crawl_url_id = $1`, ids[i]); n != 1 {
			t.Errorf("%s: %d fetches, want 1", path, n)
		}
	}
	if n := p.count(`SELECT count(*) FROM document_versions`); n != 0 {
		t.Errorf("versions = %d, want 0", n)
	}
}

// TestLiveFetchGate: a real site with fetching disabled is refused at
// submission, and refused by the worker if a row reaches it anyway.
func TestLiveFetchGate(t *testing.T) {
	p := newPipeline(t, options{workers: 1, maxRetry: 3, dispatch: true})

	if _, _, _, _, err := submit.Crawl(bgctx, p.store, p.registry, []string{"https://bips.dev/9/"}, submit.Defaults()); err == nil ||
		!strings.Contains(err.Error(), "fetching is disabled") {
		t.Fatalf("submission of bips.dev: err = %v, want refusal", err)
	}

	// Bypass submission: insert the row directly.
	crawlID, id, err := p.store.CreateCrawl(bgctx, bips.Name, "https://bips.dev/9/")
	if err != nil {
		t.Fatal(err)
	}
	p.waitForCrawl(crawlID)
	cu := p.crawlURL(id)
	if cu.State != store.StateFailed || !strings.Contains(cu.LastError, "fetching is disabled") {
		t.Errorf("crawl URL = %+v, want failed: fetching is disabled", cu)
	}
	info := p.waitForTaskState(id, asynq.TaskStateArchived)
	if info.Retried != 0 {
		t.Errorf("refused fetch was retried %d times", info.Retried)
	}
	if n := p.count(`SELECT count(*) FROM fetches`); n != 0 {
		t.Errorf("fetches = %d, want 0 (no request was sent)", n)
	}
}

// --- Dispatcher reconciliation (rounds driven by hand) ---

// TestReconcileRecoversLostTasks simulates Redis losing its data after the
// dispatcher marked rows queued and enqueued them.
func TestReconcileRecoversLostTasks(t *testing.T) {
	p := newPipeline(t, options{maxRetry: 2, staleAfter: time.Minute})
	for i := 1; i <= 3; i++ {
		p.fixtures.setPage("/"+strconv.Itoa(i)+"/", bipPage(i, "x"))
	}
	crawlID, ids := p.submit("/1/", "/2/", "/3/")

	if s := p.runOnce(); s.Claimed != 3 || s.Enqueued != 3 {
		t.Fatalf("first round = %+v", s)
	}
	testenv.ResetRedis(t) // the queue loses every task (test DB 15 only)
	for _, id := range ids {
		if _, err := p.taskInfo(id); !errors.Is(err, asynq.ErrTaskNotFound) && !errors.Is(err, asynq.ErrQueueNotFound) {
			t.Fatalf("task %d survived the flush: %v", id, err)
		}
	}

	if s := p.runOnce(); s.Reenqueued != 0 {
		t.Errorf("fresh queued rows re-enqueued before they are stale: %+v", s)
	}
	p.ageQueued()
	if s := p.runOnce(); s.Reenqueued != 3 {
		t.Errorf("stale round = %+v, want 3 re-enqueued", s)
	}
	p.startWorker(p.handler)
	waitFor(t, 20*time.Second, "rows to finish", func() bool {
		sum, _ := p.store.GetCrawlSummary(bgctx, crawlID)
		return sum.States[store.StateDone] == 3
	})
}

// TestReconcileFailsRowsOfArchivedTasks is the focused test for D-24: a row
// stuck in queued whose task Asynq has archived is marked failed with the
// task's last error, and is not enqueued again.
func TestReconcileFailsRowsOfArchivedTasks(t *testing.T) {
	p := newPipeline(t, options{maxRetry: 2, staleAfter: time.Minute})
	_, ids := p.submit("/1/")
	if s := p.runOnce(); s.Enqueued != 1 {
		t.Fatalf("first round = %+v", s)
	}

	// A handler that archives the task without touching PostgreSQL, as after
	// a crash on the final attempt.
	p.startWorker(asynq.HandlerFunc(func(context.Context, *asynq.Task) error {
		return fmt.Errorf("simulated crash on final attempt: %w", asynq.SkipRetry)
	}))
	p.waitForTaskState(ids[0], asynq.TaskStateArchived)
	if cu := p.crawlURL(ids[0]); cu.State != store.StateQueued {
		t.Fatalf("setup: row state = %s, want still queued", cu.State)
	}

	p.ageQueued()
	s := p.runOnce()
	if s.FailedArchived != 1 || s.Reenqueued != 0 || s.Refreshed != 0 {
		t.Errorf("round = %+v, want exactly one row failed from its archived task", s)
	}
	cu := p.crawlURL(ids[0])
	if cu.State != store.StateFailed ||
		!strings.Contains(cu.LastError, "task archived by the queue after 1 attempt(s)") ||
		!strings.Contains(cu.LastError, "simulated crash on final attempt") {
		t.Errorf("row = %+v", cu)
	}
	// The archived task is kept for the DLQ and nothing new was enqueued.
	if info, err := p.taskInfo(ids[0]); err != nil || info.State != asynq.TaskStateArchived {
		t.Errorf("task = %+v, %v; want still archived", info, err)
	}
	if s.Finished != 1 {
		t.Errorf("round finished %d crawls, want 1", s.Finished)
	}
	if s := p.runOnce(); s != (dispatcher.Stats{}) {
		t.Errorf("next round = %+v, want nothing to do", s)
	}
}

// TestEnqueueConflictWithArchivedTask: when enqueueing a claimed row hits a
// task-ID conflict, the existing task is inspected rather than assumed to be
// runnable; an archived one fails the row.
func TestEnqueueConflictWithArchivedTask(t *testing.T) {
	p := newPipeline(t, options{maxRetry: 2})
	_, ids := p.submit("/1/")

	task, _ := queue.NewTask(ids[0])
	if _, err := p.client.Enqueue(task, queue.EnqueueOptions(ids[0], queue.Name, 2, time.Minute)...); err != nil {
		t.Fatal(err)
	}
	if err := p.inspector.ArchiveTask(queue.Name, queue.TaskID(ids[0])); err != nil {
		t.Fatal(err)
	}

	s := p.runOnce()
	if s.Claimed != 1 || s.Enqueued != 0 || s.FailedArchived != 1 {
		t.Errorf("round = %+v, want the claimed row failed from the conflicting archived task", s)
	}
	if cu := p.crawlURL(ids[0]); cu.State != store.StateFailed || !strings.Contains(cu.LastError, "task archived by the queue") {
		t.Errorf("row = %+v", cu)
	}
}

// TestReconcileLeavesRunnableTasksAlone: stale rows whose task is pending or
// waiting to retry are refreshed, not re-enqueued or failed.
func TestReconcileLeavesRunnableTasksAlone(t *testing.T) {
	p := newPipeline(t, options{maxRetry: 3, staleAfter: time.Minute})
	_, ids := p.submit("/1/", "/2/")
	if s := p.runOnce(); s.Enqueued != 2 {
		t.Fatalf("first round = %+v", s)
	}

	// Move the second task to "retry" with a long delay.
	// The first task stays active (its handler blocks until the test ends).
	retrying := asynq.NewServer(p.redis, asynq.Config{
		Concurrency: 2, Queues: map[string]int{queue.Name: 1},
		RetryDelayFunc:    func(int, error, *asynq.Task) time.Duration { return time.Hour },
		TaskCheckInterval: 20 * time.Millisecond, ShutdownTimeout: time.Second, LogLevel: asynq.FatalLevel,
	})
	release := make(chan struct{})
	mux := asynq.NewServeMux()
	mux.HandleFunc(queue.TypeCrawlURL, func(ctx context.Context, t *asynq.Task) error {
		id, _ := queue.ParseTask(t)
		if id == ids[1] {
			return errors.New("temporary")
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return errors.New("stopped")
	})
	if err := retrying.Start(mux); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(retrying.Shutdown)
	t.Cleanup(func() { close(release) }) // runs before Shutdown
	p.waitForTaskState(ids[0], asynq.TaskStateActive)
	p.waitForTaskState(ids[1], asynq.TaskStateRetry)

	p.ageQueued()
	s := p.runOnce()
	if s.Refreshed != 2 || s.Reenqueued != 0 || s.FailedArchived != 0 {
		t.Errorf("round = %+v, want both runnable tasks refreshed", s)
	}
	for _, id := range ids {
		if cu := p.crawlURL(id); cu.State != store.StateQueued {
			t.Errorf("row %d state = %s, want queued", id, cu.State)
		}
	}
}

// TestReconcileNeverTouchesFinishedRows: done and failed rows keep their
// state even if a stale or archived task with their ID exists.
func TestReconcileNeverTouchesFinishedRows(t *testing.T) {
	p := newPipeline(t, options{maxRetry: 2, staleAfter: time.Minute})
	p.fixtures.setPage("/1/", bipPage(1, "one"))
	_, ids := p.submit("/1/")
	if s := p.runOnce(); s.Enqueued != 1 {
		t.Fatalf("first round = %+v", s)
	}
	// Finish the row directly, then archive its still-pending task.
	task, _ := queue.NewTask(ids[0])
	if err := p.handler.ProcessTask(bgctx, task); err != nil {
		t.Fatal(err)
	}
	if err := p.inspector.ArchiveTask(queue.Name, queue.TaskID(ids[0])); err != nil {
		t.Fatal(err)
	}
	if _, err := p.pool.Exec(bgctx, `UPDATE crawl_urls SET enqueued_at = now() - interval '1 day'`); err != nil {
		t.Fatal(err)
	}

	s := p.runOnce()
	if s.FailedArchived != 0 || s.Reenqueued != 0 || s.Refreshed != 0 {
		t.Errorf("round = %+v, want no changes", s)
	}
	if cu := p.crawlURL(ids[0]); cu.State != store.StateDone {
		t.Errorf("done row regressed to %s", cu.State)
	}
}
