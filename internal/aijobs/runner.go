package aijobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/hibiken/asynq"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
)

// DefaultTimeouts bound one task run per queue.
var DefaultTimeouts = map[string]time.Duration{QueueIndex: 30 * time.Minute, QueueQuery: 2 * time.Minute}

// TaskType is the Asynq task type of every AI job; the payload is the job ID.
const TaskType = "ai:job"

// TaskID is the Asynq task ID of a job: Asynq refuses a second task with the
// same ID while the first exists, so a job is never queued twice.
func TaskID(jobID int64) string { return "ai-job-" + strconv.FormatInt(jobID, 10) }

// ErrCanceled is returned by a handler that stopped because the job was canceled.
var ErrCanceled = errors.New("AI job canceled")

// Handler runs one attempt of a job. It must be idempotent: a provider call
// cannot be guaranteed to happen exactly once across crashes, so results are
// keyed by content and written with ON CONFLICT.
type Handler func(ctx context.Context, job Job, p *Progress) (result any, err error)

// Progress lets a handler record events and check for cancellation.
type Progress struct {
	store *Store
	jobID int64
}

// Emit records a progress event (also a liveness signal for reconciliation).
// A nil Progress (a handler run outside a job) records nothing.
func (p *Progress) Emit(ctx context.Context, kind string, data any) error {
	if p == nil {
		return nil
	}
	return p.store.Event(ctx, p.jobID, kind, data)
}

// CheckCanceled returns ErrCanceled when cancellation was requested.
func (p *Progress) CheckCanceled(ctx context.Context) error {
	if p == nil {
		return nil
	}
	c, err := p.store.CancelRequested(ctx, p.jobID)
	if err != nil {
		return err
	}
	if c {
		return ErrCanceled
	}
	return nil
}

// Runner submits, runs and reconciles jobs.
type Runner struct {
	Store     *Store
	Client    *asynq.Client
	Inspector *asynq.Inspector
	Logger    *slog.Logger
	Policy    queue.RetryPolicy
	// Timeouts bound one task run per queue.
	Timeouts map[string]time.Duration
	handlers map[string]Handler
}

// Register sets the handler of a job kind.
func (r *Runner) Register(kind string, h Handler) {
	if r.handlers == nil {
		r.handlers = map[string]Handler{}
	}
	r.handlers[kind] = h
}

type payload struct {
	JobID int64 `json:"job_id"`
}

// Enqueue puts a job's task on its queue. A task that already exists is not
// an error.
func (r *Runner) Enqueue(ctx context.Context, j Job) error {
	body, err := json.Marshal(payload{JobID: j.ID})
	if err != nil {
		return err
	}
	opts := []asynq.Option{asynq.TaskID(TaskID(j.ID)), asynq.Queue(j.Queue), asynq.MaxRetry(max(j.MaxAttempts-1, 0))}
	if d := r.Timeouts[j.Queue]; d > 0 {
		opts = append(opts, asynq.Timeout(d))
	}
	if _, err := r.Client.EnqueueContext(ctx, asynq.NewTask(TaskType, body), opts...); err != nil && !errors.Is(err, asynq.ErrTaskIDConflict) {
		return fmt.Errorf("enqueuing AI job %d: %w", j.ID, err)
	}
	return r.Store.MarkQueued(ctx, j.ID)
}

// Submit creates a job and enqueues it. If enqueuing fails the job stays
// pending and the reconciler enqueues it later; the job is still created.
func (r *Runner) Submit(ctx context.Context, nj NewJob) (int64, bool, error) {
	id, created, err := r.Store.Submit(ctx, nj)
	if err != nil {
		return 0, false, err
	}
	if !created {
		return id, false, nil
	}
	j, err := r.Store.Get(ctx, id)
	if err != nil {
		return id, true, err
	}
	if err := r.Enqueue(ctx, j); err != nil {
		r.Logger.Warn("AI job left pending for the reconciler", "job_id", id, "error", err)
	}
	return id, true, nil
}

// SubmitOrReset submits a job, or, when a job with the same dedupe key
// already exists and failed or was canceled, resets and re-enqueues it.
// Queued, running and succeeded jobs are left alone.
func (r *Runner) SubmitOrReset(ctx context.Context, nj NewJob) (id int64, created, reset bool, err error) {
	id, created, err = r.Submit(ctx, nj)
	if err != nil || created {
		return id, created, false, err
	}
	ok, err := r.Store.Reset(ctx, id)
	if err != nil || !ok {
		return id, false, false, err
	}
	// The old task may still be archived under the same task ID, which
	// would make the new enqueue a silent no-op.
	if err := r.Inspector.DeleteTask(nj.Queue, TaskID(id)); err != nil &&
		!errors.Is(err, asynq.ErrTaskNotFound) && !errors.Is(err, asynq.ErrQueueNotFound) {
		return id, false, false, fmt.Errorf("removing the old task of job %d: %w", id, err)
	}
	j, err := r.Store.Get(ctx, id)
	if err != nil {
		return id, false, false, err
	}
	if err := r.Enqueue(ctx, j); err != nil {
		return id, false, false, err
	}
	return id, false, true, nil
}

// RetryDelay is the Asynq retry delay: Phase 1's jittered exponential
// backoff, never sooner than a provider's Retry-After (D-36).
func (r *Runner) RetryDelay(n int, err error, t *asynq.Task) time.Duration {
	return r.Policy.Delay(n, err, t)
}

// ProcessTask runs one attempt of a job (asynq.Handler).
func (r *Runner) ProcessTask(ctx context.Context, t *asynq.Task) error {
	var p payload
	if err := json.Unmarshal(t.Payload(), &p); err != nil || p.JobID <= 0 {
		return fmt.Errorf("%w: bad AI job payload %q", asynq.SkipRetry, t.Payload())
	}
	log := r.Logger.With("job_id", p.JobID)
	job, ok, err := r.Store.Claim(ctx, p.JobID)
	if err != nil {
		return err
	}
	if !ok {
		log.Debug("AI job not claimable (running elsewhere, finished or canceled)")
		return nil
	}
	log = log.With("kind", job.Kind, "attempt", job.Attempts)
	// Final state updates must happen even when ctx is canceled at shutdown.
	bg := context.WithoutCancel(ctx)
	h, found := r.handlers[job.Kind]
	if !found {
		err := fmt.Errorf("no handler for AI job kind %q", job.Kind)
		_ = r.Store.Fail(bg, job.ID, err, string(ai.ClassInvalid))
		return fmt.Errorf("%w: %v", asynq.SkipRetry, err)
	}
	_ = r.Store.Event(ctx, job.ID, "started", map[string]int{"attempt": job.Attempts})
	start := time.Now()
	result, herr := h(ctx, job, &Progress{store: r.Store, jobID: job.ID})
	switch {
	case herr == nil:
		log.Info("AI job succeeded", "duration", time.Since(start))
		return r.Store.Succeed(bg, job.ID, result)
	case errors.Is(herr, ErrCanceled):
		log.Info("AI job canceled")
		return r.Store.Canceled(bg, job.ID)
	case ctx.Err() != nil:
		// Shutdown or task timeout: the task is retried by Asynq.
		log.Warn("AI job interrupted", "error", herr)
		if err := r.Store.Retry(bg, job.ID, herr, "interrupted"); err != nil {
			log.Error("recording the interruption failed", "error", err)
		}
		return herr
	}
	class := ai.ClassOf(herr)
	if class.Retryable() && job.Attempts < job.MaxAttempts {
		log.Warn("AI job attempt failed; retrying", "error", herr, "error_class", class)
		if err := r.Store.Retry(bg, job.ID, herr, string(class)); err != nil {
			return err
		}
		after := ai.RetryAfterOf(herr)
		if class == ai.ClassRateLimited {
			after = max(after, RateLimitWindow) // per-minute limits
		}
		if after > 0 {
			return &queue.RetryAfterError{Err: herr, After: after}
		}
		return herr
	}
	log.Error("AI job failed", "error", herr, "error_class", class)
	if err := r.Store.Fail(bg, job.ID, herr, string(class)); err != nil {
		return err
	}
	return fmt.Errorf("%w: %v", asynq.SkipRetry, herr) // to the dead-letter queue
}

// ReconcileStats counts what one reconciliation round did.
type ReconcileStats struct {
	Enqueued, Requeued, DeadLettered int
}

// Reconcile repairs jobs whose task was lost (Phase 1 dispatcher pattern,
// D-24): a pending job older than pendingAfter, or a queued, running or
// retrying job not updated for staleAfter, is checked against Asynq. A
// missing task is enqueued again; an archived task fails the job.
func (r *Runner) Reconcile(ctx context.Context, pendingAfter, staleAfter time.Duration, limit int) (ReconcileStats, error) {
	var st ReconcileStats
	jobs, err := r.Store.Unfinished(ctx, pendingAfter, limit)
	if err != nil {
		return st, err
	}
	for _, j := range jobs {
		if j.State != StatePending && time.Since(j.UpdatedAt) < staleAfter {
			continue
		}
		info, err := r.Inspector.GetTaskInfo(j.Queue, TaskID(j.ID))
		switch {
		case errors.Is(err, asynq.ErrTaskNotFound) || errors.Is(err, asynq.ErrQueueNotFound):
			wasPending := j.State == StatePending
			if ok, err := r.Store.Requeue(ctx, j.ID); err != nil || !ok {
				continue
			}
			if err := r.Enqueue(ctx, j); err != nil {
				return st, err
			}
			if wasPending {
				st.Enqueued++
			} else {
				st.Requeued++
			}
		case err != nil:
			return st, fmt.Errorf("inspecting task of AI job %d: %w", j.ID, err)
		case info.State == asynq.TaskStateArchived:
			if err := r.Store.FailLost(ctx, j.ID, "task archived in the dead-letter queue: "+info.LastErr); err != nil {
				return st, err
			}
			st.DeadLettered++
		case j.State == StatePending:
			_ = r.Store.MarkQueued(ctx, j.ID) // the task exists
		}
	}
	return st, nil
}

// RunReconciler reconciles every interval until ctx is canceled.
func (r *Runner) RunReconciler(ctx context.Context, interval, staleAfter time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		st, err := r.Reconcile(ctx, 2*interval, staleAfter, 200)
		if err != nil && ctx.Err() == nil {
			r.Logger.Error("AI job reconciliation failed", "error", err)
		} else if st != (ReconcileStats{}) {
			r.Logger.Info("AI jobs reconciled", "enqueued", st.Enqueued, "requeued", st.Requeued, "dead_lettered", st.DeadLettered)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Get returns a job (with Submit and Events, the API's view of jobs).
func (r *Runner) Get(ctx context.Context, id int64) (Job, error) { return r.Store.Get(ctx, id) }

// Events returns a job's events after seq.
func (r *Runner) Events(ctx context.Context, id int64, after int) ([]Event, error) {
	return r.Store.Events(ctx, id, after)
}
