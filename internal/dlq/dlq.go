// Package dlq inspects the dead-letter queue: the crawl tasks Asynq has
// archived (after their last attempt, or at once for a permanent failure),
// each joined with its PostgreSQL crawl URL row (D-24, D-37, O-3).
//
// Listing (List, Write) is strictly read-only: it lists archived tasks with
// the Asynq inspector and reads crawl URL rows, and never changes either.
// Retry (retry.go) is the one operation that changes them: an explicit admin
// retry of a single eligible entry (D-31, D-58).
//
// It shows the tasks Asynq still retains (archived tasks are deleted after
// 90 days, and at most 10,000 are kept), not the complete history of
// PostgreSQL failures (D-57).
//
// PostgreSQL is the source of truth, so every entry says whether the row
// agrees with the archived task. The verdict comes from the row's state and
// the task ID only: the two error messages are shown but not compared, since
// they are legitimately worded differently (the dispatcher's reason wraps
// Asynq's error, for example).
//
//	failed   consistent: the URL failed and its task is archived
//	queued   awaiting reconciliation: the task was archived without the
//	         handler marking the row (a worker killed on its final attempt,
//	         R-11); the dispatcher marks it failed once the row is older
//	         than DISPATCH_STALE_AFTER
//	done     stale task: the URL was completed by another run; the archived
//	         task is left over and must never be retried (D-31)
//	pending  unexpected: the row waits for the dispatcher, which creates a
//	         new task only once this one is gone
//	missing  no crawl URL row for the task
package dlq

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/hibiken/asynq"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

// Inspector is the read-only part of *asynq.Inspector the DLQ listing uses.
type Inspector interface {
	Queues() ([]string, error)
	GetQueueInfo(queue string) (*asynq.QueueInfo, error)
	ListArchivedTasks(queue string, opts ...asynq.ListOption) ([]*asynq.TaskInfo, error)
}

// Store is the read-only part of *store.Store the DLQ listing uses.
type Store interface {
	GetCrawlURL(ctx context.Context, id int64) (store.CrawlURL, error)
}

// Page size limits.
const (
	DefaultPageSize = 20
	MaxPageSize     = 100
)

// Status says how an archived task's PostgreSQL row relates to it.
type Status string

// Statuses; see the package documentation.
const (
	Consistent             Status = "consistent"
	AwaitingReconciliation Status = "awaiting-reconciliation"
	StaleTask              Status = "stale-task"
	UnexpectedState        Status = "unexpected-state"
	MissingRow             Status = "missing-row"
	UnreadableTask         Status = "unreadable-task"
)

// Entry is one archived crawl task and its crawl URL row.
type Entry struct {
	Queue        string // queue.Name or queue.BrowserName
	TaskID       string
	CrawlURLID   int64 // 0 if the task is unreadable
	Retried      int   // retries before the last run; attempts = Retried+1
	MaxRetry     int
	LastErr      string
	LastFailedAt time.Time
	Row          *store.CrawlURL // nil if missing or the task is unreadable
	Status       Status
	Note         string // explains any status other than Consistent
}

// Attempts is the number of runs the task had.
func (e Entry) Attempts() int { return e.Retried + 1 }

// MaxAttempts is the number of runs the task was allowed.
func (e Entry) MaxAttempts() int { return e.MaxRetry + 1 }

// Page is one page of the dead-letter queue.
type Page struct {
	Total    int // archived tasks in the queue
	Page     int // 1-based
	PageSize int
	Entries  []Entry
}

// Pages is the number of pages for Total entries.
func (p Page) Pages() int { return (p.Total + p.PageSize - 1) / p.PageSize }

// List returns one page (1-based) of the archived tasks of the crawl queues
// (queue.Names: plain-HTTP tasks first, then browser tasks; each oldest
// archived first), with their crawl URL rows. A missing queue has no
// entries. A task whose row is missing or whose payload cannot be read is
// still listed, with its status; a database or Redis failure is an error.
func List(ctx context.Context, insp Inspector, st Store, page, pageSize int) (Page, error) {
	if page < 1 || pageSize < 1 || pageSize > MaxPageSize {
		return Page{}, fmt.Errorf("dlq: invalid page %d or page size %d (1-%d)", page, pageSize, MaxPageSize)
	}
	p := Page{Page: page, PageSize: pageSize}
	// Asynq creates a queue with its first task. GetQueueInfo does not
	// return asynq.ErrQueueNotFound for a missing queue, so look first.
	names, err := insp.Queues()
	if err != nil {
		return Page{}, fmt.Errorf("dlq: listing queues: %w", err)
	}
	type archived struct {
		queue string
		n     int
	}
	var queues []archived
	for _, q := range queue.Names {
		if !slices.Contains(names, q) {
			continue
		}
		info, err := insp.GetQueueInfo(q)
		if err != nil {
			return Page{}, fmt.Errorf("dlq: reading queue %q: %w", q, err)
		}
		if info.Archived > 0 {
			queues = append(queues, archived{q, info.Archived})
			p.Total += info.Archived
		}
	}
	// The page is the range [start, end) of the queues' tasks one after the other.
	start, end, base := (page-1)*pageSize, page*pageSize, 0
	for _, q := range queues {
		lo, hi := max(start-base, 0), min(end-base, q.n)
		base += q.n
		if lo >= hi {
			continue
		}
		tasks, err := archivedRange(insp, q.queue, lo, hi, pageSize)
		if err != nil {
			return Page{}, err
		}
		for _, t := range tasks {
			e, err := entry(ctx, st, t)
			if err != nil {
				return Page{}, err
			}
			p.Entries = append(p.Entries, e)
		}
	}
	return p, nil
}

// listArchived reads one Asynq page of a queue's archived tasks (a variable
// so tests can page without Asynq's opaque list options).
var listArchived = func(insp Inspector, q string, page, pageSize int) ([]*asynq.TaskInfo, error) {
	return insp.ListArchivedTasks(q, asynq.Page(page), asynq.PageSize(pageSize))
}

// archivedRange returns the archived tasks [lo, hi) of one queue, reading
// the (at most two) Asynq pages of pageSize that hold them.
func archivedRange(insp Inspector, q string, lo, hi, pageSize int) ([]*asynq.TaskInfo, error) {
	first, last := lo/pageSize+1, (hi-1)/pageSize+1
	var tasks []*asynq.TaskInfo
	for pg := first; pg <= last; pg++ {
		got, err := listArchived(insp, q, pg, pageSize)
		if errors.Is(err, asynq.ErrQueueNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("dlq: listing archived tasks of queue %q: %w", q, err)
		}
		tasks = append(tasks, got...)
	}
	from := lo - (first-1)*pageSize
	to := min(hi-(first-1)*pageSize, len(tasks))
	if from >= to {
		return nil, nil
	}
	return tasks[from:to], nil
}

func entry(ctx context.Context, st Store, t *asynq.TaskInfo) (Entry, error) {
	e := Entry{Queue: t.Queue, TaskID: t.ID, Retried: t.Retried, MaxRetry: t.MaxRetry, LastErr: t.LastErr, LastFailedAt: t.LastFailedAt}
	id, err := queue.ParseTask(asynq.NewTask(t.Type, t.Payload))
	if err != nil {
		e.Status, e.Note = UnreadableTask, "not a readable crawl task: "+err.Error()
		return e, nil
	}
	e.CrawlURLID = id
	if want := queue.TaskID(id); t.ID != want {
		e.Note = fmt.Sprintf("task ID %q does not match its crawl URL (want %q); ", t.ID, want)
	}
	row, err := st.GetCrawlURL(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		e.Status = MissingRow
		e.Note += fmt.Sprintf("crawl URL %d does not exist in PostgreSQL", id)
		return e, nil
	}
	if err != nil {
		return Entry{}, fmt.Errorf("dlq: %w", err)
	}
	e.Row = &row
	switch row.State {
	case store.StateFailed:
		e.Status = Consistent
	case store.StateQueued:
		e.Status = AwaitingReconciliation
		e.Note += "the row is still queued although its task is archived (for example a worker killed on its " +
			"final attempt); the dispatcher marks it failed once it is older than DISPATCH_STALE_AFTER"
	case store.StateDone:
		e.Status = StaleTask
		e.Note += "the URL was completed by another run; this archived task is left over and must not be retried"
	default:
		e.Status = UnexpectedState
		e.Note += fmt.Sprintf("the row is %s, which an archived task should never leave it in", row.State)
	}
	e.Note = strings.TrimSuffix(e.Note, "; ")
	if e.Status == Consistent && e.Note != "" {
		e.Status = UnexpectedState
	}
	return e, nil
}

// Write prints a page for people: a summary line, then each entry.
func Write(w io.Writer, p Page) error {
	var b strings.Builder
	switch {
	case p.Total == 0:
		fmt.Fprintf(&b, "dead-letter queue is empty: no archived tasks in queues %s\n", queueList())
	case len(p.Entries) == 0:
		fmt.Fprintf(&b, "dead-letter queue: %d archived task(s); page %d is past the last page (last page %d, page size %d)\n",
			p.Total, p.Page, p.Pages(), p.PageSize)
	default:
		first := (p.Page-1)*p.PageSize + 1
		fmt.Fprintf(&b, "dead-letter queue: %d archived task(s) in queues %s; showing %d-%d (page %d of %d), oldest archived first\n",
			p.Total, queueList(), first, first+len(p.Entries)-1, p.Page, p.Pages())
	}
	discrepancies := 0
	for _, e := range p.Entries {
		b.WriteString("\n")
		if e.CrawlURLID > 0 {
			fmt.Fprintf(&b, "crawl URL %d  task %s", e.CrawlURLID, e.TaskID)
		} else {
			fmt.Fprintf(&b, "task %s", e.TaskID)
		}
		if e.Queue == queue.BrowserName {
			fmt.Fprintf(&b, "  (queue %s)", e.Queue)
		}
		b.WriteString("\n")
		if e.Row != nil {
			fmt.Fprintf(&b, "  url          %s\n", e.Row.URL)
			fmt.Fprintf(&b, "  crawl        %d (site %s)\n", e.Row.CrawlID, e.Row.Site)
		}
		fmt.Fprintf(&b, "  attempts     %d of %d (retried %d, retry limit %d)\n", e.Attempts(), e.MaxAttempts(), e.Retried, e.MaxRetry)
		if !e.LastFailedAt.IsZero() {
			fmt.Fprintf(&b, "  archived     %s\n", e.LastFailedAt.UTC().Format(time.RFC3339))
		}
		fmt.Fprintf(&b, "  last error   %s\n", orNone(e.LastErr))
		if e.Row != nil {
			fmt.Fprintf(&b, "  postgres     %s: %s\n", e.Row.State, orNone(e.Row.LastError))
		}
		fmt.Fprintf(&b, "  consistency  %s\n", e.Status)
		if e.Status != Consistent {
			discrepancies++
			fmt.Fprintf(&b, "  DISCREPANCY  %s\n", e.Note)
		}
	}
	if discrepancies > 0 {
		fmt.Fprintf(&b, "\n%d of %d entries on this page have a DISCREPANCY (state, task ID or payload)\n", discrepancies, len(p.Entries))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

// queueList is the crawl queues for people: "crawl, crawl-browser".
func queueList() string { return strings.Join(queue.Names, ", ") }
