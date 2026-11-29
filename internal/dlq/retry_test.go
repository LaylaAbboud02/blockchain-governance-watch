package dlq

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hibiken/asynq"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/production"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

// retryFakes records every call in order.
type retryFakes struct {
	calls []string

	task    *asynq.TaskInfo
	taskErr error
	delErr  error
	enqErr  error

	row        store.CrawlURL
	rowErr     error
	stopped    bool
	stopErr    error
	requeueErr error

	enqueued []asynq.Option
}

func (f *retryFakes) GetTaskInfo(_, id string) (*asynq.TaskInfo, error) {
	f.calls = append(f.calls, "info "+id)
	return f.task, f.taskErr
}

func (f *retryFakes) DeleteTask(_, id string) error {
	f.calls = append(f.calls, "delete "+id)
	return f.delErr
}

func (f *retryFakes) EnqueueContext(_ context.Context, t *asynq.Task, opts ...asynq.Option) (*asynq.TaskInfo, error) {
	id, err := queue.ParseTask(t)
	f.calls = append(f.calls, fmt.Sprintf("enqueue %d %v", id, err))
	f.enqueued = opts
	return &asynq.TaskInfo{}, f.enqErr
}

func (f *retryFakes) GetCrawlURL(_ context.Context, id int64) (store.CrawlURL, error) {
	f.calls = append(f.calls, fmt.Sprintf("row %d", id))
	return f.row, f.rowErr
}

func (f *retryFakes) ActiveSiteStop(_ context.Context, site string) (store.SiteStop, bool, error) {
	f.calls = append(f.calls, "stop "+site)
	return store.SiteStop{Kind: "manual", Reason: "testing"}, f.stopped, f.stopErr
}

func (f *retryFakes) RequeueFailed(_ context.Context, id int64) (store.Requeued, error) {
	f.calls = append(f.calls, fmt.Sprintf("requeue %d", id))
	return store.Requeued{CrawlID: 7, PreviousError: "HTTP 404"}, f.requeueErr
}

// eligible is an archived task for crawl URL 5 with a failed row on the
// local demo fixture site.
func eligible() *retryFakes {
	t := archivedTask(5, 3, 3, "gave up after 4 attempts: HTTP 503")
	return &retryFakes{task: t, row: store.CrawlURL{ID: 5, CrawlID: 7, Site: production.DemoFixtureName,
		URL: production.DemoFixtureSeedURL + "9/", State: store.StateFailed, LastError: "HTTP 404"}}
}

func retryOpts(t *testing.T) RetryOptions {
	t.Helper()
	reg, err := production.Registry()
	if err != nil {
		t.Fatal(err)
	}
	return RetryOptions{Registry: reg, MaxRetry: 3, TaskTimeouts: queue.NewTaskTimeouts(time.Minute, time.Minute)}
}

func TestRetryEligibleEntry(t *testing.T) {
	f := eligible()
	r, err := Retry(context.Background(), f, f, f, retryOpts(t), 5)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"info crawl-url-5", "row 5", "stop " + production.DemoFixtureName, "requeue 5", "delete crawl-url-5", "enqueue 5 <nil>"}
	if strings.Join(f.calls, "|") != strings.Join(want, "|") {
		t.Errorf("calls = %v\nwant    %v", f.calls, want)
	}
	if len(f.enqueued) != len(queue.EnqueueOptions(5, queue.Name, 3, time.Minute)) {
		t.Errorf("enqueue options = %v, want the dispatcher's", f.enqueued)
	}
	if r.CrawlURLID != 5 || r.CrawlID != 7 || r.Site != production.DemoFixtureName || r.Attempts != 4 ||
		r.PreviousError != "HTTP 404" || r.ArchivedError != "gave up after 4 attempts: HTTP 503" {
		t.Errorf("result = %+v", r)
	}
}

// TestRetryRefusals: every ineligible entry is refused with ErrNotEligible
// before any change (no requeue, delete or enqueue).
func TestRetryRefusals(t *testing.T) {
	cases := map[string]struct {
		edit func(*retryFakes)
		want string
	}{
		"no task":            {func(f *retryFakes) { f.taskErr = fmt.Errorf("asynq: %w", asynq.ErrTaskNotFound) }, "no task crawl-url-5"},
		"no queue":           {func(f *retryFakes) { f.taskErr = fmt.Errorf("asynq: %w", asynq.ErrQueueNotFound) }, "no task crawl-url-5"},
		"task pending":       {func(f *retryFakes) { f.task.State = asynq.TaskStatePending }, "is pending, not archived"},
		"task retrying":      {func(f *retryFakes) { f.task.State = asynq.TaskStateRetry }, "is retry, not archived"},
		"task ID mismatch":   {func(f *retryFakes) { f.task.ID = "crawl-url-6" }, "does not match"},
		"payload other URL":  {func(f *retryFakes) { f.task.Payload = []byte(`{"crawl_url_id":6}`) }, "not a readable crawl task for this URL"},
		"unreadable payload": {func(f *retryFakes) { f.task.Payload = []byte("{") }, "not a readable crawl task"},
		"other task type":    {func(f *retryFakes) { f.task.Type = "other" }, "not a readable crawl task"},
		"missing row": {func(f *retryFakes) {
			f.rowErr = fmt.Errorf("crawl URL 5: %w", store.ErrNotFound)
		}, "no crawl URL row"},
		"row queued":  {func(f *retryFakes) { f.row.State = store.StateQueued }, "row is queued, not failed"},
		"row pending": {func(f *retryFakes) { f.row.State = store.StatePending }, "row is pending, not failed"},
		"row done":    {func(f *retryFakes) { f.row.State = store.StateDone }, "done URLs are never retried"},
		"real site bips.dev": {func(f *retryFakes) {
			f.row.Site, f.row.URL = "bips", "https://bips.dev/32/"
		}, `site "bips" is a real site; admin retry of real-site jobs is not authorized`},
		"unknown site": {func(f *retryFakes) { f.row.Site = "nowhere" }, `unknown site "nowhere"`},
		"stopped site": {func(f *retryFakes) { f.stopped = true }, "is stopped (manual: testing); resume it first"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := eligible()
			c.edit(f)
			_, err := Retry(context.Background(), f, f, f, retryOpts(t), 5)
			if !errors.Is(err, ErrNotEligible) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want not eligible: %q", err, c.want)
			}
			for _, call := range f.calls {
				if strings.HasPrefix(call, "requeue") || strings.HasPrefix(call, "delete") || strings.HasPrefix(call, "enqueue") {
					t.Errorf("refused retry still called %q (calls %v)", call, f.calls)
				}
			}
		})
	}
	if _, err := Retry(context.Background(), eligible(), eligible(), eligible(), retryOpts(t), 0); !errors.Is(err, ErrNotEligible) {
		t.Errorf("ID 0: err = %v", err)
	}
}

// TestRetryLosesTheRaceForTheRow: the guarded transition decides; if another
// retry (or a stop) got there first, nothing in the queue is touched.
func TestRetryLosesTheRaceForTheRow(t *testing.T) {
	for _, e := range []error{
		fmt.Errorf("crawl URL 5 is queued: %w", store.ErrNotFailed),
		fmt.Errorf(`site "x": %w`, store.ErrSiteStopped),
	} {
		f := eligible()
		f.requeueErr = e
		if _, err := Retry(context.Background(), f, f, f, retryOpts(t), 5); !errors.Is(err, ErrNotEligible) {
			t.Errorf("%v: err = %v, want not eligible", e, err)
		}
		if last := f.calls[len(f.calls)-1]; last != "requeue 5" {
			t.Errorf("%v: calls after the refused transition: %v", e, f.calls)
		}
	}
}

// TestRetryInterrupted: a failure after the PostgreSQL transition is
// reported (not as ErrNotEligible) and says how the job is recovered.
func TestRetryInterrupted(t *testing.T) {
	boom := errors.New("redis down")

	f := eligible()
	f.delErr = boom
	_, err := Retry(context.Background(), f, f, f, retryOpts(t), 5)
	if !errors.Is(err, boom) || errors.Is(err, ErrNotEligible) || !strings.Contains(err.Error(), "marks it failed again") {
		t.Errorf("delete failure: err = %v", err)
	}
	if strings.Contains(strings.Join(f.calls, "|"), "enqueue") {
		t.Errorf("enqueued after a failed delete: %v", f.calls)
	}

	f = eligible()
	f.enqErr = boom
	if _, err := Retry(context.Background(), f, f, f, retryOpts(t), 5); !errors.Is(err, boom) ||
		!strings.Contains(err.Error(), "the dispatcher enqueues it") {
		t.Errorf("enqueue failure: err = %v", err)
	}

	// The archived task already gone (for example a retry interrupted after
	// its delete, then reconciled): the fresh task is still created.
	f = eligible()
	f.delErr = fmt.Errorf("asynq: %w", asynq.ErrTaskNotFound)
	if _, err := Retry(context.Background(), f, f, f, retryOpts(t), 5); err != nil {
		t.Errorf("missing archived task at delete: %v", err)
	}
}

func TestRetryStoreErrorsAreNotRefusals(t *testing.T) {
	boom := errors.New("db down")
	for name, edit := range map[string]func(*retryFakes){
		"task lookup": func(f *retryFakes) { f.taskErr = boom },
		"row":         func(f *retryFakes) { f.rowErr = boom },
		"stop":        func(f *retryFakes) { f.stopErr = boom },
		"requeue":     func(f *retryFakes) { f.requeueErr = boom },
	} {
		f := eligible()
		edit(f)
		if _, err := Retry(context.Background(), f, f, f, retryOpts(t), 5); !errors.Is(err, boom) || errors.Is(err, ErrNotEligible) {
			t.Errorf("%s: err = %v, want the failure itself", name, err)
		}
	}
}
