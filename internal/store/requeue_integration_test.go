//go:build integration

package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// failedURL creates a finished crawl whose one URL failed.
func failedURL(t *testing.T, s *Store, site string) (crawlID, id int64) {
	t.Helper()
	ctx := context.Background()
	crawlID, id, err := s.CreateCrawl(ctx, site, "http://fixture-server:8080/9/")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimPending(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.FailQueued(ctx, id, "HTTP 404"); err != nil || !ok {
		t.Fatalf("FailQueued = %v, %v", ok, err)
	}
	if n, err := s.FinishCrawls(ctx); err != nil || n != 1 {
		t.Fatalf("FinishCrawls = %d, %v", n, err)
	}
	return crawlID, id
}

func TestRequeueFailedReopensTheCrawl(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	crawlID, id := failedURL(t, s, "bips-fixtures")

	r, err := s.RequeueFailed(ctx, id)
	if err != nil || r.CrawlID != crawlID || r.PreviousError != "HTTP 404" {
		t.Fatalf("RequeueFailed = %+v, %v", r, err)
	}
	cu, err := s.GetCrawlURL(ctx, id)
	if err != nil || cu.State != StateQueued || cu.LastError != "HTTP 404" {
		t.Errorf("row = %+v (%v), want queued, last error kept", cu, err)
	}
	if n := count(t, pool, `SELECT count(*) FROM crawls WHERE id = $1 AND status = 'running'`, crawlID); n != 1 {
		t.Error("crawl not running again")
	}
	if n := count(t, pool, `SELECT count(*) FROM crawl_urls WHERE id = $1 AND enqueued_at > now() - interval '1 minute'`, id); n != 1 {
		t.Error("enqueued_at not refreshed: reconciliation would treat the row as stale at once")
	}
	// A second requeue is refused: the row is no longer failed.
	if _, err := s.RequeueFailed(ctx, id); !errors.Is(err, ErrNotFailed) {
		t.Errorf("second RequeueFailed err = %v, want ErrNotFailed", err)
	}
	// The crawl finishes again once the URL is terminal.
	if ok, err := s.FailQueued(ctx, id, "again"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if n, err := s.FinishCrawls(ctx); err != nil || n != 1 {
		t.Errorf("FinishCrawls = %d, %v", n, err)
	}
}

func TestRequeueFailedRefusals(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	if _, err := s.RequeueFailed(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing row: err = %v", err)
	}
	_, pending, err := s.CreateCrawl(ctx, "bips-fixtures", "http://fixture-server:8080/3/")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RequeueFailed(ctx, pending); !errors.Is(err, ErrNotFailed) {
		t.Errorf("pending row: err = %v", err)
	}
	_, id := failedURL(t, s, "stopped-site")
	if _, _, err := s.StopSite(ctx, SiteStop{Site: "stopped-site", Kind: StopManual, Reason: "test"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RequeueFailed(ctx, id); !errors.Is(err, ErrSiteStopped) {
		t.Errorf("stopped site: err = %v", err)
	}
	if n := count(t, pool, `SELECT count(*) FROM crawl_urls WHERE id = $1 AND state = 'failed'`, id); n != 1 {
		t.Error("refused requeue changed the row")
	}
}

// TestConcurrentRequeuesMoveTheRowOnce: of many simultaneous admin retries
// of the same URL, exactly one succeeds.
func TestConcurrentRequeuesMoveTheRowOnce(t *testing.T) {
	s, _ := newTestStore(t)
	_, id := failedURL(t, s, "bips-fixtures")
	const n = 16
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() { _, errs[i] = s.RequeueFailed(context.Background(), id) })
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, ErrNotFailed):
			t.Errorf("unexpected error: %v", err)
		}
	}
	if ok != 1 {
		t.Errorf("%d requeues succeeded, want exactly 1", ok)
	}
}

// waitForLockWaiter waits until some backend is waiting for a lock.
func waitForLockWaiter(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if count(t, pool, `SELECT count(*) FROM pg_locks WHERE NOT granted`) > 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("no backend started waiting for a lock")
}

// requeueWithFinishDuring runs RequeueFailed(id) and, while its transaction
// holds its locks with the updates made but not committed, starts
// FinishCrawls. It returns what FinishCrawls reported. blocks says whether
// FinishCrawls is expected to wait for the transaction's locks.
func requeueWithFinishDuring(t *testing.T, s *Store, pool *pgxpool.Pool, id int64, blocks bool) int64 {
	t.Helper()
	type result struct {
		n   int64
		err error
	}
	finished := make(chan result, 1)
	testHookBeforeRequeueCommit = func() {
		go func() {
			n, err := s.FinishCrawls(context.Background())
			finished <- result{n, err}
		}()
		if blocks {
			waitForLockWaiter(t, pool)
			return
		}
		// Not blocked: FinishCrawls completes while the transaction is open.
		r := <-finished
		finished <- r
	}
	t.Cleanup(func() { testHookBeforeRequeueCommit = nil })
	if _, err := s.RequeueFailed(context.Background(), id); err != nil {
		t.Fatalf("RequeueFailed: %v", err)
	}
	testHookBeforeRequeueCommit = nil
	r := <-finished
	if r.err != nil {
		t.Fatalf("FinishCrawls: %v", r.err)
	}
	return r.n
}

// TestFinishCrawlsDuringRequeueOfAFinishedCrawl: a crawl already marked
// finished is invisible to a concurrent FinishCrawls (its snapshot says
// finished, so the row is never a candidate); after the retry commits the
// crawl is running with a queued URL, and stays so.
func TestFinishCrawlsDuringRequeueOfAFinishedCrawl(t *testing.T) {
	s, pool := newTestStore(t)
	crawlID, id := failedURL(t, s, "bips-fixtures")
	if n := requeueWithFinishDuring(t, s, pool, id, false); n != 0 {
		t.Errorf("concurrent FinishCrawls finished %d crawls, want 0", n)
	}
	if n, err := s.FinishCrawls(context.Background()); err != nil || n != 0 {
		t.Errorf("later FinishCrawls = %d, %v", n, err)
	}
	if n := count(t, pool, `SELECT count(*) FROM crawls WHERE id = $1 AND status = 'running'`, crawlID); n != 1 {
		t.Error("crawl is not running although its URL is queued")
	}
}

// TestFinishCrawlsDuringRequeueOfARunningCrawl: the crawl is still running
// when its last URL fails, and FinishCrawls (whose snapshot sees no pending
// or queued URL) runs while the retry's transaction is open. It must not
// mark the crawl finished once the retry has queued the URL again.
func TestFinishCrawlsDuringRequeueOfARunningCrawl(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	crawlID, id, err := s.CreateCrawl(ctx, "bips-fixtures", "http://fixture-server:8080/9/")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimPending(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.FailQueued(ctx, id, "HTTP 404"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	// Not finished yet: the dispatcher's next round would do it.
	n := requeueWithFinishDuring(t, s, pool, id, true)
	if bad := count(t, pool, `
		SELECT count(*) FROM crawls c WHERE c.id = $1 AND c.status = 'finished'
		AND EXISTS (SELECT 1 FROM crawl_urls cu WHERE cu.crawl_id = c.id AND cu.state IN ('pending', 'queued'))`, crawlID); bad != 0 {
		t.Errorf("crawl marked finished (FinishCrawls reported %d) while its URL is queued", n)
	}
}
