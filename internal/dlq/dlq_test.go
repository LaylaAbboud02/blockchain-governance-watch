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
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

type fakeInspector struct {
	noQueue     bool
	queuesErr   error
	archived    int
	tasks       []*asynq.TaskInfo
	infoErr     error
	listErr     error
	listCalls   int
	listOptions int
}

func (f *fakeInspector) Queues() ([]string, error) {
	if f.noQueue {
		return []string{"other"}, f.queuesErr
	}
	return []string{"other", queue.Name}, f.queuesErr
}

func (f *fakeInspector) GetQueueInfo(string) (*asynq.QueueInfo, error) {
	if f.infoErr != nil {
		return nil, f.infoErr
	}
	return &asynq.QueueInfo{Queue: queue.Name, Archived: f.archived}, nil
}

func (f *fakeInspector) ListArchivedTasks(_ string, opts ...asynq.ListOption) ([]*asynq.TaskInfo, error) {
	f.listCalls++
	f.listOptions = len(opts)
	return f.tasks, f.listErr
}

type fakeStore struct {
	rows map[int64]store.CrawlURL
	err  error
}

func (f fakeStore) GetCrawlURL(_ context.Context, id int64) (store.CrawlURL, error) {
	if f.err != nil {
		return store.CrawlURL{}, f.err
	}
	r, ok := f.rows[id]
	if !ok {
		return store.CrawlURL{}, fmt.Errorf("crawl URL %d: %w", id, store.ErrNotFound)
	}
	return r, nil
}

func archivedTask(id int64, retried, maxRetry int, lastErr string) *asynq.TaskInfo {
	return &asynq.TaskInfo{
		ID: queue.TaskID(id), Queue: queue.Name, Type: queue.TypeCrawlURL,
		Payload: fmt.Appendf(nil, `{"crawl_url_id":%d}`, id), State: asynq.TaskStateArchived,
		Retried: retried, MaxRetry: maxRetry, LastErr: lastErr,
		LastFailedAt: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC),
	}
}

func row(id int64, state, lastErr string) store.CrawlURL {
	return store.CrawlURL{ID: id, CrawlID: 7, Site: "bips-fixtures", URL: fmt.Sprintf("http://fixture-server:8080/%d/", id),
		State: state, LastError: lastErr}
}

func TestEmptyDLQ(t *testing.T) {
	for name, insp := range map[string]*fakeInspector{
		"no archived tasks":   {archived: 0},
		"queue never created": {noQueue: true, infoErr: errors.New("must not be called")},
	} {
		t.Run(name, func(t *testing.T) {
			p, err := List(context.Background(), insp, fakeStore{}, 1, DefaultPageSize)
			if err != nil || p.Total != 0 || len(p.Entries) != 0 {
				t.Fatalf("List = %+v, %v; want an empty page", p, err)
			}
			if insp.listCalls != 0 {
				t.Errorf("listed tasks of an empty queue")
			}
			var b strings.Builder
			if err := Write(&b, p); err != nil {
				t.Fatal(err)
			}
			if got := b.String(); got != "dead-letter queue is empty: no archived tasks in queues crawl, crawl-browser\n" {
				t.Errorf("output = %q", got)
			}
		})
	}
}

func TestStatusesAgainstPostgreSQL(t *testing.T) {
	insp := &fakeInspector{archived: 6, tasks: []*asynq.TaskInfo{
		archivedTask(1, 3, 3, "gave up after 4 attempts: HTTP 503"),
		archivedTask(2, 3, 3, "asynq: task lease expired"),
		archivedTask(3, 0, 3, "HTTP 404: skip retry for the task"),
		archivedTask(4, 1, 3, "x"),
		archivedTask(5, 3, 3, "y"),
		{ID: "crawl-url-x", Type: "other:type", Payload: []byte("{}"), Retried: 0, MaxRetry: 3, LastErr: "z"},
	}}
	st := fakeStore{rows: map[int64]store.CrawlURL{
		1: row(1, store.StateFailed, "gave up after 4 attempts: HTTP 503"),
		2: row(2, store.StateQueued, "fetch: timeout"),
		3: row(3, store.StateDone, ""),
		4: row(4, store.StatePending, ""),
		// 5 is missing
	}}
	p, err := List(context.Background(), insp, st, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if insp.listOptions != 2 {
		t.Errorf("ListArchivedTasks got %d options, want page and page size", insp.listOptions)
	}
	want := []Status{Consistent, AwaitingReconciliation, StaleTask, UnexpectedState, MissingRow, UnreadableTask}
	if len(p.Entries) != len(want) {
		t.Fatalf("%d entries, want %d", len(p.Entries), len(want))
	}
	for i, e := range p.Entries {
		if e.Status != want[i] {
			t.Errorf("entry %d (%s): status %s, want %s (%s)", i, e.TaskID, e.Status, want[i], e.Note)
		}
		if (e.Status == Consistent) != (e.Note == "") {
			t.Errorf("entry %d: status %s with note %q", i, e.Status, e.Note)
		}
	}
	if e := p.Entries[0]; e.CrawlURLID != 1 || e.Attempts() != 4 || e.MaxAttempts() != 4 || e.Row == nil || e.Row.CrawlID != 7 {
		t.Errorf("consistent entry = %+v", e)
	}
	if e := p.Entries[5]; e.CrawlURLID != 0 || e.Row != nil {
		t.Errorf("unreadable entry = %+v", e)
	}

	var b strings.Builder
	if err := Write(&b, p); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, s := range []string{
		`dead-letter queue: 6 archived task(s) in queues crawl, crawl-browser; showing 1-6 (page 1 of 1), oldest archived first`,
		"crawl URL 1  task crawl-url-1",
		"  url          http://fixture-server:8080/1/",
		"  crawl        7 (site bips-fixtures)",
		"  attempts     4 of 4 (retried 3, retry limit 3)",
		"  archived     2026-11-29T12:00:00Z",
		"  last error   gave up after 4 attempts: HTTP 503",
		"  postgres     failed: gave up after 4 attempts: HTTP 503",
		"  consistency  consistent",
		"  postgres     queued: fetch: timeout",
		"  consistency  awaiting-reconciliation",
		"  DISCREPANCY  the row is still queued",
		"  attempts     1 of 4 (retried 0, retry limit 3)",
		"  postgres     done: (none)",
		"must not be retried",
		"crawl URL 5 does not exist in PostgreSQL",
		"task crawl-url-x\n",
		"not a readable crawl task",
		"5 of 6 entries on this page have a DISCREPANCY (state, task ID or payload)",
	} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
}

func TestMismatchedTaskIDIsADiscrepancy(t *testing.T) {
	task := archivedTask(1, 3, 3, "e")
	task.ID = "something-else"
	p, err := List(context.Background(), &fakeInspector{archived: 1, tasks: []*asynq.TaskInfo{task}},
		fakeStore{rows: map[int64]store.CrawlURL{1: row(1, store.StateFailed, "e")}}, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if e := p.Entries[0]; e.Status != UnexpectedState || !strings.Contains(e.Note, `want "crawl-url-1"`) {
		t.Errorf("entry = %+v", e)
	}
}

func TestPageBeyondTheEnd(t *testing.T) {
	p, err := List(context.Background(), &fakeInspector{archived: 3}, fakeStore{}, 4, 2)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if err := Write(&b, p); err != nil {
		t.Fatal(err)
	}
	if want := "dead-letter queue: 3 archived task(s); page 4 is past the last page (last page 2, page size 2)\n"; b.String() != want {
		t.Errorf("output = %q, want %q", b.String(), want)
	}
}

func TestInvalidPagesAreRejected(t *testing.T) {
	for _, c := range [][2]int{{0, 10}, {1, 0}, {1, MaxPageSize + 1}, {-1, 10}} {
		insp := &fakeInspector{archived: 1}
		if _, err := List(context.Background(), insp, fakeStore{}, c[0], c[1]); err == nil {
			t.Errorf("page %d size %d accepted", c[0], c[1])
		}
	}
}

// TestFailuresAreErrors: Redis and PostgreSQL failures are reported, never
// shown as an empty DLQ or a missing row.
func TestFailuresAreErrors(t *testing.T) {
	boom := errors.New("boom")
	tasks := []*asynq.TaskInfo{archivedTask(1, 0, 0, "e")}
	for name, c := range map[string]struct {
		insp *fakeInspector
		st   fakeStore
	}{
		"queues":     {&fakeInspector{queuesErr: boom}, fakeStore{}},
		"queue info": {&fakeInspector{infoErr: boom}, fakeStore{}},
		"list":       {&fakeInspector{archived: 1, listErr: boom}, fakeStore{}},
		"database":   {&fakeInspector{archived: 1, tasks: tasks}, fakeStore{err: boom}},
	} {
		if _, err := List(context.Background(), c.insp, c.st, 1, 10); !errors.Is(err, boom) {
			t.Errorf("%s: err = %v, want boom", name, err)
		}
	}
}

// pagedInspector holds archived tasks per queue and pages them like Asynq.
type pagedInspector map[string][]*asynq.TaskInfo

func (f pagedInspector) Queues() ([]string, error) {
	var names []string
	for q := range f {
		names = append(names, q)
	}
	return names, nil
}

func (f pagedInspector) GetQueueInfo(q string) (*asynq.QueueInfo, error) {
	return &asynq.QueueInfo{Queue: q, Archived: len(f[q])}, nil
}

func (f pagedInspector) ListArchivedTasks(string, ...asynq.ListOption) ([]*asynq.TaskInfo, error) {
	panic("paged through listPage")
}

func (f pagedInspector) listPage(q string, page, size int) ([]*asynq.TaskInfo, error) {
	all := f[q]
	from, to := min((page-1)*size, len(all)), min(page*size, len(all))
	return all[from:to], nil
}

// TestListCoversTheBrowserQueue: archived tasks of browser sites are listed
// after those of plain-HTTP sites, and pages run across both queues.
func TestListCoversTheBrowserQueue(t *testing.T) {
	insp := pagedInspector{}
	orig := listArchived
	listArchived = func(_ Inspector, q string, page, size int) ([]*asynq.TaskInfo, error) {
		return insp.listPage(q, page, size)
	}
	t.Cleanup(func() { listArchived = orig })
	rows := map[int64]store.CrawlURL{}
	for id := int64(1); id <= 7; id++ {
		q := queue.Name
		if id > 3 {
			q = queue.BrowserName
		}
		task := archivedTask(id, 0, 3, "boom")
		task.Queue = q
		insp[q] = append(insp[q], task)
		rows[id] = row(id, store.StateFailed, "boom")
	}
	var got []int64
	for page := 1; page <= 3; page++ {
		p, err := List(context.Background(), insp, fakeStore{rows: rows}, page, 3)
		if err != nil {
			t.Fatal(err)
		}
		if p.Total != 7 || p.Pages() != 3 {
			t.Fatalf("page %d: total %d, pages %d", page, p.Total, p.Pages())
		}
		for _, e := range p.Entries {
			got = append(got, e.CrawlURLID)
			if want := map[bool]string{true: queue.BrowserName, false: queue.Name}[e.CrawlURLID > 3]; e.Queue != want {
				t.Errorf("crawl URL %d listed in queue %q, want %q", e.CrawlURLID, e.Queue, want)
			}
		}
	}
	if fmt.Sprint(got) != "[1 2 3 4 5 6 7]" {
		t.Errorf("listed %v, want every task once, HTTP queue first", got)
	}
	var b strings.Builder
	p, _ := List(context.Background(), insp, fakeStore{rows: rows}, 2, 3)
	if err := Write(&b, p); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "task crawl-url-5  (queue crawl-browser)") {
		t.Errorf("browser entries not marked:\n%s", b.String())
	}
}
