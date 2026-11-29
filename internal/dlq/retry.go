package dlq

import (
	"context"
	"errors"
	"fmt"

	"github.com/hibiken/asynq"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

// ErrNotEligible means a crawl URL may not be retried from the DLQ; nothing
// was changed.
var ErrNotEligible = errors.New("not eligible for retry")

// RetryInspector is the part of *asynq.Inspector an admin retry uses.
type RetryInspector interface {
	GetTaskInfo(queue, id string) (*asynq.TaskInfo, error)
	DeleteTask(queue, id string) error
}

// Enqueuer is the part of *asynq.Client an admin retry uses.
type Enqueuer interface {
	EnqueueContext(ctx context.Context, task *asynq.Task, opts ...asynq.Option) (*asynq.TaskInfo, error)
}

// RetryStore is the part of *store.Store an admin retry uses.
type RetryStore interface {
	GetCrawlURL(ctx context.Context, id int64) (store.CrawlURL, error)
	ActiveSiteStop(ctx context.Context, site string) (store.SiteStop, bool, error)
	RequeueFailed(ctx context.Context, id int64) (store.Requeued, error)
}

// RetryOptions configure an admin retry. MaxRetry and TaskTimeouts are the
// dispatcher's (CRAWL_MAX_RETRY, queue.NewTaskTimeouts), so the new task is
// like any other, in the queue of its site's fetch method.
type RetryOptions struct {
	Registry     *sites.Registry
	MaxRetry     int
	TaskTimeouts queue.TaskTimeouts
}

// Retried describes a crawl URL an admin retry put back into the queue.
type Retried struct {
	CrawlURLID    int64
	CrawlID       int64
	URL           string
	Site          string
	PreviousError string // the row's error before the retry
	ArchivedError string // the archived task's error
	Attempts      int    // attempts the archived task had
}

// Retry puts one explicitly selected dead-letter entry back into the queue
// (D-31, D-57, D-58). Only an archived task whose ID and payload name crawl
// URL id, whose PostgreSQL row is failed, on a local site with fetching
// enabled and no active stop, is eligible; anything else is refused with
// ErrNotEligible before any change. Real sites, bips.dev included, are
// always refused: an admin retry never authorizes live requests.
//
// The retry then (1) moves the row failed -> queued and reopens its crawl in
// one guarded transaction, (2) deletes the archived task and (3) enqueues a
// fresh task with the same ID and the normal retry budget. If it stops
// after (1) or (2), the job is not lost: reconciliation marks the row failed
// again while the archived task exists, or enqueues the missing task (D-24).
// A second retry of the same URL is refused, because its row is no longer
// failed and its task is no longer archived.
func Retry(ctx context.Context, insp RetryInspector, enq Enqueuer, st RetryStore, opts RetryOptions, id int64) (Retried, error) {
	if id <= 0 {
		return Retried{}, fmt.Errorf("%w: invalid crawl URL ID %d", ErrNotEligible, id)
	}
	if opts.Registry == nil || opts.MaxRetry < 0 || !opts.TaskTimeouts.Valid() {
		return Retried{}, fmt.Errorf("dlq: invalid retry options %+v", opts)
	}
	taskID := queue.TaskID(id)
	refuse := func(format string, args ...any) (Retried, error) {
		return Retried{}, fmt.Errorf("%w: crawl URL %d: %s", ErrNotEligible, id, fmt.Sprintf(format, args...))
	}

	// The task is in the queue of its site's method: look in each.
	var info *asynq.TaskInfo
	archivedIn := ""
	for _, q := range queue.Names {
		i, err := insp.GetTaskInfo(q, taskID)
		if errors.Is(err, asynq.ErrTaskNotFound) || errors.Is(err, asynq.ErrQueueNotFound) {
			continue
		}
		if err != nil {
			return Retried{}, fmt.Errorf("dlq: looking up task %s: %w", taskID, err)
		}
		info, archivedIn = i, q
		break
	}
	if info == nil {
		return refuse("no task %s in the dead-letter queue", taskID)
	}
	if info.State != asynq.TaskStateArchived {
		return refuse("task %s is %s, not archived", taskID, info.State)
	}
	if info.ID != taskID {
		return refuse("task ID %q does not match %q", info.ID, taskID)
	}
	if got, err := queue.ParseTask(asynq.NewTask(info.Type, info.Payload)); err != nil || got != id {
		return refuse("archived task %s is not a readable crawl task for this URL (payload crawl URL %d, %v)", taskID, got, err)
	}

	row, err := st.GetCrawlURL(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return refuse("no crawl URL row in PostgreSQL")
	}
	if err != nil {
		return Retried{}, fmt.Errorf("dlq: %w", err)
	}
	if row.State != store.StateFailed {
		return refuse("its PostgreSQL row is %s, not failed (%s)", row.State, stateHint(row.State))
	}
	site, ok := opts.Registry.Lookup(row.Site)
	switch {
	case !ok:
		return refuse("unknown site %q", row.Site)
	case !site.Local:
		return refuse("site %q is a real site; admin retry of real-site jobs is not authorized (D-58)", site.Name)
	case !site.FetchEnabled:
		return refuse("site %q has fetching disabled", site.Name)
	}
	if stop, stopped, err := st.ActiveSiteStop(ctx, site.Name); err != nil {
		return Retried{}, fmt.Errorf("dlq: checking the stop of site %q: %w", site.Name, err)
	} else if stopped {
		return refuse("site %q is stopped (%s: %s); resume it first", site.Name, stop.Kind, stop.Reason)
	}

	// (1) PostgreSQL: the guarded transition. It re-checks the state and
	// the stop under a row lock, so concurrent retries cannot both pass.
	req, err := st.RequeueFailed(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFailed), errors.Is(err, store.ErrSiteStopped), errors.Is(err, store.ErrNotFound):
		return refuse("%v", err)
	case err != nil:
		return Retried{}, fmt.Errorf("dlq: %w", err)
	}
	r := Retried{CrawlURLID: id, CrawlID: req.CrawlID, URL: row.URL, Site: site.Name,
		PreviousError: req.PreviousError, ArchivedError: info.LastErr, Attempts: info.Retried + 1}

	// (2) Remove the archived task, which holds the task ID.
	if err := insp.DeleteTask(archivedIn, taskID); err != nil && !errors.Is(err, asynq.ErrTaskNotFound) {
		return r, fmt.Errorf("dlq: crawl URL %d is queued but its archived task could not be deleted (%w); "+
			"the dispatcher marks it failed again after DISPATCH_STALE_AFTER, then it can be retried", id, err)
	}
	// (3) A fresh task, as the dispatcher would create it.
	task, err := queue.NewTask(id)
	if err == nil {
		q := queue.NameFor(site.Method)
		_, err = enq.EnqueueContext(ctx, task, queue.EnqueueOptions(id, q, opts.MaxRetry, opts.TaskTimeouts.For(q))...)
	}
	if err != nil {
		return r, fmt.Errorf("dlq: crawl URL %d is queued but its task could not be enqueued (%w); "+
			"the dispatcher enqueues it after DISPATCH_STALE_AFTER", id, err)
	}
	return r, nil
}

func stateHint(state string) string {
	switch state {
	case store.StateQueued:
		return "it is running or awaiting reconciliation"
	case store.StatePending:
		return "it is waiting for the dispatcher"
	case store.StateDone:
		return "it was completed; done URLs are never retried"
	}
	return "unexpected state"
}
