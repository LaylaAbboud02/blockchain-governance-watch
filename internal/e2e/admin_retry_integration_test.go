//go:build integration

package e2e

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hibiken/asynq"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/dlq"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

// Admin retry from the dead-letter queue (Milestone 4, Checkpoint C; D-31,
// D-57, D-58) against the real Asynq archive, PostgreSQL, workers and
// dispatcher, with local fixtures only.

func (p *pipeline) retryWith(insp dlq.RetryInspector, enq dlq.Enqueuer, id int64) (dlq.Retried, error) {
	return dlq.Retry(bgctx, insp, enq, p.store, dlq.RetryOptions{
		Registry: p.registry, MaxRetry: p.opts.maxRetry, TaskTimeouts: queue.NewTaskTimeouts(30*time.Second, 30*time.Second)}, id)
}

func (p *pipeline) retry(id int64) (dlq.Retried, error) {
	return p.retryWith(p.inspector, p.client, id)
}

func (p *pipeline) stopWorkers() {
	for _, s := range p.servers {
		s.Shutdown()
	}
}

func (p *pipeline) crawlStatus(id int64) string {
	p.t.Helper()
	sum, err := p.store.GetCrawlSummary(bgctx, id)
	if err != nil {
		p.t.Fatal(err)
	}
	return sum.Status
}

// archive404 crawls path, which answers 404 once (a permanent failure: the
// row fails and its task is archived at once), and waits until it is in the DLQ.
func (p *pipeline) archive404(path string) (crawlID, id int64) {
	p.t.Helper()
	crawlID, ids := p.submit(path + "?fail=404&times=1")
	if !p.opts.dispatch {
		p.runOnce() // claim and enqueue
	}
	p.waitForTaskState(ids[0], asynq.TaskStateArchived)
	p.waitDone(crawlID)
	return crawlID, ids[0]
}

// waitDone waits for a crawl to finish, running dispatcher rounds by hand
// when the test has no dispatcher loop.
func (p *pipeline) waitDone(crawlID int64) {
	p.t.Helper()
	waitFor(p.t, 20*time.Second, "the crawl to finish", func() bool {
		if !p.opts.dispatch {
			p.runOnce()
		}
		return p.crawlStatus(crawlID) == "finished"
	})
}

// TestAdminRetryRecoversAnArchivedJob: a failed local job is retried from
// the DLQ, leaves it, and completes exactly once; its crawl runs again and
// finishes. Repeating the command never creates a second task.
func TestAdminRetryRecoversAnArchivedJob(t *testing.T) {
	p := newPipeline(t, options{workers: 1, maxRetry: 2, dispatch: true, local: true})
	p.fixtures.setPage("/1/", bipPage(1, "one"))
	crawlID, id := p.archive404("/1/")
	if pg := p.dlqPage(1, 10); len(pg.Entries) != 1 || pg.Entries[0].Status != dlq.Consistent {
		t.Fatalf("DLQ before the retry = %+v", pg)
	}
	p.stopWorkers() // hold the retried task so its state can be checked

	r, err := p.retry(id)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if r.CrawlID != crawlID || r.Attempts != 1 || !strings.Contains(r.ArchivedError, "HTTP 404") || r.PreviousError == "" {
		t.Errorf("retry result = %+v", r)
	}
	if cu := p.crawlURL(id); cu.State != store.StateQueued {
		t.Errorf("row = %s, want queued", cu.State)
	}
	if s := p.crawlStatus(crawlID); s != "running" {
		t.Errorf("crawl = %s, want running again", s)
	}
	info := p.waitForTaskState(id, asynq.TaskStatePending)
	if info.Retried != 0 || info.MaxRetry != 2 {
		t.Errorf("new task retried %d of %d, want a fresh budget of 2", info.Retried, info.MaxRetry)
	}
	if pg := p.dlqPage(1, 10); pg.Total != 0 {
		t.Errorf("DLQ after the retry holds %d tasks, want none", pg.Total)
	}

	// Repeating the command while the task waits: refused, still one task.
	if _, err := p.retry(id); !errors.Is(err, dlq.ErrNotEligible) || !strings.Contains(err.Error(), "is pending, not archived") {
		t.Errorf("second retry: err = %v, want refused", err)
	}
	if qi, err := p.inspector.GetQueueInfo(queue.Name); err != nil || qi.Size != 1 {
		t.Errorf("queue size = %+v (%v), want exactly one task", qi, err)
	}

	p.startWorker(p.handler)
	p.waitForCrawl(crawlID)
	if cu := p.crawlURL(id); cu.State != store.StateDone || cu.LastError != "" {
		t.Errorf("row = %s %q, want done with the error cleared", cu.State, cu.LastError)
	}
	for q, want := range map[string]int{
		`SELECT count(*) FROM document_versions`: 1,
		`SELECT count(*) FROM pages`:             1,
		`SELECT count(*) FROM fetches`:           2, // the 404 kept as the failed fetch (D-23), then the page
	} {
		if n := p.count(q); n != want {
			t.Errorf("%s = %d, want %d", q, n, want)
		}
	}
	if h := p.fixtures.hitCount("/1/"); h != 2 {
		t.Errorf("fetched %d times, want 2", h)
	}
	if _, err := p.taskInfo(id); !errors.Is(err, asynq.ErrTaskNotFound) {
		t.Errorf("task after success: %v, want gone", err)
	}
	if pg := p.dlqPage(1, 10); pg.Total != 0 {
		t.Errorf("DLQ after success holds %d tasks", pg.Total)
	}
	// And after success: nothing to retry.
	if _, err := p.retry(id); !errors.Is(err, dlq.ErrNotEligible) {
		t.Errorf("retry after success: err = %v, want refused", err)
	}
}

// TestAdminRetryRefusesIneligibleEntries: rows that are not failed, a
// stopped site and an unreadable task are refused without any change to
// PostgreSQL or Redis.
func TestAdminRetryRefusesIneligibleEntries(t *testing.T) {
	// No dispatcher loop: it would act on the inconsistent rows made below.
	p := newPipeline(t, options{workers: 1, maxRetry: 1, local: true})
	var ids []int64
	for _, path := range []string{"/1/", "/2/", "/3/", "/4/"} {
		p.fixtures.setPage(path, bipPage(len(ids)+1, "x"))
		_, id := p.archive404(path)
		ids = append(ids, id)
	}
	// A malformed task the worker archived at once (ParseTask fails).
	if _, err := p.client.Enqueue(asynq.NewTask(queue.TypeCrawlURL, []byte(`{}`)),
		asynq.TaskID(queue.TaskID(999)), asynq.Queue(queue.Name), asynq.MaxRetry(1)); err != nil {
		t.Fatal(err)
	}
	p.waitForTaskState(999, asynq.TaskStateArchived)
	p.stopWorkers()

	// Inconsistent rows next to archived tasks.
	for i, state := range map[int]string{1: "done", 2: "pending", 3: "queued"} {
		if _, err := p.pool.Exec(bgctx, `UPDATE crawl_urls SET state = $2 WHERE id = $1`, ids[i], state); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := p.stops.Stop(bgctx, testSiteName, "testing refusals"); err != nil {
		t.Fatal(err)
	}
	before := p.snapshot()
	for id, want := range map[int64]string{
		ids[0]: "is stopped",
		ids[1]: "row is done, not failed",
		ids[2]: "row is pending, not failed",
		ids[3]: "row is queued, not failed",
		999:    "not a readable crawl task",
		12345:  "no task crawl-url-12345",
	} {
		if _, err := p.retry(id); !errors.Is(err, dlq.ErrNotEligible) || !strings.Contains(err.Error(), want) {
			t.Errorf("crawl URL %d: err = %v, want refused: %q", id, err, want)
		}
	}
	if after := p.snapshot(); after != before {
		t.Errorf("refused retries changed state:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// TestAdminRetryRefusesRealSites: real sites are refused, bips.dev
// included. No worker runs in this test, and nothing is ever fetched: the
// bips.dev job is created directly in the test database and queue.
func TestAdminRetryRefusesRealSites(t *testing.T) {
	p := newPipeline(t, options{maxRetry: 1}) // the test site is not Local here
	archived := func(site, url string) int64 {
		t.Helper()
		_, id, err := p.store.CreateCrawl(bgctx, site, url)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.store.ClaimPending(bgctx, 10); err != nil {
			t.Fatal(err)
		}
		if ok, err := p.store.FailQueued(bgctx, id, "invalid document"); err != nil || !ok {
			t.Fatal(ok, err)
		}
		task, err := queue.NewTask(id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.client.Enqueue(task, queue.EnqueueOptions(id, queue.Name, 1, time.Minute)...); err != nil {
			t.Fatal(err)
		}
		if err := p.inspector.ArchiveTask(queue.Name, queue.TaskID(id)); err != nil {
			t.Fatal(err)
		}
		return id
	}
	bipsDev := archived("bips", "https://bips.dev/32/")
	test := archived(testSiteName, p.fixtures.url("/1/"))

	before := p.snapshot()
	for id, site := range map[int64]string{bipsDev: "bips", test: testSiteName} {
		if _, err := p.retry(id); !errors.Is(err, dlq.ErrNotEligible) || !strings.Contains(err.Error(), `"`+site+`" is a real site`) {
			t.Errorf("%s: err = %v, want refused as a real site", site, err)
		}
	}
	if after := p.snapshot(); after != before {
		t.Errorf("refused retries changed state:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if h := len(p.fixtures.allHits()); h != 0 {
		t.Errorf("%d requests to the local server", h)
	}
}

// failingDelete and failingEnqueue interrupt an admin retry after its
// PostgreSQL transition (a crash of crawlctl, or Redis failing).
type failingDelete struct{ *asynq.Inspector }

func (failingDelete) DeleteTask(string, string) error { return errors.New("interrupted before delete") }

type failingEnqueue struct{}

func (failingEnqueue) EnqueueContext(context.Context, *asynq.Task, ...asynq.Option) (*asynq.TaskInfo, error) {
	return nil, errors.New("interrupted before enqueue")
}

// TestInterruptedAdminRetryIsRecovered: an admin retry that stops after its
// PostgreSQL transition never loses the job; the existing reconciliation
// recovers it from whatever the queue holds.
func TestInterruptedAdminRetryIsRecovered(t *testing.T) {
	t.Run("before the archived task is deleted", func(t *testing.T) {
		// Dispatcher rounds by hand: reconciliation runs exactly when the test says.
		p := newPipeline(t, options{workers: 1, maxRetry: 1, local: true})
		p.fixtures.setPage("/1/", bipPage(1, "one"))
		crawlID, id := p.archive404("/1/")

		_, err := p.retryWith(failingDelete{p.inspector}, p.client, id)
		if err == nil || errors.Is(err, dlq.ErrNotEligible) || !strings.Contains(err.Error(), "marks it failed again") {
			t.Fatalf("interrupted retry: err = %v", err)
		}
		if cu := p.crawlURL(id); cu.State != store.StateQueued {
			t.Errorf("row = %s, want queued", cu.State)
		}
		if pg := p.dlqPage(1, 10); len(pg.Entries) != 1 || pg.Entries[0].Status != dlq.AwaitingReconciliation {
			t.Errorf("DLQ = %+v, want the entry awaiting reconciliation", pg)
		}
		if _, err := p.retry(id); !errors.Is(err, dlq.ErrNotEligible) {
			t.Errorf("retry of the queued row: err = %v, want refused", err)
		}
		// Reconciliation puts the entry back as it was: failed and archived.
		p.ageQueued()
		if s := p.runOnce(); s.FailedArchived != 1 {
			t.Errorf("reconciliation = %+v, want the row failed again", s)
		}
		if cu := p.crawlURL(id); cu.State != store.StateFailed || !strings.Contains(cu.LastError, "task archived by the queue") {
			t.Errorf("row = %s %q", cu.State, cu.LastError)
		}
		if s := p.crawlStatus(crawlID); s != "finished" {
			t.Errorf("crawl = %s, want finished", s)
		}
		// Now the retry succeeds.
		if _, err := p.retry(id); err != nil {
			t.Fatalf("retry after reconciliation: %v", err)
		}
		p.waitDone(crawlID)
		if cu := p.crawlURL(id); cu.State != store.StateDone {
			t.Errorf("row = %s, want done", cu.State)
		}
		if n := p.count(`SELECT count(*) FROM document_versions`); n != 1 {
			t.Errorf("versions = %d, want 1", n)
		}
	})

	t.Run("after the archived task is deleted", func(t *testing.T) {
		// Dispatcher rounds by hand: reconciliation runs exactly when the test says.
		p := newPipeline(t, options{workers: 1, maxRetry: 1, local: true})
		p.fixtures.setPage("/1/", bipPage(1, "one"))
		crawlID, id := p.archive404("/1/")

		_, err := p.retryWith(p.inspector, failingEnqueue{}, id)
		if err == nil || errors.Is(err, dlq.ErrNotEligible) || !strings.Contains(err.Error(), "the dispatcher enqueues it") {
			t.Fatalf("interrupted retry: err = %v", err)
		}
		if _, err := p.taskInfo(id); !errors.Is(err, asynq.ErrTaskNotFound) {
			t.Errorf("task = %v, want deleted", err)
		}
		if cu := p.crawlURL(id); cu.State != store.StateQueued {
			t.Errorf("row = %s, want queued", cu.State)
		}
		// Reconciliation enqueues the missing task; the job completes once.
		p.ageQueued()
		if s := p.runOnce(); s.Reenqueued != 1 {
			t.Errorf("reconciliation = %+v, want the task enqueued again", s)
		}
		p.waitDone(crawlID)
		if cu := p.crawlURL(id); cu.State != store.StateDone {
			t.Errorf("row = %s, want done", cu.State)
		}
		if n := p.count(`SELECT count(*) FROM document_versions`); n != 1 {
			t.Errorf("versions = %d, want 1", n)
		}
		if h := p.fixtures.hitCount("/1/"); h != 2 {
			t.Errorf("fetched %d times, want 2", h)
		}
	})
}
