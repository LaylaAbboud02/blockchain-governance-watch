package worker

// Unit tests of the outcome mapping with a fake store and fetcher. The full
// pipeline (PostgreSQL, Redis, real fetcher) is tested in internal/e2e.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hibiken/asynq"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

var errDB = errors.New("connection to database lost")

type fakeStore struct {
	row         store.CrawlURL
	getErr      error
	completeErr error
	completeRes store.Result
	failErr     error
	failChanged bool

	completed []store.Outcome
	failed    []string
	attempts  []string
}

func (f *fakeStore) GetCrawlURL(_ context.Context, id int64) (store.CrawlURL, error) {
	if f.getErr != nil {
		return store.CrawlURL{}, f.getErr
	}
	return f.row, nil
}

func (f *fakeStore) CompleteCrawlURL(_ context.Context, o store.Outcome) (store.Completion, error) {
	if f.completeErr != nil {
		return store.Completion{}, f.completeErr
	}
	f.completed = append(f.completed, o)
	res := f.completeRes
	if res == "" {
		res = store.ResultNewVersion
		if o.Document == nil {
			res = store.ResultFailed
		}
	}
	return store.Completion{Result: res}, nil
}

func (f *fakeStore) Fail(_ context.Context, _ int64, reason string) (bool, error) {
	if f.failErr != nil {
		return false, f.failErr
	}
	f.failed = append(f.failed, reason)
	return f.failChanged, nil
}

func (f *fakeStore) RecordAttemptError(_ context.Context, _ int64, reason string) error {
	f.attempts = append(f.attempts, reason)
	return nil
}

type fakeFetcher struct {
	res   *fetch.Result
	err   error
	calls int
}

func (f *fakeFetcher) Fetch(context.Context, sites.Site, string) (*fetch.Result, error) {
	f.calls++
	return f.res, f.err
}

func testRegistry(t *testing.T) *sites.Registry {
	t.Helper()
	r, err := sites.NewRegistry(sites.Site{
		Name: "test", Scheme: "http", Host: "127.0.0.1:1", Method: sites.FetchHTTP, FetchEnabled: true,
		Extract: func(_ string, body []byte) (document.Document, error) {
			if string(body) == "broken" {
				return document.Document{}, errors.New("no <article>")
			}
			return document.Document{Title: "T", Blocks: []document.Block{{Type: document.BlockParagraph, Text: string(body)}}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func pendingRow() store.CrawlURL {
	return store.CrawlURL{ID: 7, CrawlID: 1, Site: "test", URL: "http://127.0.0.1:1/9/", State: store.StateQueued}
}

func result(status int, outcome fetch.Outcome, body string) *fetch.Result {
	return &fetch.Result{
		RequestedURL: "http://127.0.0.1:1/9/", FinalURL: "http://127.0.0.1:1/9/",
		StatusCode: status, FetchedAt: time.Now().UTC(), ContentType: "text/html",
		Body: []byte(body), Outcome: outcome, Reason: fmt.Sprintf("HTTP %d", status),
	}
}

func run(t *testing.T, st *fakeStore, f *fakeFetcher, a Attempt) error {
	t.Helper()
	h := NewHandler(st, testRegistry(t), f, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.attempt = func(context.Context) Attempt { return a }
	task, err := queue.NewTask(7)
	if err != nil {
		t.Fatal(err)
	}
	return h.ProcessTask(context.Background(), task)
}

var (
	firstOfThree = Attempt{Retried: 0, MaxRetry: 2}
	lastOfThree  = Attempt{Retried: 2, MaxRetry: 2}
)

func TestAttemptMatchesAsynqSemantics(t *testing.T) {
	// Asynq archives when Retried >= MaxRetry, so MaxRetry 2 means 3 runs.
	for _, tt := range []struct {
		a      Attempt
		number int
		last   bool
	}{
		{Attempt{0, 2}, 1, false},
		{Attempt{1, 2}, 2, false},
		{Attempt{2, 2}, 3, true},
		{Attempt{0, 0}, 1, true},
	} {
		if tt.a.Number() != tt.number || tt.a.Last() != tt.last || tt.a.Max() != tt.a.MaxRetry+1 {
			t.Errorf("%+v: Number %d Last %v Max %d", tt.a, tt.a.Number(), tt.a.Last(), tt.a.Max())
		}
	}
	if a := attemptFromContext(context.Background()); !a.Last() {
		t.Error("outside Asynq a run must count as the last attempt")
	}
}

func TestSuccess(t *testing.T) {
	st := &fakeStore{row: pendingRow()}
	err := run(t, st, &fakeFetcher{res: result(200, fetch.OK, "hello")}, firstOfThree)
	if err != nil {
		t.Fatalf("ProcessTask() = %v", err)
	}
	if len(st.completed) != 1 || st.completed[0].Document == nil || st.completed[0].Fetch.StatusCode != 200 {
		t.Errorf("completed = %+v", st.completed)
	}
}

func TestDuplicateTaskSkipsFetch(t *testing.T) {
	for _, state := range []string{store.StateDone, store.StateFailed} {
		row := pendingRow()
		row.State = state
		st, f := &fakeStore{row: row}, &fakeFetcher{}
		if err := run(t, st, f, firstOfThree); err != nil {
			t.Errorf("%s: ProcessTask() = %v", state, err)
		}
		if f.calls != 0 || len(st.completed)+len(st.failed) != 0 {
			t.Errorf("%s: fetched %d times, wrote %d/%d", state, f.calls, len(st.completed), len(st.failed))
		}
	}
}

func TestMissingRowCompletesTask(t *testing.T) {
	st := &fakeStore{getErr: store.ErrNotFound}
	if err := run(t, st, &fakeFetcher{}, firstOfThree); err != nil {
		t.Errorf("ProcessTask() = %v, want nil", err)
	}
}

func TestMalformedTaskIsArchived(t *testing.T) {
	h := NewHandler(&fakeStore{}, testRegistry(t), &fakeFetcher{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	err := h.ProcessTask(context.Background(), asynq.NewTask(queue.TypeCrawlURL, []byte(`{}`)))
	if !errors.Is(err, asynq.SkipRetry) {
		t.Errorf("ProcessTask() = %v, want SkipRetry", err)
	}
}

func TestPermanentOutcomes(t *testing.T) {
	tests := map[string]struct {
		fetcher    *fakeFetcher
		row        store.CrawlURL
		wantFetch  bool // stored through CompleteCrawlURL
		wantReason string
	}{
		"HTTP 404": {
			fetcher: &fakeFetcher{res: result(404, fetch.Permanent, "gone")}, row: pendingRow(),
			wantFetch: true, wantReason: "HTTP 404",
		},
		"invalid document": {
			fetcher: &fakeFetcher{res: result(200, fetch.OK, "broken")}, row: pendingRow(),
			wantFetch: true, wantReason: "invalid document: no <article>",
		},
		"fetching disabled": {
			fetcher: &fakeFetcher{err: &fetch.Error{Kind: fetch.KindRefused, Err: sites.ErrFetchDisabled}}, row: pendingRow(),
			wantReason: "fetching is disabled",
		},
		"unknown site": {
			fetcher: &fakeFetcher{}, row: func() store.CrawlURL { r := pendingRow(); r.Site = "gone"; return r }(),
			wantReason: `unknown site "gone"`,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			st := &fakeStore{row: tt.row, failChanged: true}
			err := run(t, st, tt.fetcher, firstOfThree)
			if !errors.Is(err, asynq.SkipRetry) {
				t.Fatalf("ProcessTask() = %v, want SkipRetry (archived at once)", err)
			}
			if tt.wantFetch {
				if len(st.completed) != 1 || st.completed[0].Document != nil || !strings.Contains(st.completed[0].FailureReason, tt.wantReason) {
					t.Errorf("completed = %+v, want one failure with %q", st.completed, tt.wantReason)
				}
			} else if len(st.failed) != 1 || !strings.Contains(st.failed[0], tt.wantReason) {
				t.Errorf("failed = %q, want one failure with %q", st.failed, tt.wantReason)
			}
			if len(st.attempts) != 0 {
				t.Errorf("permanent failure recorded as a retry attempt: %q", st.attempts)
			}
		})
	}
}

func TestRetryableBeforeLastAttempt(t *testing.T) {
	// A response with Retry-After.
	res := result(429, fetch.Retryable, "")
	res.RetryAfter = 30 * time.Second
	st := &fakeStore{row: pendingRow()}
	err := run(t, st, &fakeFetcher{res: res}, firstOfThree)
	var ra *queue.RetryAfterError
	if !errors.As(err, &ra) || ra.After != 30*time.Second || errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("ProcessTask() = %v, want a retryable RetryAfterError of 30s", err)
	}
	if len(st.attempts) != 1 || len(st.completed)+len(st.failed) != 0 {
		t.Errorf("attempts %q, completed %d, failed %d; want only the attempt error", st.attempts, len(st.completed), len(st.failed))
	}

	// A network error without a response.
	st = &fakeStore{row: pendingRow()}
	err = run(t, st, &fakeFetcher{err: &fetch.Error{Kind: fetch.KindTimeout, Retryable: true, Err: context.DeadlineExceeded}}, Attempt{Retried: 1, MaxRetry: 2})
	if err == nil || errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("ProcessTask() = %v, want a retryable error", err)
	}
	if len(st.attempts) != 1 || len(st.failed) != 0 {
		t.Errorf("attempts %q, failed %q", st.attempts, st.failed)
	}
}

// TestRetryAfterLongerThanTheCrawlerWaits: a Retry-After over six hours is
// neither shortened nor retried early; the URL fails explicitly and the task
// is archived, on any attempt (D-39).
func TestRetryAfterLongerThanTheCrawlerWaits(t *testing.T) {
	for _, after := range []time.Duration{queue.MaxRetryAfter + time.Second, 7 * time.Hour, 30 * 24 * time.Hour} {
		res := result(503, fetch.Retryable, "busy")
		res.RetryAfter = after
		st := &fakeStore{row: pendingRow()}
		err := run(t, st, &fakeFetcher{res: res}, firstOfThree)
		if !errors.Is(err, asynq.SkipRetry) {
			t.Fatalf("Retry-After %v: ProcessTask() = %v, want SkipRetry (archived, not retried early)", after, err)
		}
		if len(st.completed) != 1 || st.completed[0].Document != nil {
			t.Fatalf("Retry-After %v: completed = %+v, want one failure with the fetch", after, st.completed)
		}
		reason := st.completed[0].FailureReason
		if !strings.Contains(reason, "Retry-After") || !strings.Contains(reason, after.String()) || !strings.Contains(reason, "not retried") {
			t.Errorf("Retry-After %v: reason = %q", after, reason)
		}
		if len(st.attempts) != 0 {
			t.Errorf("Retry-After %v: recorded as a retry attempt: %q", after, st.attempts)
		}
	}

	// Exactly the limit is still waited for.
	res := result(429, fetch.Retryable, "")
	res.RetryAfter = queue.MaxRetryAfter
	st := &fakeStore{row: pendingRow()}
	err := run(t, st, &fakeFetcher{res: res}, firstOfThree)
	var ra *queue.RetryAfterError
	if !errors.As(err, &ra) || ra.After != queue.MaxRetryAfter || len(st.completed) != 0 {
		t.Errorf("Retry-After of exactly %v: err = %v, completed %d; want a retry after %v", queue.MaxRetryAfter, err, len(st.completed), queue.MaxRetryAfter)
	}
}

func TestRetryableOnLastAttemptFails(t *testing.T) {
	// With a response: stored as the failed fetch.
	st := &fakeStore{row: pendingRow()}
	err := run(t, st, &fakeFetcher{res: result(503, fetch.Retryable, "busy")}, lastOfThree)
	if err == nil || errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("ProcessTask() = %v, want a plain error so Asynq archives the exhausted task", err)
	}
	if len(st.completed) != 1 || !strings.HasPrefix(st.completed[0].FailureReason, "gave up after 3 attempts: ") || string(st.completed[0].Fetch.Body) != "busy" {
		t.Errorf("completed = %+v", st.completed)
	}
	if len(st.attempts) != 0 {
		t.Errorf("final attempt recorded as a retry attempt: %q", st.attempts)
	}

	// Without a response.
	st = &fakeStore{row: pendingRow(), failChanged: true}
	err = run(t, st, &fakeFetcher{err: &fetch.Error{Kind: fetch.KindNetwork, Retryable: true, Err: errors.New("connection refused")}}, lastOfThree)
	if err == nil || errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("ProcessTask() = %v", err)
	}
	if len(st.failed) != 1 || !strings.HasPrefix(st.failed[0], "gave up after 3 attempts: ") {
		t.Errorf("failed = %q", st.failed)
	}
}

func TestDatabaseErrorsAreRetriedNotPermanent(t *testing.T) {
	tests := map[string]struct {
		st      *fakeStore
		fetcher *fakeFetcher
	}{
		"loading the row":           {&fakeStore{getErr: errDB}, &fakeFetcher{}},
		"storing a success":         {&fakeStore{row: pendingRow(), completeErr: errDB}, &fakeFetcher{res: result(200, fetch.OK, "x")}},
		"storing a 404":             {&fakeStore{row: pendingRow(), completeErr: errDB}, &fakeFetcher{res: result(404, fetch.Permanent, "x")}},
		"storing an invalid page":   {&fakeStore{row: pendingRow(), completeErr: errDB}, &fakeFetcher{res: result(200, fetch.OK, "broken")}},
		"failing a refused fetch":   {&fakeStore{row: pendingRow(), failErr: errDB}, &fakeFetcher{err: &fetch.Error{Kind: fetch.KindRefused, Err: sites.ErrFetchDisabled}}},
		"failing on the last retry": {&fakeStore{row: pendingRow(), failErr: errDB}, &fakeFetcher{err: &fetch.Error{Kind: fetch.KindTimeout, Retryable: true, Err: context.DeadlineExceeded}}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			a := firstOfThree
			if name == "failing on the last retry" {
				a = lastOfThree
			}
			err := run(t, tt.st, tt.fetcher, a)
			if !errors.Is(err, errDB) {
				t.Errorf("ProcessTask() = %v, want the database error", err)
			}
			if errors.Is(err, asynq.SkipRetry) {
				t.Errorf("database error was treated as permanent: %v", err)
			}
		})
	}
}

func TestConcurrentRunAlreadyFinished(t *testing.T) {
	// Another run completed the row between our state check and our write.
	st := &fakeStore{row: pendingRow(), completeRes: store.ResultAlreadyTerminal}
	if err := run(t, st, &fakeFetcher{res: result(404, fetch.Permanent, "x")}, firstOfThree); err != nil {
		t.Errorf("ProcessTask() = %v, want nil (the other run's outcome stands)", err)
	}
	st = &fakeStore{row: pendingRow(), failChanged: false}
	if err := run(t, st, &fakeFetcher{err: &fetch.Error{Kind: fetch.KindRefused, Err: errors.New("x")}}, firstOfThree); err != nil {
		t.Errorf("ProcessTask() = %v, want nil", err)
	}
}

// discoveryRegistry has one site whose pages under /list/ are listing pages
// and whose link extractor returns a fixed set of links.
func discoveryRegistry(t *testing.T, linkErr error) *sites.Registry {
	t.Helper()
	r, err := sites.NewRegistry(sites.Site{
		Name: "test", Scheme: "http", Host: "127.0.0.1:1", Method: sites.FetchHTTP, FetchEnabled: true,
		Extract: func(string, []byte) (document.Document, error) {
			return document.Document{Title: "T", Blocks: []document.Block{{Type: document.BlockParagraph, Text: "x"}}}, nil
		},
		IsListing: func(u string) bool { return strings.Contains(u, "/list/") },
		Links: func(pageURL, baseURL string, _ []byte) ([]sites.Link, error) {
			if linkErr != nil {
				return nil, linkErr
			}
			return []sites.Link{
				{URL: "http://127.0.0.1:1/1/", Text: "one", Internal: true, Follow: sites.Follow},
				{URL: "http://127.0.0.1:1/list/2/", Text: "next", Internal: true, Follow: sites.FollowSameDepth},
				{URL: "http://127.0.0.1:1/about", Text: "about", Internal: true, Follow: sites.RecordOnly},
				{URL: "https://example.org/", Text: "external", Internal: false, Follow: sites.RecordOnly},
				// A buggy adapter marking another origin internal is still never crawled.
				{URL: "http://127.0.0.1:2/9/", Text: "other port", Internal: true, Follow: sites.Follow},
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func runWith(t *testing.T, reg *sites.Registry, st *fakeStore, f *fakeFetcher) error {
	t.Helper()
	h := NewHandler(st, reg, f, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.attempt = func(context.Context) Attempt { return firstOfThree }
	task, _ := queue.NewTask(7)
	return h.ProcessTask(context.Background(), task)
}

func TestDocumentPageStoresLinksAndChildren(t *testing.T) {
	row := pendingRow()
	row.Depth = 2
	st := &fakeStore{row: row}
	if err := runWith(t, discoveryRegistry(t, nil), st, &fakeFetcher{res: result(200, fetch.OK, "page")}); err != nil {
		t.Fatalf("ProcessTask() = %v", err)
	}
	if len(st.completed) != 1 {
		t.Fatalf("completed = %+v", st.completed)
	}
	o := st.completed[0]
	if o.Document == nil || o.Listing || len(o.Links) != 5 {
		t.Errorf("outcome = document %v, listing %v, %d links", o.Document != nil, o.Listing, len(o.Links))
	}
	want := []store.Child{
		{URL: "http://127.0.0.1:1/1/", Depth: 3},      // followed: one level deeper
		{URL: "http://127.0.0.1:1/list/2/", Depth: 2}, // pagination: same depth
	}
	if !reflect.DeepEqual(o.Children, want) {
		t.Errorf("children = %+v, want %+v", o.Children, want)
	}
	if o.Links[3] != (store.Link{TargetURL: "https://example.org/", Text: "external"}) {
		t.Errorf("external link stored as %+v", o.Links[3])
	}
}

func TestListingPageHasLinksButNoDocument(t *testing.T) {
	row := pendingRow()
	row.URL = "http://127.0.0.1:1/list/1/"
	st := &fakeStore{row: row, completeRes: store.ResultListing}
	f := &fakeFetcher{res: result(200, fetch.OK, "listing")}
	f.res.RequestedURL = row.URL
	if err := runWith(t, discoveryRegistry(t, nil), st, f); err != nil {
		t.Fatalf("ProcessTask() = %v", err)
	}
	o := st.completed[0]
	if !o.Listing || o.Document != nil || o.FailureReason != "" || len(o.Links) != 5 || len(o.Children) != 2 {
		t.Errorf("outcome = %+v", o)
	}
}

func TestUnreadableLinksFailThePage(t *testing.T) {
	st := &fakeStore{row: pendingRow()}
	err := runWith(t, discoveryRegistry(t, errors.New("no <article>")), st, &fakeFetcher{res: result(200, fetch.OK, "page")})
	if !errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("ProcessTask() = %v, want SkipRetry", err)
	}
	if len(st.completed) != 1 || !strings.Contains(st.completed[0].FailureReason, "invalid page: no <article>") || len(st.completed[0].Links) != 0 {
		t.Errorf("completed = %+v", st.completed)
	}
}

func TestSiteWithoutLinkExtractorDiscoversNothing(t *testing.T) {
	st := &fakeStore{row: pendingRow()}
	if err := run(t, st, &fakeFetcher{res: result(200, fetch.OK, "page")}, firstOfThree); err != nil {
		t.Fatal(err)
	}
	if o := st.completed[0]; len(o.Links) != 0 || len(o.Children) != 0 {
		t.Errorf("outcome = %+v", o)
	}
}

// TestRobotsAndRateLimitOutcomes: an explicit Disallow fails the URL at once;
// an unavailable robots.txt or a busy rate limit is retried no sooner than
// its delay, and only fails after the last attempt (D-45, D-47).
func TestRobotsAndRateLimitOutcomes(t *testing.T) {
	disallowed := &fetch.Error{Kind: fetch.KindDisallowed, URL: "http://127.0.0.1:1/private/",
		Err: fmt.Errorf("%w: /private/", fetch.ErrDisallowed)}
	st := &fakeStore{row: pendingRow(), failChanged: true}
	err := run(t, st, &fakeFetcher{err: disallowed}, firstOfThree)
	if !errors.Is(err, asynq.SkipRetry) || len(st.failed) != 1 || !strings.Contains(st.failed[0], "disallowed by robots.txt") {
		t.Errorf("Disallow: err %v, failed %q; want failed at once with the reason", err, st.failed)
	}
	if len(st.completed) != 0 || len(st.attempts) != 0 {
		t.Errorf("Disallow stored a fetch or a retry: %+v %q", st.completed, st.attempts)
	}

	for name, fe := range map[string]*fetch.Error{
		"robots.txt unavailable": {Kind: fetch.KindUnavailable, Retryable: true, RetryAfter: 2 * time.Minute,
			Err: &fetch.UnavailableError{Err: errors.New("HTTP 503"), After: 2 * time.Minute}},
		"rate limit busy": {Kind: fetch.KindRateLimited, Retryable: true, RetryAfter: 40 * time.Second, Err: errors.New("busy")},
	} {
		st := &fakeStore{row: pendingRow(), failChanged: true}
		err := run(t, st, &fakeFetcher{err: fe}, firstOfThree)
		var ra *queue.RetryAfterError
		if !errors.As(err, &ra) || ra.After != fe.RetryAfter || errors.Is(err, asynq.SkipRetry) {
			t.Errorf("%s: err %v, want a retry after %v", name, err, fe.RetryAfter)
		}
		if len(st.attempts) != 1 || len(st.failed)+len(st.completed) != 0 {
			t.Errorf("%s: attempts %q, failed %q; want one recorded attempt", name, st.attempts, st.failed)
		}

		st = &fakeStore{row: pendingRow(), failChanged: true}
		err = run(t, st, &fakeFetcher{err: fe}, lastOfThree)
		if err == nil || errors.Is(err, asynq.SkipRetry) || len(st.failed) != 1 || !strings.HasPrefix(st.failed[0], "gave up after 3 attempts: ") {
			t.Errorf("%s on the last attempt: err %v, failed %q", name, err, st.failed)
		}
	}
}
