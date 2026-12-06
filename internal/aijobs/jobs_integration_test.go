//go:build integration

package aijobs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.RunSerialized(m)) }

type env struct {
	runner *Runner
	pool   *pgxpool.Pool
	insp   *asynq.Inspector
}

func newEnv(t *testing.T) env {
	t.Helper()
	pool := testenv.ResetDatabase(t)
	redis := testenv.ResetRedis(t)
	client := asynq.NewClient(redis)
	insp := asynq.NewInspector(redis)
	t.Cleanup(func() { _ = client.Close(); _ = insp.Close() })
	r := &Runner{Store: NewStore(pool), Client: client, Inspector: insp,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Policy: queue.RetryPolicy{Base: time.Second}}
	return env{runner: r, pool: pool, insp: insp}
}

func taskFor(id int64) *asynq.Task {
	b, _ := json.Marshal(payload{JobID: id})
	return asynq.NewTask(TaskType, b)
}

func (e env) submit(t *testing.T, kind string, maxAttempts int, dedupe string) int64 {
	t.Helper()
	id, created, err := e.runner.Submit(context.Background(), NewJob{Kind: kind, Queue: QueueIndex,
		Payload: map[string]int{"n": 1}, MaxAttempts: maxAttempts, DedupeKey: dedupe})
	if err != nil || !created {
		t.Fatalf("Submit: %d %v %v", id, created, err)
	}
	return id
}

func (e env) state(t *testing.T, id int64) Job {
	t.Helper()
	j, err := e.runner.Store.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestJobLifecycle(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	calls := 0
	e.runner.Register("ok", func(ctx context.Context, j Job, p *Progress) (any, error) {
		calls++
		if err := p.Emit(ctx, "stage", map[string]string{"name": "embedding"}); err != nil {
			return nil, err
		}
		return map[string]int{"chunks": 3}, nil
	})

	id := e.submit(t, "ok", 3, "ok-1")
	if again, created, err := e.runner.Submit(ctx, NewJob{Kind: "ok", Queue: QueueIndex, Payload: 1, MaxAttempts: 3, DedupeKey: "ok-1"}); err != nil || created || again != id {
		t.Fatalf("duplicate submit: %d %v %v", again, created, err)
	}
	if info, err := e.insp.GetTaskInfo(QueueIndex, TaskID(id)); err != nil || info.State != asynq.TaskStatePending {
		t.Fatalf("task: %v %v", info, err)
	}
	if j := e.state(t, id); j.State != StateQueued {
		t.Fatalf("state after submit %s", j.State)
	}
	if err := e.runner.ProcessTask(ctx, taskFor(id)); err != nil {
		t.Fatal(err)
	}
	// A duplicate delivery after success runs nothing.
	if err := e.runner.ProcessTask(ctx, taskFor(id)); err != nil || calls != 1 {
		t.Fatalf("duplicate delivery: %v, %d calls", err, calls)
	}
	j := e.state(t, id)
	if j.State != StateSucceeded || j.Attempts != 1 || string(j.Result) != `{"chunks": 3}` {
		t.Errorf("job %+v", j)
	}
	evs, err := e.runner.Store.Events(ctx, id, 0)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for i, ev := range evs {
		if ev.Seq != i+1 {
			t.Errorf("event %d has seq %d", i, ev.Seq)
		}
		kinds = append(kinds, ev.Kind)
	}
	if want := "queued,started,stage,succeeded"; join(kinds) != want {
		t.Errorf("events %v, want %s", kinds, want)
	}
}

func join(s []string) string {
	out := ""
	for i, x := range s {
		if i > 0 {
			out += ","
		}
		out += x
	}
	return out
}

func TestRetryableThenFinalFailure(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.runner.Register("flaky", func(context.Context, Job, *Progress) (any, error) {
		return nil, &ai.Error{Class: ai.ClassRateLimited, Status: 429, RetryAfter: 30 * time.Second}
	})
	id := e.submit(t, "flaky", 2, "")
	err := e.runner.ProcessTask(ctx, taskFor(id))
	var ra *queue.RetryAfterError
	// A rate-limited retry waits at least the one-minute window, even when
	// Retry-After is shorter.
	if !errors.As(err, &ra) || ra.After != RateLimitWindow {
		t.Fatalf("first attempt: %v; want a Retry-After error of the rate-limit window", err)
	}
	if d := e.runner.RetryDelay(0, err, nil); d < RateLimitWindow {
		t.Errorf("retry delay %v shorter than the rate-limit window", d)
	}
	if j := e.state(t, id); j.State != StateRetrying || j.ErrorClass != "rate_limited" {
		t.Fatalf("after attempt 1: %+v", j)
	}
	err = e.runner.ProcessTask(ctx, taskFor(id))
	if !errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("last attempt: %v; want SkipRetry", err)
	}
	if j := e.state(t, id); j.State != StateFailed || j.Attempts != 2 {
		t.Errorf("after attempt 2: %+v", j)
	}
}

func TestPermanentErrorsAreNotRetried(t *testing.T) {
	e := newEnv(t)
	for _, class := range []ai.Class{ai.ClassAuth, ai.ClassCredits, ai.ClassBudget, ai.ClassInvalid, ai.ClassPolicy} {
		e.runner.Register(string(class), func(context.Context, Job, *Progress) (any, error) {
			return nil, &ai.Error{Class: class}
		})
		id := e.submit(t, string(class), 5, "")
		if err := e.runner.ProcessTask(context.Background(), taskFor(id)); !errors.Is(err, asynq.SkipRetry) {
			t.Errorf("%s: %v; want SkipRetry", class, err)
		}
		if j := e.state(t, id); j.State != StateFailed || j.Attempts != 1 || j.ErrorClass != string(class) {
			t.Errorf("%s: %+v", class, j)
		}
	}
}

func TestCancellation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.runner.Register("long", func(ctx context.Context, j Job, p *Progress) (any, error) {
		if err := e.runner.Store.RequestCancel(ctx, j.ID); err != nil { // cancel while running
			return nil, err
		}
		return nil, p.CheckCanceled(ctx)
	})
	id := e.submit(t, "long", 3, "")
	if err := e.runner.ProcessTask(ctx, taskFor(id)); err != nil {
		t.Fatal(err)
	}
	if j := e.state(t, id); j.State != StateCanceled {
		t.Errorf("running job after cancel: %s", j.State)
	}
	// A queued job is canceled at once and never runs.
	id2 := e.submit(t, "long", 3, "")
	if err := e.runner.Store.RequestCancel(ctx, id2); err != nil {
		t.Fatal(err)
	}
	if err := e.runner.ProcessTask(ctx, taskFor(id2)); err != nil {
		t.Fatal(err)
	}
	if j := e.state(t, id2); j.State != StateCanceled || j.Attempts != 0 {
		t.Errorf("queued job after cancel: %+v", j)
	}
}

func TestReconcileRecoversLostAndDeadLetteredTasks(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	// A job whose task was never enqueued (the API crashed in between).
	lost, _, err := e.runner.Store.Submit(ctx, NewJob{Kind: "k", Queue: QueueQuery, Payload: 1, MaxAttempts: 2})
	if err != nil {
		t.Fatal(err)
	}
	// A running job whose worker died and whose task is gone.
	stuck := e.submit(t, "k", 2, "")
	if err := e.insp.DeleteTask(QueueIndex, TaskID(stuck)); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := e.runner.Store.Claim(ctx, stuck); err != nil || !ok {
		t.Fatal(err)
	}
	// A job whose task is archived in the dead-letter queue.
	dead := e.submit(t, "k", 2, "")
	if err := e.insp.ArchiveTask(QueueIndex, TaskID(dead)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE ai_jobs SET updated_at = now() - interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	st, err := e.runner.Reconcile(ctx, time.Second, 10*time.Minute, 100)
	if err != nil {
		t.Fatal(err)
	}
	if st.Enqueued != 1 || st.Requeued != 1 || st.DeadLettered != 1 {
		t.Errorf("stats %+v", st)
	}
	for _, id := range []int64{lost, stuck} {
		if j := e.state(t, id); j.State != StateQueued {
			t.Errorf("job %d: %s", id, j.State)
		}
	}
	if _, err := e.insp.GetTaskInfo(QueueQuery, TaskID(lost)); err != nil {
		t.Errorf("lost job's task: %v", err)
	}
	if j := e.state(t, dead); j.State != StateFailed || j.ErrorClass != "dead_letter" {
		t.Errorf("dead-lettered job: %+v", j)
	}
}

// A failed job (for example one that exhausted its retries on 429s) is reset
// and re-enqueued by SubmitOrReset; a queued job is left alone.
func TestSubmitOrResetResubmitsFailedJobs(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.runner.Register("limited", func(context.Context, Job, *Progress) (any, error) {
		return nil, &ai.Error{Class: ai.ClassRateLimited, Status: 429}
	})
	nj := NewJob{Kind: "limited", Queue: QueueIndex, Payload: map[string]int{"n": 1}, MaxAttempts: 1, DedupeKey: "limited-1"}
	id, created, reset, err := e.runner.SubmitOrReset(ctx, nj)
	if err != nil || !created || reset {
		t.Fatalf("first submit: %v %v %v", created, reset, err)
	}
	if again, created, reset, err := e.runner.SubmitOrReset(ctx, nj); err != nil || created || reset || again != id {
		t.Fatalf("queued job resubmitted: %v %v %v", created, reset, err)
	}
	_ = e.runner.ProcessTask(ctx, taskFor(id))
	if j := e.state(t, id); j.State != StateFailed {
		t.Fatalf("after the last attempt: %+v", j)
	}
	again, created, reset, err := e.runner.SubmitOrReset(ctx, nj)
	if err != nil || created || !reset || again != id {
		t.Fatalf("failed job not reset: %v %v %v", created, reset, err)
	}
	if j := e.state(t, id); j.State != StateQueued || j.Attempts != 0 {
		t.Errorf("after reset: %+v", j)
	}
	if info, err := e.insp.GetTaskInfo(QueueIndex, TaskID(id)); err != nil || info.State != asynq.TaskStatePending {
		t.Errorf("re-enqueued task: %+v %v", info, err)
	}
}
