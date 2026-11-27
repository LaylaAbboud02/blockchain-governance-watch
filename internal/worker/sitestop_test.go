package worker

import (
	"errors"
	"testing"

	"github.com/hibiken/asynq"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

func noWrites(t *testing.T, st *fakeStore) {
	t.Helper()
	if len(st.completed)+len(st.failed)+len(st.attempts) != 0 {
		t.Errorf("wrote completed=%v failed=%v attempts=%v, want nothing", st.completed, st.failed, st.attempts)
	}
}

// A pending row belongs to the dispatcher: a leftover task never fetches it (D-52).
func TestPendingRowIsNotProcessed(t *testing.T) {
	row := pendingRow()
	row.State = store.StatePending
	st, f := &fakeStore{row: row}, &fakeFetcher{res: result(200, fetch.OK, "x")}
	if err := run(t, st, f, firstOfThree); err != nil {
		t.Fatalf("ProcessTask() = %v, want nil", err)
	}
	if f.calls != 0 || len(st.parked) != 0 {
		t.Errorf("fetches %d, parked %v; want none", f.calls, st.parked)
	}
	noWrites(t, st)
}

// A stopped site: nothing is fetched, the row waits as pending and the task
// completes, so no retry is used and nothing is archived (D-52).
func TestStoppedSiteParksWithoutFetching(t *testing.T) {
	for _, a := range []Attempt{firstOfThree, lastOfThree} {
		st := &fakeStore{row: pendingRow(), stop: &store.SiteStop{Site: "test", Kind: store.StopForbidden, Reason: "HTTP 403"}}
		f := &fakeFetcher{res: result(200, fetch.OK, "x")}
		if err := run(t, st, f, a); err != nil {
			t.Fatalf("attempt %d: ProcessTask() = %v, want nil (task completes)", a.Number(), err)
		}
		if f.calls != 0 {
			t.Errorf("attempt %d: fetched %d times, want 0", a.Number(), f.calls)
		}
		if len(st.parked) != 1 || st.row.State != store.StatePending {
			t.Errorf("attempt %d: parked %v, state %s; want parked once, pending", a.Number(), st.parked, st.row.State)
		}
		noWrites(t, st)
	}
}

// The fetcher reports a stop (before the request, or caused by its
// response): the row waits, even on the last attempt.
func TestFetchStoppedParks(t *testing.T) {
	for _, a := range []Attempt{firstOfThree, lastOfThree} {
		st := &fakeStore{row: pendingRow()}
		f := &fakeFetcher{err: &fetch.Error{Kind: fetch.KindStopped, Retryable: true, Err: fetch.ErrSiteStopped}}
		if err := run(t, st, f, a); err != nil {
			t.Fatalf("attempt %d: ProcessTask() = %v, want nil", a.Number(), err)
		}
		if len(st.parked) != 1 {
			t.Errorf("attempt %d: parked %v, want once", a.Number(), st.parked)
		}
		noWrites(t, st)
	}
}

// If the stop cannot be checked, nothing is fetched and the task is retried.
func TestStopCheckErrorIsRetried(t *testing.T) {
	st := &fakeStore{row: pendingRow(), stopErr: errors.New("db down")}
	f := &fakeFetcher{res: result(200, fetch.OK, "x")}
	err := run(t, st, f, firstOfThree)
	if err == nil || errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("ProcessTask() = %v, want a retryable error", err)
	}
	if f.calls != 0 || len(st.parked) != 0 {
		t.Errorf("fetches %d, parked %v; want none", f.calls, st.parked)
	}
}

// A database error while parking is retried, never treated as permanent.
func TestParkErrorIsRetried(t *testing.T) {
	st := &fakeStore{row: pendingRow(), stop: &store.SiteStop{Site: "test"}, parkErr: errors.New("db down")}
	err := run(t, st, &fakeFetcher{}, firstOfThree)
	if err == nil || errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("ProcessTask() = %v, want a retryable error", err)
	}
	noWrites(t, st)
}
