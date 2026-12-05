// Package aijobs runs AI work as durable jobs (D-91): PostgreSQL (ai_jobs,
// ai_job_events) is the source of truth, Asynq carries the job ID on queue
// ai-index or ai-query, and every state change is guarded by the expected
// current state, so a duplicate or late task never runs a job twice
// concurrently and never overwrites a finished one. The budget ledger
// (ai_usage) lives here too.
package aijobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Queues.
const (
	QueueIndex = "ai-index"
	QueueQuery = "ai-query"
)

// Job states.
const (
	StatePending   = "pending"
	StateQueued    = "queued"
	StateRunning   = "running"
	StateRetrying  = "retrying"
	StateSucceeded = "succeeded"
	StateFailed    = "failed"
	StateCanceled  = "canceled"
)

// ErrNotFound is returned for an unknown job.
var ErrNotFound = errors.New("AI job not found")

// Job is one row of ai_jobs.
type Job struct {
	ID              int64
	Kind            string
	Queue           string
	State           string
	Payload         json.RawMessage
	Result          json.RawMessage
	Error           string
	ErrorClass      string
	Attempts        int
	MaxAttempts     int
	CreatedBy       string
	CancelRequested bool
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// Event is one progress event of a job.
type Event struct {
	Seq       int
	Kind      string
	Data      json.RawMessage
	CreatedAt time.Time
}

// Store reads and writes jobs.
type Store struct{ pool *pgxpool.Pool }

// NewStore returns a Store.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// NewJob describes a job to submit.
type NewJob struct {
	Kind        string
	Queue       string
	Payload     any
	MaxAttempts int
	// DedupeKey makes submission idempotent: a second job with the same key
	// is not created and the first one's ID is returned.
	DedupeKey string
	CreatedBy string
}

// Submit inserts a pending job. created is false when a job with the same
// dedupe key already exists; its ID is returned.
func (s *Store) Submit(ctx context.Context, j NewJob) (id int64, created bool, err error) {
	if j.Queue != QueueIndex && j.Queue != QueueQuery {
		return 0, false, fmt.Errorf("unknown queue %q", j.Queue)
	}
	payload, err := json.Marshal(j.Payload)
	if err != nil {
		return 0, false, fmt.Errorf("encoding job payload: %w", err)
	}
	var dedupe *string
	if j.DedupeKey != "" {
		dedupe = &j.DedupeKey
	}
	err = s.pool.QueryRow(ctx, `
		WITH ins AS (
			INSERT INTO ai_jobs (kind, queue, payload, max_attempts, dedupe_key, created_by)
			VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''))
			ON CONFLICT (dedupe_key) DO NOTHING
			RETURNING id)
		SELECT id, true FROM ins
		UNION ALL SELECT id, false FROM ai_jobs WHERE dedupe_key = $5 AND NOT EXISTS (SELECT 1 FROM ins)`,
		j.Kind, j.Queue, payload, j.MaxAttempts, dedupe, j.CreatedBy).Scan(&id, &created)
	if err != nil {
		return 0, false, fmt.Errorf("submitting AI job: %w", err)
	}
	if created {
		if err := s.Event(ctx, id, "queued", nil); err != nil {
			return id, created, err
		}
	}
	return id, created, nil
}

const jobColumns = `id, kind, queue, state, payload, result, coalesce(error, ''), coalesce(error_class, ''),
	attempts, max_attempts, coalesce(created_by, ''), cancel_requested, created_at, updated_at`

func scanJob(row pgx.Row) (Job, error) {
	var j Job
	err := row.Scan(&j.ID, &j.Kind, &j.Queue, &j.State, &j.Payload, &j.Result, &j.Error, &j.ErrorClass,
		&j.Attempts, &j.MaxAttempts, &j.CreatedBy, &j.CancelRequested, &j.CreatedAt, &j.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	return j, err
}

// Get returns a job.
func (s *Store) Get(ctx context.Context, id int64) (Job, error) {
	return scanJob(s.pool.QueryRow(ctx, `SELECT `+jobColumns+` FROM ai_jobs WHERE id = $1`, id))
}

// MarkQueued records that the job's task was enqueued (pending -> queued).
func (s *Store) MarkQueued(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE ai_jobs SET state = 'queued', updated_at = now()
		WHERE id = $1 AND state IN ('pending', 'retrying')`, id)
	return err
}

// Claim starts a run: a pending, queued or retrying job becomes running and
// its attempt count grows. ok is false when the job is running elsewhere,
// finished or canceled; a requested cancellation is applied here.
func (s *Store) Claim(ctx context.Context, id int64) (j Job, ok bool, err error) {
	if _, err := s.pool.Exec(ctx, `UPDATE ai_jobs SET state = 'canceled', finished_at = now(), updated_at = now()
		WHERE id = $1 AND cancel_requested AND state IN ('pending', 'queued', 'retrying')`, id); err != nil {
		return Job{}, false, err
	}
	j, err = scanJob(s.pool.QueryRow(ctx, `UPDATE ai_jobs
		SET state = 'running', attempts = attempts + 1, started_at = coalesce(started_at, now()), updated_at = now()
		WHERE id = $1 AND state IN ('pending', 'queued', 'retrying')
		RETURNING `+jobColumns, id))
	if errors.Is(err, ErrNotFound) {
		return Job{}, false, nil
	}
	if err != nil {
		return Job{}, false, fmt.Errorf("claiming AI job %d: %w", id, err)
	}
	return j, true, nil
}

// finish moves a running job to a final or retrying state.
func (s *Store) finish(ctx context.Context, id int64, state string, result any, errMsg, class string) error {
	var res []byte
	if result != nil {
		var err error
		if res, err = json.Marshal(result); err != nil {
			return fmt.Errorf("encoding job result: %w", err)
		}
	}
	tag, err := s.pool.Exec(ctx, `UPDATE ai_jobs SET state = $2, result = coalesce($3, result),
		error = NULLIF($4, ''), error_class = NULLIF($5, ''), updated_at = now(),
		finished_at = CASE WHEN $2 IN ('succeeded', 'failed', 'canceled') THEN now() END
		WHERE id = $1 AND state = 'running'`, id, state, res, errMsg, class)
	if err != nil {
		return fmt.Errorf("finishing AI job %d: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("AI job %d is no longer running", id)
	}
	return nil
}

// Succeed stores the result of a running job.
func (s *Store) Succeed(ctx context.Context, id int64, result any) error {
	if err := s.finish(ctx, id, StateSucceeded, result, "", ""); err != nil {
		return err
	}
	return s.Event(ctx, id, "succeeded", result)
}

// Retry records a retryable failure; the task will run again.
func (s *Store) Retry(ctx context.Context, id int64, cause error, class string) error {
	if err := s.finish(ctx, id, StateRetrying, nil, cause.Error(), class); err != nil {
		return err
	}
	return s.Event(ctx, id, "retrying", map[string]string{"error_class": class})
}

// Fail records a final failure.
func (s *Store) Fail(ctx context.Context, id int64, cause error, class string) error {
	if err := s.finish(ctx, id, StateFailed, nil, cause.Error(), class); err != nil {
		return err
	}
	return s.Event(ctx, id, "failed", map[string]string{"error_class": class, "error": cause.Error()})
}

// Canceled records that a running job stopped because cancellation was requested.
func (s *Store) Canceled(ctx context.Context, id int64) error {
	if err := s.finish(ctx, id, StateCanceled, nil, "", ""); err != nil {
		return err
	}
	return s.Event(ctx, id, "canceled", nil)
}

// RequestCancel cancels a job: a job that is not running stops at once, a
// running one at its next cancellation check.
func (s *Store) RequestCancel(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `UPDATE ai_jobs SET cancel_requested = true, updated_at = now(),
		state = CASE WHEN state IN ('pending', 'queued', 'retrying') THEN 'canceled' ELSE state END,
		finished_at = CASE WHEN state IN ('pending', 'queued', 'retrying') THEN now() ELSE finished_at END
		WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// CancelRequested reports whether a job should stop.
func (s *Store) CancelRequested(ctx context.Context, id int64) (bool, error) {
	var c bool
	err := s.pool.QueryRow(ctx, `SELECT cancel_requested FROM ai_jobs WHERE id = $1`, id).Scan(&c)
	return c, err
}

// Event appends a progress event (and marks the job as alive).
func (s *Store) Event(ctx context.Context, id int64, kind string, data any) error {
	payload := []byte("{}")
	if data != nil {
		var err error
		if payload, err = json.Marshal(data); err != nil {
			return fmt.Errorf("encoding event: %w", err)
		}
	}
	// The row lock serializes the events of one job; the INSERT is a separate
	// statement so its snapshot sees the event a concurrent writer committed.
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE ai_jobs SET updated_at = now() WHERE id = $1`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		_, err = tx.Exec(ctx, `INSERT INTO ai_job_events (job_id, seq, kind, data)
			SELECT $1, coalesce(max(seq), 0) + 1, $2, $3 FROM ai_job_events WHERE job_id = $1`, id, kind, payload)
		return err
	})
	if err != nil {
		return fmt.Errorf("recording event of AI job %d: %w", id, err)
	}
	return nil
}

// Events returns a job's events after seq, in order.
func (s *Store) Events(ctx context.Context, id int64, after int) ([]Event, error) {
	rows, err := s.pool.Query(ctx, `SELECT seq, kind, data, created_at FROM ai_job_events
		WHERE job_id = $1 AND seq > $2 ORDER BY seq`, id, after)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Event, error) {
		var e Event
		return e, r.Scan(&e.Seq, &e.Kind, &e.Data, &e.CreatedAt)
	})
}

// Unfinished returns jobs not finished and not updated for olderThan
// (lost or stuck tasks), oldest first.
func (s *Store) Unfinished(ctx context.Context, olderThan time.Duration, limit int) ([]Job, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+jobColumns+` FROM ai_jobs
		WHERE state IN ('pending', 'queued', 'running', 'retrying') AND updated_at < now() - $1::interval
		ORDER BY updated_at LIMIT $2`, olderThan.String(), limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Job, error) { return scanJob(r) })
}

// Requeue returns a lost running or queued job to queued (its task is
// enqueued again by the caller).
func (s *Store) Requeue(ctx context.Context, id int64) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE ai_jobs SET state = 'queued', updated_at = now()
		WHERE id = $1 AND state IN ('pending', 'queued', 'running', 'retrying')`, id)
	return tag.RowsAffected() == 1, err
}

// FailLost fails an unfinished job whose task is gone for good (archived in
// the dead-letter queue).
func (s *Store) FailLost(ctx context.Context, id int64, reason string) error {
	_, err := s.pool.Exec(ctx, `UPDATE ai_jobs SET state = 'failed', error = $2, error_class = 'dead_letter',
		finished_at = now(), updated_at = now() WHERE id = $1 AND state IN ('pending', 'queued', 'running', 'retrying')`, id, reason)
	return err
}

// Reset makes a failed or canceled job runnable again (pending, attempts
// and error cleared), for an operator who resubmits the same work. It
// returns false for a job in any other state.
func (s *Store) Reset(ctx context.Context, id int64) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE ai_jobs SET state = 'pending', attempts = 0, error = NULL, error_class = NULL,
		cancel_requested = false, result = NULL, started_at = NULL, finished_at = NULL, updated_at = now()
		WHERE id = $1 AND state IN ('failed', 'canceled')`, id)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	return true, s.Event(ctx, id, "resubmitted", nil)
}
