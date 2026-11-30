//go:build integration

package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Removed pages (T4-10, D-73).

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// fetchAt is a fetch with the given status, sent at t0 + minutes.
func fetchAt(status int, body string, minutes int) Fetch {
	f := testFetch(body)
	f.StatusCode = status
	f.FetchedAt = t0.Add(time.Duration(minutes) * time.Minute)
	return f
}

// completeIn completes url in a new seed-only crawl run.
func completeIn(t *testing.T, s *Store, url string, o Outcome) Completion {
	t.Helper()
	_, ids := crawlWith(t, s, []string{url}, SeedOnly(1))
	o.CrawlURLID = ids[0]
	return mustComplete(t, s, o)
}

type removal struct {
	at      *time.Time
	fetchID *int64
}

func removedState(t *testing.T, pool *pgxpool.Pool, pageID int64) removal {
	t.Helper()
	var r removal
	if err := pool.QueryRow(context.Background(),
		`SELECT removed_at, removed_fetch_id FROM pages WHERE id = $1`, pageID).Scan(&r.at, &r.fetchID); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestNotFoundMarksADocumentRemovedAndKeepsHistory(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	const url = "https://bips.dev/9/"

	v1 := completeIn(t, s, url, Outcome{Fetch: fetchAt(200, "a", 0), Document: testDoc("one")})
	completeIn(t, s, url, Outcome{Fetch: fetchAt(200, "b", 1), Document: testDoc("two")})
	gone := completeIn(t, s, url, Outcome{Fetch: fetchAt(404, "not found", 2), FailureReason: "HTTP 404"})
	if gone.Result != ResultFailed || !gone.Removed || gone.Version != 2 {
		t.Fatalf("404 completion = %+v, want failed, removed, version 2", gone)
	}

	r := removedState(t, pool, v1.PageID)
	if r.at == nil || !r.at.Equal(t0.Add(2*time.Minute)) || r.fetchID == nil || *r.fetchID != gone.FetchID {
		t.Fatalf("removed = %v / %v, want the 404 fetch %d at its fetch time", r.at, r.fetchID, gone.FetchID)
	}
	// Nothing is deleted: both versions and all three raw fetches stay.
	if n := count(t, pool, `SELECT count(*) FROM document_versions WHERE page_id = $1`, v1.PageID); n != 2 {
		t.Errorf("versions = %d, want 2", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM fetches WHERE page_id = $1`, v1.PageID); n != 3 {
		t.Errorf("fetches = %d, want 3", n)
	}

	// The reads expose the mark on every version, and old versions stay readable.
	for _, version := range []int{0, 1, 2} {
		d, err := s.GetDocument(ctx, v1.PageID, version)
		if err != nil {
			t.Fatalf("GetDocument(v%d) = %v", version, err)
		}
		if d.RemovedAt == nil || d.RemovedFetchID == nil || *d.RemovedFetchID != gone.FetchID {
			t.Errorf("GetDocument(v%d) removal = %v / %v", version, d.RemovedAt, d.RemovedFetchID)
		}
	}
	list, total, err := s.ListDocuments(ctx, DocumentFilter{}, 10, 0)
	if err != nil || total != 1 || list[0].RemovedAt == nil {
		t.Errorf("ListDocuments = %+v, %d, %v; want the removed document, flagged", list, total, err)
	}
	versions, _, err := s.ListVersions(ctx, v1.PageID, 10, 0)
	if err != nil || len(versions) != 2 || versions[0].RemovedAt == nil {
		t.Errorf("ListVersions = %+v, %v", versions, err)
	}
}

// TestGoneIsRemovalAndTheNewestEvidenceIsKept: a 410 is a removal too, and
// while the page stays removed the newest direct 404/410 becomes its
// evidence; an older one committed later does not replace it.
func TestGoneIsRemovalAndTheNewestEvidenceIsKept(t *testing.T) {
	s, pool := newTestStore(t)
	const url = "https://bips.dev/9/"

	v1 := completeIn(t, s, url, Outcome{Fetch: fetchAt(200, "a", 0), Document: testDoc("one")})
	gone := completeIn(t, s, url, Outcome{Fetch: fetchAt(410, "", 1), FailureReason: "HTTP 410"})
	again := completeIn(t, s, url, Outcome{Fetch: fetchAt(404, "", 3), FailureReason: "HTTP 404"})
	if !gone.Removed || !again.Removed {
		t.Fatalf("410 removed = %v, newer 404 removed = %v; want both to record evidence", gone.Removed, again.Removed)
	}
	r := removedState(t, pool, v1.PageID)
	if r.fetchID == nil || *r.fetchID != again.FetchID || !r.at.Equal(t0.Add(3*time.Minute)) {
		t.Fatalf("evidence = %v at %v, want the newest 404 %d", r.fetchID, r.at, again.FetchID)
	}
	older := completeIn(t, s, url, Outcome{Fetch: fetchAt(404, "", 2), FailureReason: "HTTP 404"})
	if older.Removed {
		t.Error("an older 404 committed later replaced newer evidence")
	}
	if r := removedState(t, pool, v1.PageID); *r.fetchID != again.FetchID {
		t.Errorf("evidence = %d, want the newest %d", *r.fetchID, again.FetchID)
	}
	// Every fetch stays.
	if n := count(t, pool, `SELECT count(*) FROM fetches WHERE page_id = $1`, v1.PageID); n != 4 {
		t.Errorf("fetches = %d, want 4", n)
	}
}

// TestDelayedSuccessCannotClearNewerRemovalEvidence reproduces the senior
// review's sequence: 404 at T10 marks the page removed, 404 at T20
// completes next, then a delayed 200 fetched at T15 completes. The T20
// evidence is newer than the 200, so the page stays removed. A 200 fetched
// after T20 restores it.
func TestDelayedSuccessCannotClearNewerRemovalEvidence(t *testing.T) {
	s, pool := newTestStore(t)
	const url = "https://bips.dev/9/"

	v1 := completeIn(t, s, url, Outcome{Fetch: fetchAt(200, "a", 0), Document: testDoc("one")})
	completeIn(t, s, url, Outcome{Fetch: fetchAt(404, "", 10), FailureReason: "HTTP 404"})
	t20 := completeIn(t, s, url, Outcome{Fetch: fetchAt(404, "", 20), FailureReason: "HTTP 404"})
	delayed := completeIn(t, s, url, Outcome{Fetch: fetchAt(200, "a", 15), Document: testDoc("one")})
	if delayed.Restored {
		t.Fatal("a 200 fetched at T15 cleared removal evidence fetched at T20")
	}
	if r := removedState(t, pool, v1.PageID); r.fetchID == nil || *r.fetchID != t20.FetchID {
		t.Fatalf("evidence = %v, want the T20 404 (%d)", r.fetchID, t20.FetchID)
	}
	if later := completeIn(t, s, url, Outcome{Fetch: fetchAt(200, "a", 25), Document: testDoc("one")}); !later.Restored {
		t.Error("a 200 fetched at T25 did not restore the page")
	}
	// A 404 and a 200 sent at the same instant: success wins, in either order.
	completeIn(t, s, url, Outcome{Fetch: fetchAt(404, "", 30), FailureReason: "HTTP 404"})
	completeIn(t, s, url, Outcome{Fetch: fetchAt(200, "a", 30), Document: testDoc("one")})
	if r := removedState(t, pool, v1.PageID); r.at != nil {
		t.Error("tie, 404 first: page left removed")
	}
	if c := completeIn(t, s, url, Outcome{Fetch: fetchAt(404, "", 30), FailureReason: "HTTP 404"}); c.Removed {
		t.Error("tie, 200 first: page marked removed")
	}
}

func TestTemporaryFailuresNeverMarkAPageRemoved(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	const url = "https://bips.dev/9/"

	v1 := completeIn(t, s, url, Outcome{Fetch: fetchAt(200, "a", 0), Document: testDoc("one")})
	// Throttling, access restrictions, server errors and invalid pages are stored
	// as failed fetches (a final retry, a permanent 4xx, a schema rejection)...
	for i, status := range []int{401, 403, 408, 429, 451, 500, 502, 503, 504, 200} {
		c := completeIn(t, s, url, Outcome{Fetch: fetchAt(status, "x", i+1), FailureReason: "failure"})
		if c.Result != ResultFailed || c.Removed {
			t.Errorf("HTTP %d: completion = %+v, want failed and not removed", status, c)
		}
	}
	// ...timeouts, robots.txt refusals and network errors store no fetch at all...
	_, ids := crawlWith(t, s, []string{url}, SeedOnly(1))
	if _, err := s.Fail(ctx, ids[0], "fetch timed out"); err != nil {
		t.Fatal(err)
	}
	// ...and a stopped site's URL is parked, never failed.
	_, ids = crawlWith(t, s, []string{url}, SeedOnly(1))
	if _, err := s.ParkCrawlURL(ctx, ids[0]); err != nil {
		t.Fatal(err)
	}
	if r := removedState(t, pool, v1.PageID); r.at != nil {
		t.Errorf("page marked removed at %v without a 404/410", r.at)
	}
}

func TestNotFoundWithoutADocumentIsNotARemoval(t *testing.T) {
	s, pool := newTestStore(t)

	// A URL that never held a document (a broken link)...
	broken := completeIn(t, s, "https://bips.dev/999/", Outcome{Fetch: fetchAt(404, "", 0), FailureReason: "HTTP 404"})
	// ...and a listing page, which never has a version (D-44).
	listing := completeIn(t, s, "https://bips.dev/", Outcome{Fetch: fetchAt(200, "home", 0), Listing: true})
	gone := completeIn(t, s, "https://bips.dev/", Outcome{Fetch: fetchAt(404, "", 1), FailureReason: "HTTP 404"})
	if broken.Removed || gone.Removed {
		t.Errorf("removed = %v / %v, want false for pages without a document", broken.Removed, gone.Removed)
	}
	if n := count(t, pool, `SELECT count(*) FROM pages WHERE removed_at IS NOT NULL`); n != 0 {
		t.Errorf("removed pages = %d, want 0 (listing page %d)", n, listing.PageID)
	}
}

// TestRedirectedNotFoundIsNotARemoval: a 404 or 410 reached through a
// redirect answers for another URL, not the page's own: no removal.
func TestRedirectedNotFoundIsNotARemoval(t *testing.T) {
	s, pool := newTestStore(t)
	const url = "https://bips.dev/9/"
	v1 := completeIn(t, s, url, Outcome{Fetch: fetchAt(200, "a", 0), Document: testDoc("one")})
	for i, status := range []int{404, 410} {
		c := completeIn(t, s, url, Outcome{Fetch: fetchAt(status, "", i+1), FailureReason: "redirected", Redirected: true})
		if c.Result != ResultFailed || c.Removed {
			t.Errorf("redirected %d: %+v, want failed, not removed", status, c)
		}
	}
	if r := removedState(t, pool, v1.PageID); r.at != nil {
		t.Errorf("page removed at %v by a redirected 404/410", r.at)
	}
	if c := completeIn(t, s, url, Outcome{Fetch: fetchAt(404, "", 5), FailureReason: "HTTP 404"}); !c.Removed {
		t.Error("a direct 404 afterwards did not mark it removed")
	}
}

func TestRemovedPageIsRestoredAndKeepsItsHistory(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	const url = "https://bips.dev/9/"

	v1 := completeIn(t, s, url, Outcome{Fetch: fetchAt(200, "a", 0), Document: testDoc("one")})
	completeIn(t, s, url, Outcome{Fetch: fetchAt(404, "", 1), FailureReason: "HTTP 404"})

	// Back with the same content: restored, no new version.
	back := completeIn(t, s, url, Outcome{Fetch: fetchAt(200, "a", 2), Document: testDoc("one")})
	if back.Result != ResultUnchanged || !back.Restored || back.Version != 1 {
		t.Fatalf("restoration = %+v, want unchanged, restored, version 1", back)
	}
	if r := removedState(t, pool, v1.PageID); r.at != nil || r.fetchID != nil {
		t.Fatalf("still removed: %v / %v", r.at, r.fetchID)
	}

	// Removed again, then back with new content: restored with version 2.
	completeIn(t, s, url, Outcome{Fetch: fetchAt(410, "", 3), FailureReason: "HTTP 410"})
	changed := completeIn(t, s, url, Outcome{Fetch: fetchAt(200, "b", 4), Document: testDoc("two")})
	if changed.Result != ResultNewVersion || !changed.Restored || changed.Version != 2 {
		t.Fatalf("restoration with new content = %+v, want new version 2, restored", changed)
	}

	// Removed once more: validators from before the 404 must not restore
	// it. The representation says so (the worker then sends no validators),
	// and a 304 against it is refused, writing nothing; only a fresh,
	// unconditional 200 restores the page.
	completeIn(t, s, url, Outcome{Fetch: fetchAt(404, "", 5), FailureReason: "HTTP 404"})
	rep, ok, err := s.LatestRepresentation(ctx, url)
	if err != nil || !ok || rep.FetchID != changed.FetchID || !rep.Removed {
		t.Fatalf("representation = %+v, %v, %v; want the last 200, flagged removed", rep, ok, err)
	}
	_, ids := crawlWith(t, s, []string{url}, SeedOnly(1))
	if _, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: ids[0], Fetch: fetchAt(304, "", 6),
		NotModified: &NotModified{RepresentationFetchID: rep.FetchID}}); !errors.Is(err, ErrNoRepresentation) {
		t.Fatalf("304 for a removed page: err %v, want ErrNoRepresentation", err)
	}
	fresh := mustComplete(t, s, Outcome{CrawlURLID: ids[0], Fetch: fetchAt(200, "b", 7), Document: testDoc("two")})
	if fresh.Result != ResultUnchanged || !fresh.Restored {
		t.Fatalf("unconditional 200 = %+v, want unchanged, restored", fresh)
	}

	// Every version and every raw fetch is still there.
	if n := count(t, pool, `SELECT count(*) FROM document_versions WHERE page_id = $1`, v1.PageID); n != 2 {
		t.Errorf("versions = %d, want 2", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM fetches WHERE page_id = $1`, v1.PageID); n != 7 {
		t.Errorf("fetches = %d, want 7 (the refused 304 wrote nothing)", n)
	}
	if d, err := s.GetDocument(ctx, v1.PageID, 1); err != nil || d.Title == "" || d.RemovedAt != nil {
		t.Errorf("version 1 = %+v, %v", d, err)
	}
}

func TestOlderResponsesNeverOverrideNewerEvidence(t *testing.T) {
	s, pool := newTestStore(t)
	const url = "https://bips.dev/9/"

	v1 := completeIn(t, s, url, Outcome{Fetch: fetchAt(200, "a", 0), Document: testDoc("one")})
	// A 404 sent at minute 10 is committed first; a 200 sent earlier, at
	// minute 5, by another crawl commits afterwards. The page stays removed.
	completeIn(t, s, url, Outcome{Fetch: fetchAt(404, "", 10), FailureReason: "HTTP 404"})
	late := completeIn(t, s, url, Outcome{Fetch: fetchAt(200, "a", 5), Document: testDoc("one")})
	if late.Restored {
		t.Fatal("an older 200 restored a page removed by a newer 404")
	}
	if r := removedState(t, pool, v1.PageID); r.at == nil {
		t.Fatal("page no longer removed")
	}

	// A 200 sent at minute 20 restores it; a 404 sent before it, at minute 15,
	// committed afterwards, does not remove it again.
	completeIn(t, s, url, Outcome{Fetch: fetchAt(200, "a", 20), Document: testDoc("one")})
	stale := completeIn(t, s, url, Outcome{Fetch: fetchAt(404, "", 15), FailureReason: "HTTP 404"})
	if stale.Removed {
		t.Fatal("an older 404 removed a page a newer 200 showed to exist")
	}
	if r := removedState(t, pool, v1.PageID); r.at != nil {
		t.Errorf("page removed at %v", r.at)
	}
}

func TestOnlyAnExplicitRecheckAddsKnownDocuments(t *testing.T) {
	s, pool := newTestStore(t)
	const home = "https://bips.dev/"

	present := completeIn(t, s, "https://bips.dev/9/", Outcome{Fetch: fetchAt(200, "a", 0), Document: testDoc("nine")})
	removed := completeIn(t, s, "https://bips.dev/34/", Outcome{Fetch: fetchAt(200, "b", 0), Document: testDoc("thirty-four")})
	completeIn(t, s, "https://bips.dev/34/", Outcome{Fetch: fetchAt(404, "", 1), FailureReason: "HTTP 404"})
	completeIn(t, s, home, Outcome{Fetch: fetchAt(200, "home", 0), Listing: true})
	completeIn(t, s, "https://bips.dev/999/", Outcome{Fetch: fetchAt(404, "", 0), FailureReason: "HTTP 404"})
	_, other := crawlWith(t, s, []string{"https://example.test/1/"}, SeedOnly(1))
	mustComplete(t, s, Outcome{CrawlURLID: other[0], Fetch: fetchAt(200, "x", 0), Document: testDoc("other site")})
	if _, err := pool.Exec(context.Background(), `UPDATE pages SET site = 'other' WHERE url = 'https://example.test/1/'`); err != nil {
		t.Fatal(err)
	}
	// The test crawls above record every page under site "bips".

	urls := func(crawlID int64) map[string]int {
		rows, err := pool.Query(context.Background(), `SELECT url, depth FROM crawl_urls WHERE crawl_id = $1`, crawlID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		got := map[string]int{}
		for rows.Next() {
			var u string
			var d int
			if err := rows.Scan(&u, &d); err != nil {
				t.Fatal(err)
			}
			got[u] = d
		}
		return got
	}

	// A targeted incremental crawl stays targeted: only its seeds.
	for _, seeds := range [][]string{{home}, {"https://bips.dev/9/"}} {
		targeted, _ := crawlWith(t, s, seeds, CrawlOptions{Mode: ModeIncremental, MaxPages: 10, MaxDepth: 1})
		if got := urls(targeted); len(got) != 1 {
			t.Errorf("targeted incremental crawl from %v = %v, want only the seed", seeds, got)
		}
	}
	// Re-checking known pages is incremental only.
	if _, _, err := s.CreateCrawlWithURLs(context.Background(), "bips", []string{home},
		CrawlOptions{Mode: ModeFull, MaxPages: 10, MaxDepth: 1, RecheckKnown: true}); err == nil {
		t.Error("a full crawl was allowed to re-check known pages")
	}

	// An explicit re-check adds both known documents (the removed one too,
	// so it can be restored) at the crawl's max depth; not the listing page,
	// the broken link or another site's document.
	inc, _ := crawlWith(t, s, []string{home}, CrawlOptions{Mode: ModeIncremental, MaxPages: 10, MaxDepth: 1, RecheckKnown: true})
	got := urls(inc)
	want := map[string]int{home: 0, "https://bips.dev/9/": 1, "https://bips.dev/34/": 1}
	if len(got) != len(want) {
		t.Fatalf("incremental crawl URLs = %v, want %v", got, want)
	}
	for u, d := range want {
		if gd, ok := got[u]; !ok || gd != d {
			t.Errorf("incremental crawl URL %s depth %d (present %v), want depth %d", u, gd, ok, d)
		}
	}
	// A seed that is also a known document is not added twice.
	inc2, _ := crawlWith(t, s, []string{"https://bips.dev/9/"}, CrawlOptions{Mode: ModeIncremental, MaxPages: 10, MaxDepth: 0, RecheckKnown: true})
	if got := urls(inc2); len(got) != 2 || got["https://bips.dev/9/"] != 0 || got["https://bips.dev/34/"] != 0 {
		t.Errorf("incremental crawl from a known document = %v", got)
	}
	// max_pages bounds the additions, oldest pages first.
	small, _ := crawlWith(t, s, []string{home}, CrawlOptions{Mode: ModeIncremental, MaxPages: 2, MaxDepth: 1, RecheckKnown: true})
	if got := urls(small); len(got) != 2 || got["https://bips.dev/9/"] != 1 {
		t.Errorf("bounded incremental crawl = %v, want the seed and the oldest document (page %d before %d)", got, present.PageID, removed.PageID)
	}
	// The choice is recorded on the crawl.
	if sum, err := s.GetCrawlSummary(context.Background(), inc); err != nil || !sum.Options.RecheckKnown {
		t.Errorf("summary of the re-check crawl = %+v, %v", sum.Options, err)
	}
	// Full crawls are unchanged: only their seeds.
	full, _ := crawlWith(t, s, []string{home}, CrawlOptions{Mode: ModeFull, MaxPages: 10, MaxDepth: 1})
	if got := urls(full); len(got) != 1 {
		t.Errorf("full crawl URLs = %v, want only the seed", got)
	}
}
