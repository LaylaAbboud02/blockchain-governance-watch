//go:build integration

package e2e

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hibiken/asynq"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/dlq"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

// Dead-letter queue inspection (Milestone 4, Checkpoint B) against the real
// Asynq archive and PostgreSQL, and the R-11 consistency check.

func (p *pipeline) dlqPage(page, size int) dlq.Page {
	p.t.Helper()
	pg, err := dlq.List(bgctx, p.inspector, p.store, page, size)
	if err != nil {
		p.t.Fatalf("dlq.List(page %d, size %d): %v", page, size, err)
	}
	return pg
}

func dlqText(t *testing.T, pg dlq.Page) string {
	t.Helper()
	var b strings.Builder
	if err := dlq.Write(&b, pg); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// snapshot captures everything the DLQ listing could change: every crawl
// URL row and crawl, and every key of the crawl queue in Redis with its
// serialized value.
func (p *pipeline) snapshot() string {
	p.t.Helper()
	var b strings.Builder
	rows, err := p.pool.Query(bgctx, `SELECT id, state, COALESCE(last_error, ''), updated_at, enqueued_at FROM crawl_urls ORDER BY id`)
	if err != nil {
		p.t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		var state, lastErr string
		var updated, enqueued *time.Time
		if err := rows.Scan(&id, &state, &lastErr, &updated, &enqueued); err != nil {
			p.t.Fatal(err)
		}
		fmt.Fprintf(&b, "row %d %s %q %v %v\n", id, state, lastErr, updated, enqueued)
	}
	if err := rows.Err(); err != nil {
		p.t.Fatal(err)
	}
	var crawls string
	if err := p.pool.QueryRow(bgctx, `SELECT COALESCE(string_agg(id || ':' || status, ',' ORDER BY id), '') FROM crawls`).Scan(&crawls); err != nil {
		p.t.Fatal(err)
	}
	fmt.Fprintf(&b, "crawls %s\n", crawls)
	keys, err := p.rdb.Keys(bgctx, "asynq:{crawl}:*").Result()
	if err != nil {
		p.t.Fatal(err)
	}
	slices.Sort(keys)
	for _, k := range keys {
		v, err := p.rdb.Dump(bgctx, k).Result()
		if err != nil {
			p.t.Fatalf("DUMP %s: %v", k, err)
		}
		fmt.Fprintf(&b, "key %s %x\n", k, v)
	}
	return b.String()
}

// TestDLQListPagesTheArchiveReadOnly: permanent failures (HTTP 404) are
// archived at once; the listing pages through them with URL, crawl, last
// error, attempts and a consistent PostgreSQL state, and changes nothing in
// PostgreSQL or Redis.
func TestDLQListPagesTheArchiveReadOnly(t *testing.T) {
	p := newPipeline(t, options{workers: 2, maxRetry: 3, dispatch: true})

	// Before anything was ever enqueued, the queue does not exist: empty.
	if out := dlqText(t, p.dlqPage(1, dlq.DefaultPageSize)); !strings.HasPrefix(out, "dead-letter queue is empty") {
		t.Errorf("empty DLQ output = %q", out)
	}

	paths := []string{"/1/?fail=404", "/2/?fail=404", "/3/?fail=404", "/4/?fail=404", "/5/?fail=404"}
	crawlID, ids := p.submit(paths...)
	p.waitForCrawl(crawlID)
	for _, id := range ids {
		p.waitForTaskState(id, asynq.TaskStateArchived)
	}
	for _, s := range p.servers {
		s.Shutdown() // nothing left to run; keep the queue still for the snapshot
	}

	before := p.snapshot()
	var seen []int64
	for page, want := range []int{2, 2, 1} {
		pg := p.dlqPage(page+1, 2)
		if pg.Total != 5 || len(pg.Entries) != want || pg.Pages() != 3 {
			t.Fatalf("page %d: total %d, %d entries, %d pages; want 5, %d, 3", page+1, pg.Total, len(pg.Entries), pg.Pages(), want)
		}
		for _, e := range pg.Entries {
			seen = append(seen, e.CrawlURLID)
			if e.Status != dlq.Consistent || e.Row == nil || e.Row.CrawlID != crawlID ||
				!strings.Contains(e.Row.URL, "fail=404") || !strings.Contains(e.LastErr, "HTTP 404") ||
				e.Attempts() != 1 || e.MaxAttempts() != 4 {
				t.Errorf("entry = %+v (row %+v)", e, e.Row)
			}
		}
		if out := dlqText(t, pg); !strings.Contains(out, fmt.Sprintf("(page %d of 3)", page+1)) ||
			!strings.Contains(out, "attempts     1 of 4 (retried 0, retry limit 3)") || strings.Contains(out, "DISCREPANCY") {
			t.Errorf("page %d output:\n%s", page+1, out)
		}
	}
	slices.Sort(seen)
	if !slices.Equal(seen, ids) {
		t.Errorf("pages listed crawl URLs %v, want each of %v once", seen, ids)
	}
	if out := dlqText(t, p.dlqPage(4, 2)); !strings.Contains(out, "page 4 is past the last page") {
		t.Errorf("page 4 output = %q", out)
	}
	if after := p.snapshot(); after != before {
		t.Errorf("listing the DLQ changed state:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// TestR11WorkerKilledOnItsFinalAttempt verifies risk R-11 end to end: a
// worker process is killed (SIGKILL) during the final permitted attempt
// (attempt 2 of 2). Asynq's recoverer archives the task without the handler
// running, so PostgreSQL still says queued: the DLQ listing reports the
// discrepancy, the crawl does not finish, and nothing is fetched again. The
// existing dispatcher reconciliation leaves the row alone until it is older
// than DISPATCH_STALE_AFTER, then marks it failed with the task's error and
// finishes the crawl; the task stays in the DLQ. Takes about a minute.
func TestR11WorkerKilledOnItsFinalAttempt(t *testing.T) {
	if testing.Short() {
		t.Skip("waits about a minute for Asynq's crash recovery")
	}
	// Dispatcher rounds are run by hand, so reconciliation happens exactly
	// when the test says. Attempt 1 times out quickly; its retry waits 1-4 s
	// (seconds-granular), long enough to hand the task to the worker process.
	p := newPipeline(t, options{maxRetry: 1, fetchTimeout: 200 * time.Millisecond,
		retryBase: 4 * time.Second, retryMax: 4 * time.Second})
	p.fixtures.setPage("/1/", bipPage(1, "one"))
	first := p.startWorker(p.handler)

	crawlID, ids := p.submit("/1/?delay=1m&times=2")
	id := ids[0]
	if s := p.runOnce(); s.Enqueued != 1 {
		t.Fatalf("dispatcher round = %+v, want one task enqueued", s)
	}

	// Attempt 1: a timeout, retried later.
	p.waitForTaskState(id, asynq.TaskStateRetry)
	first.Shutdown()
	if cu := p.crawlURL(id); cu.State != store.StateQueued || !strings.Contains(cu.LastError, "timeout") {
		t.Fatalf("after attempt 1: %s %q, want queued with the timeout", cu.State, cu.LastError)
	}

	// Attempt 2 of 2, in a separate worker process, killed mid-fetch.
	child := startWorkerProcess(t, p.fixtures.URL)
	waitFor(t, 15*time.Second, "the final attempt's request", func() bool { return p.fixtures.hitCount("/1/") == 2 })
	info := p.waitForTaskState(id, asynq.TaskStateActive)
	if info.Retried != 1 || info.MaxRetry != 1 {
		t.Fatalf("active task retried %d of %d, want the final attempt (1 of 1)", info.Retried, info.MaxRetry)
	}
	if err := child.Process.Kill(); err != nil {
		t.Fatalf("killing the worker process: %v", err)
	}
	_ = child.Wait()
	killed := time.Now()

	// A surviving worker's recoverer archives the task: no retries are left.
	p.startWorker(p.handler)
	waitFor(t, 150*time.Second, "the killed task to be archived", func() bool {
		i, err := p.taskInfo(id)
		if err == nil {
			info = i
		}
		return err == nil && i.State == asynq.TaskStateArchived
	})
	t.Logf("archived %v after the kill", time.Since(killed).Round(time.Second))
	if info.Retried != 1 || info.MaxRetry != 1 || info.LastErr != asynq.ErrLeaseExpired.Error() {
		t.Errorf("archived task: retried %d of %d, error %q", info.Retried, info.MaxRetry, info.LastErr)
	}

	// R-11: the DLQ holds the task while PostgreSQL still says queued.
	cu := p.crawlURL(id)
	if cu.State != store.StateQueued {
		t.Fatalf("row = %s %q, want still queued (R-11)", cu.State, cu.LastError)
	}
	pg := p.dlqPage(1, dlq.DefaultPageSize)
	if len(pg.Entries) != 1 || pg.Entries[0].Status != dlq.AwaitingReconciliation ||
		pg.Entries[0].Attempts() != 2 || pg.Entries[0].MaxAttempts() != 2 {
		t.Fatalf("DLQ = %+v, want one entry awaiting reconciliation after 2 of 2 attempts", pg)
	}
	if out := dlqText(t, pg); !strings.Contains(out, "DISCREPANCY") || !strings.Contains(out, "postgres     queued") {
		t.Errorf("DLQ output does not show the discrepancy:\n%s", out)
	}
	if sum, err := p.store.GetCrawlSummary(bgctx, crawlID); err != nil || sum.Status == "finished" {
		t.Errorf("crawl = %+v (%v), want unfinished while the row is queued", sum, err)
	}

	// Before DISPATCH_STALE_AFTER the dispatcher leaves the row alone.
	if s := p.runOnce(); s.FailedArchived != 0 || s.Reenqueued != 0 || s.Finished != 0 {
		t.Errorf("early dispatcher round = %+v, want no change", s)
	}
	if cu := p.crawlURL(id); cu.State != store.StateQueued {
		t.Errorf("row = %s after an early round, want queued", cu.State)
	}

	// Once stale, reconciliation marks it failed and finishes the crawl.
	p.ageQueued()
	if s := p.runOnce(); s.FailedArchived != 1 || s.Reenqueued != 0 || s.Finished != 1 {
		t.Errorf("reconciliation round = %+v, want the row failed and the crawl finished", s)
	}
	cu = p.crawlURL(id)
	if want := "task archived by the queue after 2 attempt(s): " + asynq.ErrLeaseExpired.Error(); cu.State != store.StateFailed || cu.LastError != want {
		t.Errorf("row = %s %q, want failed %q", cu.State, cu.LastError, want)
	}
	pg = p.dlqPage(1, dlq.DefaultPageSize)
	if len(pg.Entries) != 1 || pg.Entries[0].Status != dlq.Consistent {
		t.Errorf("DLQ after reconciliation = %+v, want one consistent entry", pg)
	}
	if h := p.fixtures.hitCount("/1/"); h != 2 {
		t.Errorf("fetched %d times, want 2 (nothing after the kill)", h)
	}
	if n := p.count(`SELECT count(*) FROM fetches`); n != 0 {
		t.Errorf("fetches = %d, want 0 (no response was ever received)", n)
	}
	// Further rounds change nothing.
	p.ageQueued()
	if s := p.runOnce(); s.FailedArchived+s.Reenqueued+s.Refreshed != 0 {
		t.Errorf("later round = %+v, want no change", s)
	}
}
