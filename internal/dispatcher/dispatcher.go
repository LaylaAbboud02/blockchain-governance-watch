// Package dispatcher moves pending crawl work from PostgreSQL into the Asynq
// queue and reconciles the two (D-5, D-24). PostgreSQL is the source of
// truth; Redis may lose tasks, and the dispatcher recovers from that.
//
// Each round:
//
//  1. Claim pending rows (pending -> queued, FOR UPDATE SKIP LOCKED) and
//     enqueue one task per row with task ID crawl-url-<id>, in the queue of
//     its site's fetch method: browser sites have their own queue, served
//     only by browser workers (queue.NameFor, D-63).
//  2. Reconcile rows queued for longer than StaleAfter by looking up their
//     task: missing -> enqueue again; pending/scheduled/active/retry ->
//     still runnable, refresh; archived -> mark the row failed with the
//     task's last error, so it never stays queued forever. A task-ID conflict
//     on enqueue is resolved the same way, never assumed to be runnable.
//  3. Mark crawls finished once none of their rows is pending or queued.
//
// Every state change is guarded by the expected current state, so done and
// failed rows are never touched, and running several dispatchers is safe.
package dispatcher

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/hibiken/asynq"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

// Options configure a Dispatcher.
type Options struct {
	Interval   time.Duration // time between rounds
	StaleAfter time.Duration // how long a row may stay queued before its task is checked
	Batch      int           // most rows claimed, and most rows reconciled, per round
	MaxRetry   int           // retries per task; a task runs at most MaxRetry+1 times
	// TaskTimeouts bound one task run, per queue (queue.NewTaskTimeouts).
	TaskTimeouts queue.TaskTimeouts
	// Registry gives each crawl URL's site its fetch method, which selects
	// the task's queue. A site missing from it goes to the plain-HTTP queue,
	// whose worker fails it as an unknown site.
	Registry *sites.Registry
}

// Stats counts what one round did.
type Stats struct {
	Claimed        int // pending rows moved to queued
	Enqueued       int // tasks created for claimed rows
	Reenqueued     int // tasks created again for stale rows whose task was missing
	Refreshed      int // stale rows whose task still exists and can run
	FailedArchived int // rows marked failed because their task was archived
	EnqueueErrors  int // queue operations that failed; the rows stay queued and are retried
	Finished       int64
}

func (s Stats) idle() bool {
	return s == Stats{}
}

// Dispatcher claims, enqueues and reconciles crawl work.
type Dispatcher struct {
	store     *store.Store
	client    *asynq.Client
	inspector *asynq.Inspector
	opts      Options
	logger    *slog.Logger
}

// New returns a Dispatcher. Call Close when done.
func New(st *store.Store, redis asynq.RedisConnOpt, opts Options, logger *slog.Logger) (*Dispatcher, error) {
	if opts.Interval <= 0 || opts.StaleAfter <= 0 || opts.Batch <= 0 || opts.MaxRetry < 0 ||
		!opts.TaskTimeouts.Valid() || opts.Registry == nil {
		return nil, fmt.Errorf("dispatcher: invalid options %+v", opts)
	}
	return &Dispatcher{
		store:     st,
		client:    asynq.NewClient(redis),
		inspector: asynq.NewInspector(redis),
		opts:      opts,
		logger:    logger,
	}, nil
}

// Close releases the Redis connections.
func (d *Dispatcher) Close() error {
	return errors.Join(d.client.Close(), d.inspector.Close())
}

// Run runs a round every Interval until ctx is canceled. A failed round is
// logged and retried on the next tick.
func (d *Dispatcher) Run(ctx context.Context) error {
	ticker := time.NewTicker(d.opts.Interval)
	defer ticker.Stop()
	for {
		stats, err := d.RunOnce(ctx)
		switch {
		case ctx.Err() != nil:
			return nil
		case err != nil:
			d.logger.Error("dispatch round failed", "error", err)
		case !stats.idle():
			d.logger.Info("dispatch round", "claimed", stats.Claimed, "enqueued", stats.Enqueued,
				"reenqueued", stats.Reenqueued, "refreshed", stats.Refreshed,
				"failed_archived", stats.FailedArchived, "enqueue_errors", stats.EnqueueErrors,
				"crawls_finished", stats.Finished)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// RunOnce runs one round. It returns an error only for database failures;
// queue failures are counted in Stats and retried in later rounds.
func (d *Dispatcher) RunOnce(ctx context.Context) (Stats, error) {
	var stats Stats

	claimed, err := d.store.ClaimPending(ctx, d.opts.Batch)
	if err != nil {
		return stats, err
	}
	stats.Claimed = len(claimed)
	queues, err := d.queues(ctx, claimed)
	if err != nil {
		return stats, err
	}
	for _, id := range claimed {
		if err := d.enqueueClaimed(ctx, id, queues[id], &stats); err != nil {
			return stats, err
		}
	}

	stale, err := d.store.StaleQueued(ctx, d.opts.StaleAfter, d.opts.Batch)
	if err != nil {
		return stats, err
	}
	if queues, err = d.queues(ctx, stale); err != nil {
		return stats, err
	}
	for _, id := range stale {
		if err := d.resolveExisting(ctx, id, queues[id], &stats); err != nil {
			return stats, err
		}
	}

	if stats.Finished, err = d.store.FinishCrawls(ctx); err != nil {
		return stats, err
	}
	return stats, nil
}

// queues returns the queue of each crawl URL's task, from its site's fetch
// method. A row whose site is unknown, or that no longer exists, gets the
// plain-HTTP queue.
func (d *Dispatcher) queues(ctx context.Context, ids []int64) (map[int64]string, error) {
	siteOf, err := d.store.SitesOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]string, len(ids))
	for _, id := range ids {
		out[id] = queue.Name
		if site, ok := d.opts.Registry.Lookup(siteOf[id]); ok {
			out[id] = queue.NameFor(site.Method)
		}
	}
	return out, nil
}

func (d *Dispatcher) enqueue(ctx context.Context, id int64, queueName string) error {
	task, err := queue.NewTask(id)
	if err != nil {
		return err
	}
	_, err = d.client.EnqueueContext(ctx, task,
		queue.EnqueueOptions(id, queueName, d.opts.MaxRetry, d.opts.TaskTimeouts.For(queueName))...)
	return err
}

// enqueueClaimed creates the task for a row this round just claimed.
func (d *Dispatcher) enqueueClaimed(ctx context.Context, id int64, queueName string, stats *Stats) error {
	err := d.enqueue(ctx, id, queueName)
	switch {
	case err == nil:
		stats.Enqueued++
		return nil
	case errors.Is(err, asynq.ErrTaskIDConflict):
		// A task with this ID already exists. It may be runnable, or it may be
		// archived and never run again: look before deciding.
		return d.resolveExisting(ctx, id, queueName, stats)
	default:
		// The row stays queued; reconciliation retries once it is stale.
		stats.EnqueueErrors++
		d.logger.Warn("enqueue failed; will retry when the row is stale", "crawl_url_id", id, "error", err)
		return nil
	}
}

// resolveExisting looks up the task of a queued row (stale, or whose enqueue
// hit a task-ID conflict) in its queue and acts on the task's state.
func (d *Dispatcher) resolveExisting(ctx context.Context, id int64, queueName string, stats *Stats) error {
	log := d.logger.With("crawl_url_id", id, "task_id", queue.TaskID(id), "queue", queueName)
	info, err := d.inspector.GetTaskInfo(queueName, queue.TaskID(id))
	switch {
	case errors.Is(err, asynq.ErrTaskNotFound), errors.Is(err, asynq.ErrQueueNotFound):
		return d.reenqueue(ctx, log, id, queueName, stats)
	case err != nil:
		stats.EnqueueErrors++
		log.Warn("inspecting task failed; will retry", "error", err)
		return nil
	}

	switch info.State {
	case asynq.TaskStateArchived:
		lastErr := info.LastErr
		if lastErr == "" {
			lastErr = "no error recorded"
		}
		reason := fmt.Sprintf("task archived by the queue after %d attempt(s): %s", info.Retried+1, lastErr)
		changed, err := d.store.FailQueued(ctx, id, reason)
		if err != nil {
			return err
		}
		if changed {
			stats.FailedArchived++
			log.Warn("crawl URL failed: its task was archived", "reason", reason)
		}
		return nil
	case asynq.TaskStateCompleted:
		// Tasks are not retained after completion, and a completed run always
		// finishes its row first; seeing this means something else enqueued it.
		log.Warn("queued row has a completed task; leaving it for the next check")
	}
	// Pending, scheduled, active, retry: the task will still run.
	changed, err := d.store.RefreshQueued(ctx, id)
	if err != nil {
		return err
	}
	if changed {
		stats.Refreshed++
	}
	return nil
}

// reenqueue creates the task again for a queued row whose task is missing,
// for example after Redis lost its data or an enqueue failed.
func (d *Dispatcher) reenqueue(ctx context.Context, log *slog.Logger, id int64, queueName string, stats *Stats) error {
	// Refresh first: it succeeds only while the row is still queued, so a row
	// a worker completed meanwhile is not enqueued again.
	changed, err := d.store.RefreshQueued(ctx, id)
	if err != nil || !changed {
		return err
	}
	err = d.enqueue(ctx, id, queueName)
	switch {
	case err == nil:
		stats.Reenqueued++
		log.Warn("task was missing from the queue; enqueued again")
	case errors.Is(err, asynq.ErrTaskIDConflict):
		// Created concurrently (another dispatcher); it is checked again when stale.
		stats.Refreshed++
	default:
		stats.EnqueueErrors++
		log.Warn("re-enqueue failed; will retry when the row is stale", "error", err)
	}
	return nil
}
