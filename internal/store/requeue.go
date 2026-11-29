package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// ErrNotFailed and ErrSiteStopped are returned by RequeueFailed when a row
// may not be requeued; nothing is changed then.
var (
	ErrNotFailed   = errors.New("crawl URL is not failed")
	ErrSiteStopped = errors.New("site is stopped")
)

// testHookBeforeRequeueCommit, when a test sets it, runs inside
// RequeueFailed's transaction after its updates, just before the commit, so
// tests can interleave other statements deterministically. Nil otherwise.
var testHookBeforeRequeueCommit func()

// Requeued describes a failed crawl URL moved back to queued.
type Requeued struct {
	CrawlID       int64
	PreviousError string
}

// RequeueFailed is the PostgreSQL half of an admin retry (D-31, D-58): in one
// transaction it moves exactly one failed crawl URL to queued (with a fresh
// enqueued_at, so reconciliation leaves it alone for DISPATCH_STALE_AFTER)
// and marks its crawl running again; the caller then replaces the archived
// task. The row is locked and checked: it must exist and be failed, and its
// site must not be stopped. last_error is kept until the URL completes.
//
// If the caller stops before its queue step, reconciliation recovers the row
// from whatever the queue holds: an archived task marks it failed again, a
// missing task is enqueued again (D-24).
func (s *Store) RequeueFailed(ctx context.Context, id int64) (Requeued, error) {
	var r Requeued
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var state, site string
		err := tx.QueryRow(ctx, `
			SELECT cu.state, cu.crawl_id, c.site, COALESCE(cu.last_error, '')
			FROM crawl_urls cu JOIN crawls c ON c.id = cu.crawl_id
			WHERE cu.id = $1
			FOR UPDATE OF cu, c`, id).Scan(&state, &r.CrawlID, &site, &r.PreviousError)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("crawl URL %d: %w", id, ErrNotFound)
		}
		if err != nil {
			return err
		}
		if state != StateFailed {
			return fmt.Errorf("crawl URL %d is %s: %w", id, state, ErrNotFailed)
		}
		var stopped bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM site_stops WHERE site = $1 AND cleared_at IS NULL)`,
			site).Scan(&stopped); err != nil {
			return err
		}
		if stopped {
			return fmt.Errorf("site %q: %w", site, ErrSiteStopped)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE crawl_urls SET state = 'queued', enqueued_at = now(), updated_at = now()
			WHERE id = $1 AND state = 'failed'`, id); err != nil {
			return err
		}
		// The crawl is running again until this URL is finished; FinishCrawls
		// marks it finished once no URL is pending or queued.
		if _, err := tx.Exec(ctx, `UPDATE crawls SET status = 'running' WHERE id = $1`, r.CrawlID); err != nil {
			return err
		}
		if testHookBeforeRequeueCommit != nil {
			testHookBeforeRequeueCommit()
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrNotFailed) || errors.Is(err, ErrSiteStopped) {
			return Requeued{}, err
		}
		return Requeued{}, fmt.Errorf("requeueing crawl URL %d: %w", id, err)
	}
	return r, nil
}
