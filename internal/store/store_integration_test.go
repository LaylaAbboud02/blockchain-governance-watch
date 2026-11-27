//go:build integration

// Integration tests against a real PostgreSQL. Run with:
//
//	TEST_DATABASE_URL=postgres://... go test -tags integration ./internal/store/
//
// The database is wiped before each test, so its name must end in "_test"
// (testenv.CheckDatabaseURL); never point this at real data.
package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/migrations"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.RunSerialized(m)) }

func newTestStore(t *testing.T) (*Store, *pgxpool.Pool) {
	t.Helper()
	pool := testenv.ResetDatabase(t)
	return New(pool), pool
}

func testDoc(text string) *document.Document {
	return &document.Document{
		Title:  "BIP 9: Version bits",
		Blocks: []document.Block{{Type: document.BlockParagraph, Text: text}},
		Fields: map[string]any{"bip": 9},
	}
}

func testFetch(body string) Fetch {
	return Fetch{
		StatusCode:   200,
		FetchedAt:    time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC),
		ContentType:  "text/html",
		ETag:         `W/"abc"`,
		LastModified: "Thu, 26 Nov 2026 05:46:21 UTC",
		Body:         []byte(body),
	}
}

func count(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

func mustComplete(t *testing.T, s *Store, o Outcome) Completion {
	t.Helper()
	c, err := s.CompleteCrawlURL(context.Background(), o)
	if err != nil {
		t.Fatalf("CompleteCrawlURL() error = %v", err)
	}
	return c
}

func TestMigrationsAreIdempotent(t *testing.T) {
	newTestStore(t) // applies migrations
	db, err := sql.Open("pgx", os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	results, err := migrations.Up(context.Background(), db)
	if err != nil {
		t.Fatalf("second Up() error = %v", err)
	}
	if len(results) != 0 {
		t.Errorf("second Up() applied %d migrations, want 0", len(results))
	}
}

func TestCreateCrawlAndGetCrawlURL(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()

	crawlID, cuID, err := s.CreateCrawl(ctx, "bips", "https://bips.dev/9/")
	if err != nil {
		t.Fatalf("CreateCrawl() error = %v", err)
	}
	cu, err := s.GetCrawlURL(ctx, cuID)
	if err != nil {
		t.Fatalf("GetCrawlURL() error = %v", err)
	}
	want := CrawlURL{ID: cuID, CrawlID: crawlID, Site: "bips", Mode: ModeFull, URL: "https://bips.dev/9/", State: StatePending}
	if cu != want {
		t.Errorf("GetCrawlURL() = %+v, want %+v", cu, want)
	}

	if _, err := s.GetCrawlURL(ctx, cuID+100); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetCrawlURL(missing) error = %v, want ErrNotFound", err)
	}
}

// TestAddCrawlURLSeenSet checks the shared seen set (D-13): a URL is stored
// once per crawl run, but each run can contain it.
func TestAddCrawlURLSeenSet(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	crawl1, _, _ := s.CreateCrawl(ctx, "bips", "https://bips.dev/")
	crawl2, _, _ := s.CreateCrawl(ctx, "bips", "https://bips.dev/")

	if _, inserted, err := s.AddCrawlURL(ctx, crawl1, "https://bips.dev/9/", 1); err != nil || !inserted {
		t.Fatalf("first AddCrawlURL() = %v, %v; want inserted", inserted, err)
	}
	if _, inserted, err := s.AddCrawlURL(ctx, crawl1, "https://bips.dev/9/", 1); err != nil || inserted {
		t.Fatalf("duplicate AddCrawlURL() = %v, %v; want not inserted", inserted, err)
	}
	if _, inserted, err := s.AddCrawlURL(ctx, crawl2, "https://bips.dev/9/", 1); err != nil || !inserted {
		t.Fatalf("AddCrawlURL() in another crawl = %v, %v; want inserted", inserted, err)
	}
	if n := count(t, pool, `SELECT count(*) FROM crawl_urls WHERE url = 'https://bips.dev/9/'`); n != 2 {
		t.Errorf("crawl_urls rows = %d, want 2", n)
	}
}

func TestCompleteCreatesFirstVersion(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	_, cuID, _ := s.CreateCrawl(ctx, "bips", "https://bips.dev/9/")

	c := mustComplete(t, s, Outcome{CrawlURLID: cuID, Fetch: testFetch("<html>v1</html>"), Document: testDoc("v1")})
	if c.Result != ResultNewVersion || c.Version != 1 || c.PageID == 0 || c.FetchID == 0 {
		t.Fatalf("Completion = %+v, want new version 1", c)
	}

	cu, _ := s.GetCrawlURL(ctx, cuID)
	if cu.State != StateDone {
		t.Errorf("state = %q, want done", cu.State)
	}
	var title, hash string
	var fetchID int64
	var crawledAt time.Time
	if err := pool.QueryRow(ctx,
		`SELECT title, content_hash, fetch_id, crawled_at FROM document_versions WHERE page_id = $1 AND version = 1`,
		c.PageID).Scan(&title, &hash, &fetchID, &crawledAt); err != nil {
		t.Fatalf("reading version: %v", err)
	}
	wantHash, _ := testDoc("v1").Hash()
	if title != "BIP 9: Version bits" || hash != wantHash || fetchID != c.FetchID || !crawledAt.Equal(testFetch("").FetchedAt) {
		t.Errorf("version row = %q %s %d %v", title, hash, fetchID, crawledAt)
	}
	var status int
	var body []byte
	var etag string
	if err := pool.QueryRow(ctx, `SELECT status_code, body, etag FROM fetches WHERE id = $1`, c.FetchID).
		Scan(&status, &body, &etag); err != nil {
		t.Fatalf("reading fetch: %v", err)
	}
	if status != 200 || string(body) != "<html>v1</html>" || etag != `W/"abc"` {
		t.Errorf("fetch row = %d %q %q", status, body, etag)
	}
}

// TestDuplicateCompletionWritesNothing covers at-least-once delivery: a job
// that runs again after completion must not change anything, including the
// raw fetch the version points to (D-23).
func TestDuplicateCompletionWritesNothing(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	_, cuID, _ := s.CreateCrawl(ctx, "bips", "https://bips.dev/9/")
	first := mustComplete(t, s, Outcome{CrawlURLID: cuID, Fetch: testFetch("<html>original</html>"), Document: testDoc("v1")})

	// The duplicate saw different bytes and content: it still must not write.
	dup := mustComplete(t, s, Outcome{CrawlURLID: cuID, Fetch: testFetch("<html>retry</html>"), Document: testDoc("v2")})
	if dup.Result != ResultAlreadyTerminal {
		t.Fatalf("duplicate Result = %q, want %q", dup.Result, ResultAlreadyTerminal)
	}
	if n := count(t, pool, `SELECT count(*) FROM fetches`); n != 1 {
		t.Errorf("fetches = %d, want 1", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM document_versions`); n != 1 {
		t.Errorf("versions = %d, want 1", n)
	}
	var body []byte
	if err := pool.QueryRow(ctx, `SELECT body FROM fetches WHERE id = $1`, first.FetchID).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(body, []byte("<html>original</html>")) {
		t.Errorf("raw HTML of version 1 changed to %q", body)
	}
}

// TestConcurrentDuplicateCompletions runs the same completion from several
// goroutines at once: exactly one must win.
func TestConcurrentDuplicateCompletions(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	_, cuID, _ := s.CreateCrawl(ctx, "bips", "https://bips.dev/9/")

	const workers = 8
	results := make([]Result, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			c, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: cuID, Fetch: testFetch("<html>x</html>"), Document: testDoc("x")})
			results[i], errs[i] = c.Result, err
		}()
	}
	close(start)
	wg.Wait()

	winners := 0
	for i := range workers {
		if errs[i] != nil {
			t.Fatalf("worker %d error = %v", i, errs[i])
		}
		if results[i] == ResultNewVersion {
			winners++
		} else if results[i] != ResultAlreadyTerminal {
			t.Errorf("worker %d Result = %q", i, results[i])
		}
	}
	if winners != 1 {
		t.Errorf("winners = %d, want 1", winners)
	}
	if n := count(t, pool, `SELECT count(*) FROM fetches`); n != 1 {
		t.Errorf("fetches = %d, want 1", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM document_versions`); n != 1 {
		t.Errorf("versions = %d, want 1", n)
	}
}

// TestRecrawlVersioning covers change detection across crawl runs: unchanged
// content stores a fetch but no version; changed content adds version 2; old
// versions and their raw fetches are untouched.
func TestRecrawlVersioning(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	const url = "https://bips.dev/9/"

	_, cu1, _ := s.CreateCrawl(ctx, "bips", url)
	v1 := mustComplete(t, s, Outcome{CrawlURLID: cu1, Fetch: testFetch("<html>a</html>"), Document: testDoc("same")})

	_, cu2, _ := s.CreateCrawl(ctx, "bips", url)
	unchanged := mustComplete(t, s, Outcome{CrawlURLID: cu2, Fetch: testFetch("<html>a, new markup</html>"), Document: testDoc("same")})
	if unchanged.Result != ResultUnchanged || unchanged.Version != 1 || unchanged.PageID != v1.PageID {
		t.Fatalf("unchanged recrawl = %+v", unchanged)
	}

	_, cu3, _ := s.CreateCrawl(ctx, "bips", url)
	v2 := mustComplete(t, s, Outcome{CrawlURLID: cu3, Fetch: testFetch("<html>b</html>"), Document: testDoc("changed")})
	if v2.Result != ResultNewVersion || v2.Version != 2 || v2.PageID != v1.PageID {
		t.Fatalf("changed recrawl = %+v", v2)
	}

	if n := count(t, pool, `SELECT count(*) FROM fetches WHERE page_id = $1`, v1.PageID); n != 3 {
		t.Errorf("fetches for page = %d, want 3 (one per crawl run)", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM pages`); n != 1 {
		t.Errorf("pages = %d, want 1", n)
	}
	var v1FetchID int64
	var v1Body []byte
	if err := pool.QueryRow(ctx, `
		SELECT dv.fetch_id, f.body FROM document_versions dv JOIN fetches f ON f.id = dv.fetch_id
		WHERE dv.page_id = $1 AND dv.version = 1`, v1.PageID).Scan(&v1FetchID, &v1Body); err != nil {
		t.Fatal(err)
	}
	if v1FetchID != v1.FetchID || string(v1Body) != "<html>a</html>" {
		t.Errorf("version 1 now points to fetch %d with body %q", v1FetchID, v1Body)
	}

	// Reverting to the original content is a change too: it creates version 3.
	_, cu4, _ := s.CreateCrawl(ctx, "bips", url)
	v3 := mustComplete(t, s, Outcome{CrawlURLID: cu4, Fetch: testFetch("<html>a</html>"), Document: testDoc("same")})
	if v3.Result != ResultNewVersion || v3.Version != 3 {
		t.Errorf("revert recrawl = %+v, want new version 3", v3)
	}
}

// TestConcurrentCrawlRunsVersionSamePage completes the same page from several
// crawl runs at once with different content. The page row lock must serialize
// them into versions 1..n without a unique-constraint error.
func TestConcurrentCrawlRunsVersionSamePage(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()

	const runs = 6
	ids := make([]int64, runs)
	for i := range runs {
		_, ids[i], _ = s.CreateCrawl(ctx, "bips", "https://bips.dev/9/")
	}
	errs := make([]error, runs)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range runs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, errs[i] = s.CompleteCrawlURL(ctx, Outcome{
				CrawlURLID: ids[i], Fetch: testFetch("x"), Document: testDoc(strings.Repeat("v", i+1)),
			})
		}()
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("run %d error = %v", i, err)
		}
	}
	if n := count(t, pool, `SELECT count(*) FROM pages`); n != 1 {
		t.Errorf("pages = %d, want 1", n)
	}
	if n := count(t, pool, `SELECT count(DISTINCT version) FROM document_versions WHERE version BETWEEN 1 AND $1`, runs); n != runs {
		t.Errorf("distinct versions 1..%d = %d", runs, n)
	}
}

func TestCompleteWithFailureStoresFetchWithoutVersion(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	_, cuID, _ := s.CreateCrawl(ctx, "bips", "https://bips.dev/99999/")

	f := testFetch("not found")
	f.StatusCode = 404
	c := mustComplete(t, s, Outcome{CrawlURLID: cuID, Fetch: f, FailureReason: "HTTP 404"})
	if c.Result != ResultFailed || c.FetchID == 0 {
		t.Fatalf("Completion = %+v", c)
	}
	cu, _ := s.GetCrawlURL(ctx, cuID)
	if cu.State != StateFailed || cu.LastError != "HTTP 404" {
		t.Errorf("crawl URL = %+v", cu)
	}
	if n := count(t, pool, `SELECT count(*) FROM document_versions`); n != 0 {
		t.Errorf("versions = %d, want 0", n)
	}
}

func TestCompleteRejectsInvalidOutcomes(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	_, cuID, _ := s.CreateCrawl(ctx, "bips", "https://bips.dev/9/")

	invalid := &document.Document{Title: "", Blocks: nil}
	tests := map[string]Outcome{
		"invalid document":  {CrawlURLID: cuID, Fetch: testFetch("x"), Document: invalid},
		"neither":           {CrawlURLID: cuID, Fetch: testFetch("x")},
		"both":              {CrawlURLID: cuID, Fetch: testFetch("x"), Document: testDoc("x"), FailureReason: "x"},
		"missing crawl URL": {CrawlURLID: cuID + 100, Fetch: testFetch("x"), Document: testDoc("x")},
	}
	for name, o := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := s.CompleteCrawlURL(ctx, o); err == nil {
				t.Error("CompleteCrawlURL() error = nil, want an error")
			}
		})
	}
	if n := count(t, pool, `SELECT count(*) FROM fetches`); n != 0 {
		t.Errorf("fetches = %d, want 0 after rejected outcomes", n)
	}
	if cu, _ := s.GetCrawlURL(ctx, cuID); cu.State != StatePending {
		t.Errorf("state = %q, want pending", cu.State)
	}
}

// TestTerminalStatesNeverRegress checks the state guards: done and failed rows
// are never changed by Fail or RecordAttemptError.
func TestTerminalStatesNeverRegress(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()
	_, doneID, _ := s.CreateCrawl(ctx, "bips", "https://bips.dev/9/")
	mustComplete(t, s, Outcome{CrawlURLID: doneID, Fetch: testFetch("x"), Document: testDoc("x")})

	if changed, err := s.Fail(ctx, doneID, "late failure"); err != nil || changed {
		t.Errorf("Fail(done) = %v, %v; want unchanged", changed, err)
	}
	if err := s.RecordAttemptError(ctx, doneID, "late error"); err != nil {
		t.Fatal(err)
	}
	cu, _ := s.GetCrawlURL(ctx, doneID)
	if cu.State != StateDone || cu.LastError != "" {
		t.Errorf("done row became %+v", cu)
	}

	_, pendingID, _ := s.CreateCrawl(ctx, "bips", "https://bips.dev/173/")
	if err := s.RecordAttemptError(ctx, pendingID, "timeout"); err != nil {
		t.Fatal(err)
	}
	if changed, err := s.Fail(ctx, pendingID, "retries exhausted: timeout"); err != nil || !changed {
		t.Fatalf("Fail(pending) = %v, %v; want changed", changed, err)
	}
	if changed, _ := s.Fail(ctx, pendingID, "again"); changed {
		t.Error("Fail(failed) changed the row again")
	}
	cu, _ = s.GetCrawlURL(ctx, pendingID)
	if cu.State != StateFailed || !strings.HasPrefix(cu.LastError, "retries exhausted") {
		t.Errorf("failed row = %+v", cu)
	}
}

// TestSchemaConstraintsRejectInvalidRows checks the database-level schema
// (T4-4): invalid versions are rejected even if application validation were bypassed.
func TestSchemaConstraintsRejectInvalidRows(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	_, cuID, _ := s.CreateCrawl(ctx, "bips", "https://bips.dev/9/")
	c := mustComplete(t, s, Outcome{CrawlURLID: cuID, Fetch: testFetch("x"), Document: testDoc("x")})

	insert := `INSERT INTO document_versions (page_id, version, title, blocks, fields, content_hash, fetch_id, crawled_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, now())`
	hash := strings.Repeat("a", 64)
	tests := map[string][]any{
		"duplicate version": {c.PageID, 1, "t", `[{"type":"paragraph","text":"x"}]`, `{}`, hash, c.FetchID},
		"blank title":       {c.PageID, 2, "  ", `[{"type":"paragraph","text":"x"}]`, `{}`, hash, c.FetchID},
		"empty blocks":      {c.PageID, 2, "t", `[]`, `{}`, hash, c.FetchID},
		"blocks not array":  {c.PageID, 2, "t", `{}`, `{}`, hash, c.FetchID},
		"fields not object": {c.PageID, 2, "t", `[{"type":"paragraph","text":"x"}]`, `[]`, hash, c.FetchID},
		"bad hash":          {c.PageID, 2, "t", `[{"type":"paragraph","text":"x"}]`, `{}`, "xyz", c.FetchID},
		"version zero":      {c.PageID, 0, "t", `[{"type":"paragraph","text":"x"}]`, `{}`, hash, c.FetchID},
	}
	for name, args := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := pool.Exec(ctx, insert, args...); err == nil {
				t.Error("insert succeeded, want a constraint violation")
			}
		})
	}
}

func TestCreateCrawlWithURLsIsAtomic(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()

	urls := []string{"https://bips.dev/3/", "https://bips.dev/9/", "https://bips.dev/173/"}
	crawlID, ids, err := s.CreateCrawlWithURLs(ctx, "bips", urls, SeedOnly(1000))
	if err != nil {
		t.Fatalf("CreateCrawlWithURLs() error = %v", err)
	}
	if len(ids) != 3 {
		t.Fatalf("ids = %v", ids)
	}
	for i, id := range ids {
		cu, err := s.GetCrawlURL(ctx, id)
		if err != nil || cu.URL != urls[i] || cu.CrawlID != crawlID || cu.State != StatePending {
			t.Errorf("crawl URL %d = %+v, %v", id, cu, err)
		}
	}

	// A duplicate is rejected before anything is written.
	if _, _, err := s.CreateCrawlWithURLs(ctx, "bips", []string{"https://bips.dev/3/", "https://bips.dev/3/"}, SeedOnly(1000)); err == nil {
		t.Error("duplicate URLs accepted")
	}
	if _, _, err := s.CreateCrawlWithURLs(ctx, "bips", nil, SeedOnly(1000)); err == nil {
		t.Error("empty URL list accepted")
	}
	// A failing insert rolls back the crawl and every URL already inserted.
	if _, _, err := s.CreateCrawlWithURLs(ctx, "bips", []string{"https://bips.dev/1/", ""}, SeedOnly(1000)); err == nil {
		t.Error("empty URL accepted by the schema")
	}
	if n := count(t, pool, `SELECT count(*) FROM crawls`); n != 1 {
		t.Errorf("crawls = %d, want 1 (failed submissions leave nothing behind)", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM crawl_urls`); n != 3 {
		t.Errorf("crawl_urls = %d, want 3", n)
	}
}

func TestClaimPending(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	_, ids, _ := s.CreateCrawlWithURLs(ctx, "bips", []string{"https://bips.dev/1/", "https://bips.dev/2/", "https://bips.dev/3/"}, SeedOnly(1000))
	_, doneID, _ := s.CreateCrawl(ctx, "bips", "https://bips.dev/4/")
	if _, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: doneID, Fetch: testFetch("a"), Document: testDoc("a")}); err != nil {
		t.Fatal(err)
	}

	first, err := s.ClaimPending(ctx, 2)
	if err != nil {
		t.Fatalf("ClaimPending() error = %v", err)
	}
	if len(first) != 2 || first[0] != ids[0] || first[1] != ids[1] {
		t.Errorf("first claim = %v, want %v", first, ids[:2])
	}
	rest, _ := s.ClaimPending(ctx, 10)
	if len(rest) != 1 || rest[0] != ids[2] {
		t.Errorf("second claim = %v, want [%d] (done rows are never claimed)", rest, ids[2])
	}
	if again, _ := s.ClaimPending(ctx, 10); len(again) != 0 {
		t.Errorf("third claim = %v, want none", again)
	}
	if n := count(t, pool, `SELECT count(*) FROM crawl_urls WHERE state = 'queued' AND enqueued_at IS NOT NULL`); n != 3 {
		t.Errorf("queued rows with enqueued_at = %d, want 3", n)
	}
	if cu, _ := s.GetCrawlURL(ctx, doneID); cu.State != StateDone {
		t.Errorf("done row state = %s", cu.State)
	}
}

func TestConcurrentClaimsAreDisjoint(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()
	urls := make([]string, 200)
	for i := range urls {
		urls[i] = "https://bips.dev/" + strconv.Itoa(i+1) + "/"
	}
	if _, _, err := s.CreateCrawlWithURLs(ctx, "bips", urls, SeedOnly(1000)); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	claimed := map[int64]int{}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				ids, err := s.ClaimPending(ctx, 7)
				if err != nil {
					t.Error(err)
					return
				}
				if len(ids) == 0 {
					return
				}
				mu.Lock()
				for _, id := range ids {
					claimed[id]++
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(claimed) != 200 {
		t.Errorf("claimed %d distinct rows, want 200", len(claimed))
	}
	for id, n := range claimed {
		if n != 1 {
			t.Errorf("row %d claimed %d times", id, n)
		}
	}
}

func TestStaleQueuedRefreshAndFailQueued(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	_, ids, _ := s.CreateCrawlWithURLs(ctx, "bips", []string{"https://bips.dev/1/", "https://bips.dev/2/", "https://bips.dev/3/"}, SeedOnly(1000))
	if _, err := s.ClaimPending(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if stale, _ := s.StaleQueued(ctx, time.Minute, 10); len(stale) != 0 {
		t.Errorf("fresh rows reported stale: %v", stale)
	}
	if _, err := pool.Exec(ctx, `UPDATE crawl_urls SET enqueued_at = now() - interval '10 minutes'`); err != nil {
		t.Fatal(err)
	}
	stale, err := s.StaleQueued(ctx, time.Minute, 2)
	if err != nil || len(stale) != 2 {
		t.Fatalf("StaleQueued() = %v, %v; want 2 rows (limit)", stale, err)
	}

	if ok, err := s.RefreshQueued(ctx, ids[0]); !ok || err != nil {
		t.Errorf("RefreshQueued() = %v, %v", ok, err)
	}
	if ok, err := s.FailQueued(ctx, ids[1], "task archived"); !ok || err != nil {
		t.Errorf("FailQueued() = %v, %v", ok, err)
	}
	if stale, _ := s.StaleQueued(ctx, time.Minute, 10); len(stale) != 1 || stale[0] != ids[2] {
		t.Errorf("after refresh and fail, stale = %v, want [%d]", stale, ids[2])
	}

	// Neither touches a row that is no longer queued: done never regresses.
	if _, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: ids[2], Fetch: testFetch("a"), Document: testDoc("a")}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.RefreshQueued(ctx, ids[2]); ok {
		t.Error("RefreshQueued() changed a done row")
	}
	if ok, _ := s.FailQueued(ctx, ids[2], "late archive"); ok {
		t.Error("FailQueued() changed a done row")
	}
	if ok, _ := s.FailQueued(ctx, ids[1], "again"); ok {
		t.Error("FailQueued() changed a failed row")
	}
	if cu, _ := s.GetCrawlURL(ctx, ids[2]); cu.State != StateDone || cu.LastError != "" {
		t.Errorf("done row = %+v", cu)
	}
	if cu, _ := s.GetCrawlURL(ctx, ids[1]); cu.State != StateFailed || cu.LastError != "task archived" {
		t.Errorf("failed row = %+v", cu)
	}
}

func TestFinishCrawlsAndSummary(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()
	crawlID, ids, _ := s.CreateCrawlWithURLs(ctx, "bips", []string{"https://bips.dev/1/", "https://bips.dev/2/"}, SeedOnly(1000))

	if n, err := s.FinishCrawls(ctx); err != nil || n != 0 {
		t.Errorf("FinishCrawls() with pending rows = %d, %v", n, err)
	}
	if _, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: ids[0], Fetch: testFetch("a"), Document: testDoc("a")}); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.FinishCrawls(ctx); n != 0 {
		t.Errorf("FinishCrawls() with one pending row = %d", n)
	}
	sum, err := s.GetCrawlSummary(ctx, crawlID)
	if err != nil || sum.Status != "running" || sum.Site != "bips" || sum.States[StateDone] != 1 || sum.States[StatePending] != 1 {
		t.Errorf("summary = %+v, %v", sum, err)
	}

	if _, err := s.Fail(ctx, ids[1], "HTTP 404"); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.FinishCrawls(ctx); n != 1 {
		t.Errorf("FinishCrawls() = %d, want 1", n)
	}
	if n, _ := s.FinishCrawls(ctx); n != 0 {
		t.Errorf("second FinishCrawls() = %d, want 0", n)
	}
	sum, _ = s.GetCrawlSummary(ctx, crawlID)
	if sum.Status != "finished" || sum.States[StateDone] != 1 || sum.States[StateFailed] != 1 {
		t.Errorf("summary = %+v", sum)
	}
	if _, err := s.GetCrawlSummary(ctx, 9999); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetCrawlSummary(missing) error = %v, want ErrNotFound", err)
	}
}

// --- Milestone 3, Checkpoint A: links, discovery, limits ---

func crawlWith(t *testing.T, s *Store, seeds []string, opts CrawlOptions) (int64, []int64) {
	t.Helper()
	crawlID, ids, err := s.CreateCrawlWithURLs(context.Background(), "bips", seeds, opts)
	if err != nil {
		t.Fatalf("CreateCrawlWithURLs() error = %v", err)
	}
	return crawlID, ids
}

func TestCompleteStoresLinksIdempotently(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	links := []Link{
		{TargetURL: "https://bips.dev/34/", Text: "BIP 34", Internal: true},
		{TargetURL: "https://bips.dev/34/", Text: "again", Internal: true},
		{TargetURL: "https://github.com/bitcoin/bips", Text: "GitHub"},
		{TargetURL: "https://bips.dev/34/", Text: "BIP 34", Internal: true}, // duplicate within the page
	}
	_, ids := crawlWith(t, s, []string{"https://bips.dev/9/"}, SeedOnly(1))
	c, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: ids[0], Fetch: testFetch("v1"), Document: testDoc("a"), Links: links})
	if err != nil || c.LinksStored != 3 {
		t.Fatalf("CompleteCrawlURL() = %+v, %v; want 3 distinct links", c, err)
	}
	if n := count(t, pool, `SELECT count(*) FROM page_links WHERE source_page_id = $1`, c.PageID); n != 3 {
		t.Errorf("page_links = %d, want 3", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM page_links WHERE internal`); n != 2 {
		t.Errorf("internal links = %d, want 2", n)
	}

	// A duplicate job writes nothing.
	if c2, _ := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: ids[0], Fetch: testFetch("v1"), Document: testDoc("a"), Links: links}); c2.Result != ResultAlreadyTerminal {
		t.Errorf("duplicate = %+v", c2)
	}
	if n := count(t, pool, `SELECT count(*) FROM page_links`); n != 3 {
		t.Errorf("after duplicate: page_links = %d, want 3", n)
	}

	// A re-crawl keeps first_seen, moves last_seen and adds only new links.
	_, ids2 := crawlWith(t, s, []string{"https://bips.dev/9/"}, SeedOnly(1))
	c3, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: ids2[0], Fetch: testFetch("v1"), Document: testDoc("a"),
		Links: []Link{links[0], {TargetURL: "https://bips.dev/65/", Text: "BIP 65", Internal: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if n := count(t, pool, `SELECT count(*) FROM page_links`); n != 4 {
		t.Errorf("after re-crawl: page_links = %d, want 4", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM page_links WHERE target_url = 'https://bips.dev/34/' AND link_text = 'BIP 34'
		AND first_seen_fetch_id = $1 AND last_seen_fetch_id = $2`, c.FetchID, c3.FetchID); n != 1 {
		t.Errorf("re-seen link does not keep first_seen and move last_seen")
	}
	if n := count(t, pool, `SELECT count(*) FROM page_links WHERE link_text = 'again' AND last_seen_fetch_id = $1`, c.FetchID); n != 1 {
		t.Errorf("link not seen again should keep its last_seen")
	}
}

func TestListingPageHasNoVersion(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	_, ids := crawlWith(t, s, []string{"https://bips.dev/"}, CrawlOptions{Mode: ModeFull, MaxPages: 10, MaxDepth: 1})
	links := []Link{{TargetURL: "https://bips.dev/1/", Text: "BIP 1", Internal: true}}
	c, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: ids[0], Fetch: testFetch("<ul>...</ul>"), Listing: true,
		Links: links, Children: []Child{{URL: "https://bips.dev/1/", Depth: 1}}})
	if err != nil || c.Result != ResultListing || c.Version != 0 || c.LinksStored != 1 || c.ChildrenAdded != 1 {
		t.Fatalf("CompleteCrawlURL() = %+v, %v", c, err)
	}
	if cu, _ := s.GetCrawlURL(ctx, ids[0]); cu.State != StateDone {
		t.Errorf("listing row state = %s, want done", cu.State)
	}
	if n := count(t, pool, `SELECT count(*) FROM document_versions`); n != 0 {
		t.Errorf("versions = %d, want 0", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM fetches WHERE crawl_url_id = $1 AND body = '<ul>...</ul>'`, ids[0]); n != 1 {
		t.Errorf("raw response of the listing page not stored")
	}
	// A duplicate job changes nothing.
	if c2, _ := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: ids[0], Fetch: testFetch("x"), Listing: true, Links: links,
		Children: []Child{{URL: "https://bips.dev/2/", Depth: 1}}}); c2.Result != ResultAlreadyTerminal {
		t.Errorf("duplicate = %+v", c2)
	}
	if n := count(t, pool, `SELECT count(*) FROM crawl_urls`); n != 2 {
		t.Errorf("crawl_urls = %d, want 2", n)
	}
}

func TestDiscoveryRespectsDepthPageLimitAndSeenSet(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	crawlID, ids := crawlWith(t, s, []string{"https://bips.dev/", "https://bips.dev/9/"}, CrawlOptions{Mode: ModeFull, MaxPages: 4, MaxDepth: 1})
	c, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: ids[0], Fetch: testFetch("index"), Listing: true, Children: []Child{
		{URL: "https://bips.dev/9/", Depth: 1}, // already in the crawl: the seen set skips it
		{URL: "https://bips.dev/1/", Depth: 1}, // added (3 of 4)
		{URL: "https://bips.dev/1/", Depth: 1}, // duplicate in the same page
		{URL: "https://bips.dev/2/", Depth: 2}, // deeper than max_depth 1
		{URL: "https://bips.dev/3/", Depth: 1}, // added (4 of 4)
		{URL: "https://bips.dev/4/", Depth: 1}, // over the page limit
		{URL: "https://bips.dev/5/", Depth: 0}, // same-depth (pagination), also over the limit
	}})
	if err != nil {
		t.Fatal(err)
	}
	if c.ChildrenAdded != 2 || c.ChildrenTooDeep != 1 || c.ChildrenOverLimit != 2 {
		t.Errorf("completion = %+v, want 2 added, 1 too deep, 2 over the limit", c)
	}
	if n := count(t, pool, `SELECT count(*) FROM crawl_urls WHERE crawl_id = $1`, crawlID); n != 4 {
		t.Errorf("crawl URLs = %d, want exactly max_pages 4", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM crawl_urls WHERE parent_id = $1 AND depth = 1 AND state = 'pending'`, ids[0]); n != 2 {
		t.Errorf("children with parent and depth = %d, want 2", n)
	}
	// The same URL in another crawl run is a separate row (seen set is per crawl, D-13).
	_, other := crawlWith(t, s, []string{"https://bips.dev/"}, CrawlOptions{Mode: ModeFull, MaxPages: 5, MaxDepth: 1})
	if c, _ := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: other[0], Fetch: testFetch("index"), Listing: true,
		Children: []Child{{URL: "https://bips.dev/1/", Depth: 1}}}); c.ChildrenAdded != 1 {
		t.Errorf("other crawl: %+v", c)
	}
}

func TestConcurrentCompletionsNeverExceedMaxPages(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	seeds := []string{"https://bips.dev/1/", "https://bips.dev/2/", "https://bips.dev/3/", "https://bips.dev/4/", "https://bips.dev/5/"}
	crawlID, ids := crawlWith(t, s, seeds, CrawlOptions{Mode: ModeFull, MaxPages: 12, MaxDepth: 1})

	var wg sync.WaitGroup
	added := make([]int, len(ids))
	for i, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var children []Child
			for j := range 10 {
				children = append(children, Child{URL: "https://bips.dev/" + strconv.Itoa(100+10*i+j) + "/", Depth: 1})
			}
			c, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: id, Fetch: testFetch("x"), Document: testDoc(strconv.Itoa(i)), Children: children})
			if err != nil {
				t.Error(err)
				return
			}
			added[i] = c.ChildrenAdded
		}()
	}
	wg.Wait()
	total := 0
	for _, n := range added {
		total += n
	}
	if total != 7 {
		t.Errorf("children added = %d (%v), want 7 (12 pages - 5 seeds)", total, added)
	}
	if n := count(t, pool, `SELECT count(*) FROM crawl_urls WHERE crawl_id = $1`, crawlID); n != 12 {
		t.Errorf("crawl URLs = %d, want exactly 12", n)
	}
}

// TestCrawlCannotFinishBeforeItsChildrenExist: while a parent's completion
// (which inserts its children) is uncommitted, the parent is still queued in
// every other snapshot, so FinishCrawls cannot finish the crawl; after the
// commit, the children are pending.
func TestCrawlCannotFinishBeforeItsChildrenExist(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	crawlID, ids := crawlWith(t, s, []string{"https://bips.dev/"}, CrawlOptions{Mode: ModeFull, MaxPages: 10, MaxDepth: 1})
	if _, err := s.ClaimPending(ctx, 10); err != nil {
		t.Fatal(err)
	}

	// The same writes CompleteCrawlURL makes, held open in one transaction.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, q := range []string{
		`SELECT 1 FROM crawl_urls WHERE id = $1 FOR UPDATE`,
		`SELECT 1 FROM crawls WHERE id = (SELECT crawl_id FROM crawl_urls WHERE id = $1) FOR UPDATE`,
		`INSERT INTO crawl_urls (crawl_id, url, depth, parent_id) SELECT crawl_id, 'https://bips.dev/1/', 1, id FROM crawl_urls WHERE id = $1`,
		`UPDATE crawl_urls SET state = 'done' WHERE id = $1`,
	} {
		if _, err := tx.Exec(ctx, q, ids[0]); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}

	if n, err := s.FinishCrawls(ctx); err != nil || n != 0 {
		t.Fatalf("FinishCrawls() during the parent's completion = %d, %v; want 0", n, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.FinishCrawls(ctx); n != 0 {
		t.Fatalf("FinishCrawls() with a pending child = %d, want 0", n)
	}
	var child int64
	if err := pool.QueryRow(ctx, `SELECT id FROM crawl_urls WHERE parent_id = $1`, ids[0]).Scan(&child); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: child, Fetch: testFetch("x"), Document: testDoc("x")}); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.FinishCrawls(ctx); n != 1 {
		t.Errorf("FinishCrawls() after the last child = %d, want 1", n)
	}
	if sum, _ := s.GetCrawlSummary(ctx, crawlID); sum.Status != "finished" || sum.Options.MaxDepth != 1 || sum.Options.MaxPages != 10 || sum.Options.Mode != ModeFull {
		t.Errorf("summary = %+v", sum)
	}
}

func TestCompleteRejectsInvalidDiscoveryOutcomes(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	_, ids := crawlWith(t, s, []string{"https://bips.dev/9/"}, SeedOnly(1))
	doc := testDoc("x")
	for name, o := range map[string]Outcome{
		"listing and document":      {Fetch: testFetch("x"), Document: doc, Listing: true},
		"listing and failure":       {Fetch: testFetch("x"), Listing: true, FailureReason: "HTTP 404"},
		"failure with links":        {Fetch: testFetch("x"), FailureReason: "HTTP 404", Links: []Link{{TargetURL: "https://bips.dev/1/"}}},
		"failure with children":     {Fetch: testFetch("x"), FailureReason: "HTTP 404", Children: []Child{{URL: "https://bips.dev/1/", Depth: 1}}},
		"link without target":       {Fetch: testFetch("x"), Document: doc, Links: []Link{{Text: "x"}}},
		"child with negative depth": {Fetch: testFetch("x"), Document: doc, Children: []Child{{URL: "https://bips.dev/1/", Depth: -1}}},
	} {
		o.CrawlURLID = ids[0]
		if _, err := s.CompleteCrawlURL(ctx, o); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if n := count(t, pool, `SELECT count(*) FROM fetches`); n != 0 {
		t.Errorf("invalid outcomes wrote %d fetches", n)
	}
	for name, opts := range map[string]CrawlOptions{
		"bad mode":               {Mode: "partial", MaxPages: 1},
		"fewer pages than seeds": {Mode: ModeFull, MaxPages: 0},
		"negative depth":         {Mode: ModeFull, MaxPages: 1, MaxDepth: -1},
	} {
		if _, _, err := s.CreateCrawlWithURLs(ctx, "bips", []string{"https://bips.dev/1/"}, opts); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// --- Milestone 3, Checkpoint C: incremental crawls and HTTP 304 ---

func fetchWith(body, etag, lastModified string, status int) Fetch {
	f := testFetch(body)
	f.StatusCode, f.ETag, f.LastModified = status, etag, lastModified
	return f
}

func TestLatestRepresentation(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()
	const page = "https://bips.dev/9/"

	if _, ok, err := s.LatestRepresentation(ctx, page); ok || err != nil {
		t.Fatalf("unknown page: ok %v, err %v", ok, err)
	}

	// Crawl 1: a successful fetch with validators and two links.
	_, c1 := crawlWith(t, s, []string{page}, CrawlOptions{Mode: ModeFull, MaxPages: 1, MaxDepth: 0})
	first, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: c1[0], Fetch: fetchWith("v1", `W/"v1"`, "Thu, 26 Nov 2026 05:46:21 GMT", 200),
		Document: testDoc("v1"), Links: []Link{
			{TargetURL: "https://bips.dev/34/", Text: "BIP 34", Internal: true, Follow: 1},
			{TargetURL: "https://github.com/", Text: "GitHub"},
		}})
	if err != nil {
		t.Fatal(err)
	}
	// Later failed fetches of the same page are not representations.
	_, c2 := crawlWith(t, s, []string{page}, SeedOnly(1))
	if _, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: c2[0], Fetch: fetchWith("oops", `W/"bad"`, "", 200), FailureReason: "invalid document"}); err != nil {
		t.Fatal(err)
	}
	_, c3 := crawlWith(t, s, []string{page}, SeedOnly(1))
	if _, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: c3[0], Fetch: fetchWith("", `W/"gone"`, "", 404), FailureReason: "HTTP 404"}); err != nil {
		t.Fatal(err)
	}

	r, ok, err := s.LatestRepresentation(ctx, page)
	if err != nil || !ok || r.FetchID != first.FetchID || r.ETag != `W/"v1"` || r.LastModified != "Thu, 26 Nov 2026 05:46:21 GMT" || !r.HasVersion {
		t.Fatalf("representation = %+v, %v, %v; want crawl 1's fetch", r, ok, err)
	}
	if len(r.Links) != 2 || r.Links[0] != (Link{TargetURL: "https://bips.dev/34/", Text: "BIP 34", Internal: true, Follow: 1}) {
		t.Errorf("links = %+v", r.Links)
	}

	// Crawl 4 (an earlier run's page, a new run): the latest successful fetch wins,
	// even without validators, and its link set replaces the old one.
	_, c4 := crawlWith(t, s, []string{page}, SeedOnly(1))
	latest, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: c4[0], Fetch: fetchWith("v2", "", "", 200),
		Document: testDoc("v2"), Links: []Link{{TargetURL: "https://bips.dev/65/", Text: "BIP 65", Internal: true, Follow: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	r, _, _ = s.LatestRepresentation(ctx, page)
	if r.FetchID != latest.FetchID || r.ETag != "" || r.LastModified != "" {
		t.Errorf("representation = %+v, want crawl 4's fetch with no validators", r)
	}
	if len(r.Links) != 1 || r.Links[0].TargetURL != "https://bips.dev/65/" {
		t.Errorf("latest link set = %+v, want only BIP 65 (not every historical link)", r.Links)
	}

	// A page whose latest fetch saw no links has an empty link set.
	_, c5 := crawlWith(t, s, []string{page}, SeedOnly(1))
	if _, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: c5[0], Fetch: fetchWith("v3", "", "", 200), Document: testDoc("v3")}); err != nil {
		t.Fatal(err)
	}
	if r, _, _ := s.LatestRepresentation(ctx, page); len(r.Links) != 0 {
		t.Errorf("links = %+v, want none", r.Links)
	}
}

func TestCompleteNotModified(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	const page = "https://bips.dev/9/"
	links := []Link{
		{TargetURL: "https://bips.dev/34/", Text: "BIP 34", Internal: true, Follow: 1},
		{TargetURL: "https://bips.dev/list/2/", Text: "next", Internal: true, Follow: 2},
	}
	_, c1 := crawlWith(t, s, []string{page}, SeedOnly(1))
	first, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: c1[0], Fetch: fetchWith("v1", `"e1"`, "", 200), Document: testDoc("v1"), Links: links})
	if err != nil {
		t.Fatal(err)
	}

	crawl2, c2 := crawlWith(t, s, []string{page}, CrawlOptions{Mode: ModeIncremental, MaxPages: 10, MaxDepth: 1})
	rep, _, _ := s.LatestRepresentation(ctx, page)
	c, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: c2[0], Fetch: fetchWith("", `"e1"`, "", 304),
		NotModified: &NotModified{RepresentationFetchID: rep.FetchID}, Links: rep.Links,
		Children: []Child{{URL: "https://bips.dev/34/", Depth: 1}, {URL: "https://bips.dev/list/2/", Depth: 0}}})
	if err != nil {
		t.Fatalf("CompleteCrawlURL(304) = %v", err)
	}
	if c.Result != ResultNotModified || c.Version != 1 || c.ChildrenAdded != 2 || c.LinksStored != 2 {
		t.Errorf("completion = %+v", c)
	}
	if cu, _ := s.GetCrawlURL(ctx, c2[0]); cu.State != StateDone || cu.Mode != ModeIncremental {
		t.Errorf("row = %+v", cu)
	}
	if n := count(t, pool, `SELECT count(*) FROM document_versions`); n != 1 {
		t.Errorf("versions = %d, want 1 (304 creates none)", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM fetches WHERE id = $1 AND status_code = 304 AND body = '' AND etag = '"e1"'`, c.FetchID); n != 1 {
		t.Errorf("304 fetch metadata not stored")
	}
	if n := count(t, pool, `SELECT count(*) FROM crawl_urls WHERE crawl_id = $1`, crawl2); n != 3 {
		t.Errorf("crawl URLs = %d, want the seed and 2 children", n)
	}
	// The link set moves to the 304 fetch, so the next 304 finds it again.
	if rep2, _, _ := s.LatestRepresentation(ctx, page); rep2.FetchID != c.FetchID || len(rep2.Links) != 2 || rep2.ETag != `"e1"` {
		t.Errorf("representation after the 304 = %+v", rep2)
	}
	if n := count(t, pool, `SELECT count(*) FROM page_links WHERE first_seen_fetch_id = $1 AND last_seen_fetch_id = $2`, first.FetchID, c.FetchID); n != 2 {
		t.Errorf("links not re-stamped with the 304 fetch")
	}
}

func TestNotModifiedNeedsAValidRepresentation(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	// A listing page: a representation without a version.
	_, l1 := crawlWith(t, s, []string{"https://bips.dev/"}, SeedOnly(1))
	listing, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: l1[0], Fetch: fetchWith("index", `"i1"`, "", 200), Listing: true})
	if err != nil {
		t.Fatal(err)
	}
	// A failed fetch of a document page.
	_, d1 := crawlWith(t, s, []string{"https://bips.dev/9/"}, SeedOnly(1))
	failed, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: d1[0], Fetch: fetchWith("x", `"d1"`, "", 200), FailureReason: "invalid document"})
	if err != nil {
		t.Fatal(err)
	}

	tests := map[string]struct {
		url string
		nm  NotModified
	}{
		"document page without a version":    {"https://bips.dev/", NotModified{RepresentationFetchID: listing.FetchID}},
		"failed fetch as the representation": {"https://bips.dev/9/", NotModified{RepresentationFetchID: failed.FetchID}},
		"another page's fetch":               {"https://bips.dev/9/", NotModified{RepresentationFetchID: listing.FetchID, Listing: true}},
		"unknown fetch":                      {"https://bips.dev/", NotModified{RepresentationFetchID: 9999, Listing: true}},
	}
	for name, tt := range tests {
		_, ids := crawlWith(t, s, []string{tt.url}, SeedOnly(1))
		fetchesBefore := count(t, pool, `SELECT count(*) FROM fetches`)
		nm := tt.nm
		_, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: ids[0], Fetch: fetchWith("", "", "", 304), NotModified: &nm})
		if !errors.Is(err, ErrNoRepresentation) {
			t.Errorf("%s: err = %v, want ErrNoRepresentation", name, err)
		}
		if cu, _ := s.GetCrawlURL(ctx, ids[0]); cu.State != StatePending {
			t.Errorf("%s: row state = %s, want unchanged", name, cu.State)
		}
		if n := count(t, pool, `SELECT count(*) FROM fetches`); n != fetchesBefore {
			t.Errorf("%s: a fetch was written", name)
		}
	}

	// The listing page's own 304 is valid.
	_, l2 := crawlWith(t, s, []string{"https://bips.dev/"}, SeedOnly(1))
	if c, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: l2[0], Fetch: fetchWith("", `"i1"`, "", 304),
		NotModified: &NotModified{RepresentationFetchID: listing.FetchID, Listing: true}}); err != nil || c.Result != ResultNotModified {
		t.Errorf("listing 304 = %+v, %v", c, err)
	}
	// Outcome validation.
	if _, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: l2[0], Fetch: testFetch("x"), Listing: true,
		NotModified: &NotModified{RepresentationFetchID: listing.FetchID}}); err == nil {
		t.Error("listing and not-modified together accepted")
	}
	if _, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: l2[0], Fetch: testFetch("x"), Document: testDoc("x"),
		Links: []Link{{TargetURL: "https://bips.dev/1/", Follow: 7}}}); err == nil {
		t.Error("invalid follow kind accepted")
	}
}

// An incremental crawl loads representation A, then another crawl stores a
// newer fetch B before the 304 is recorded. A's links and validators are
// stale: the 304 is rejected (the worker then fetches unconditionally) and B
// stays the latest representation (D-48).
func TestNotModifiedAgainstASupersededRepresentation(t *testing.T) {
	s, pool := newTestStore(t)
	ctx := context.Background()
	const page = "https://bips.dev/9/"
	linksA := []Link{{TargetURL: "https://bips.dev/34/", Text: "BIP 34", Internal: true, Follow: 1}}
	linksB := []Link{{TargetURL: "https://bips.dev/65/", Text: "BIP 65", Internal: true, Follow: 1}}
	incremental := CrawlOptions{Mode: ModeIncremental, MaxPages: 10, MaxDepth: 1}
	notModified := func(crawlURLID int64, rep Representation) error {
		_, err := s.CompleteCrawlURL(ctx, Outcome{CrawlURLID: crawlURLID, Fetch: fetchWith("", rep.ETag, "", 304),
			NotModified: &NotModified{RepresentationFetchID: rep.FetchID}, Links: rep.Links,
			Children: []Child{{URL: rep.Links[0].TargetURL, Depth: 1}}})
		return err
	}

	_, a := crawlWith(t, s, []string{page}, SeedOnly(1))
	mustComplete(t, s, Outcome{CrawlURLID: a[0], Fetch: fetchWith("v1", `"a"`, "", 200), Document: testDoc("v1"), Links: linksA})
	_, inc := crawlWith(t, s, []string{page}, incremental)
	repA, _, _ := s.LatestRepresentation(ctx, page)
	_, b := crawlWith(t, s, []string{page}, SeedOnly(1))
	fetchB := mustComplete(t, s, Outcome{CrawlURLID: b[0], Fetch: fetchWith("v2", `"b"`, "", 200), Document: testDoc("v2"), Links: linksB}).FetchID

	fetchesBefore := count(t, pool, `SELECT count(*) FROM fetches`)
	if err := notModified(inc[0], repA); !errors.Is(err, ErrNoRepresentation) {
		t.Fatalf("304 against superseded representation: err = %v, want ErrNoRepresentation", err)
	}
	if cu, _ := s.GetCrawlURL(ctx, inc[0]); cu.State != StatePending {
		t.Errorf("row state = %s, want unchanged", cu.State)
	}
	if n := count(t, pool, `SELECT count(*) FROM fetches`); n != fetchesBefore {
		t.Error("a fetch was written")
	}
	repB, _, _ := s.LatestRepresentation(ctx, page)
	if repB.FetchID != fetchB || repB.ETag != `"b"` || len(repB.Links) != 1 || repB.Links[0].TargetURL != "https://bips.dev/65/" {
		t.Errorf("latest representation = %+v, want B with its own links", repB)
	}
	// A 304 against the current representation is accepted.
	if err := notModified(inc[0], repB); err != nil {
		t.Fatalf("304 against the latest representation: %v", err)
	}

	// The newer fetch still in flight: its transaction holds the page row,
	// so the 304 waits for it to commit and then sees it.
	_, inc2 := crawlWith(t, s, []string{page}, incremental)
	repC, _, _ := s.LatestRepresentation(ctx, page)
	_, d := crawlWith(t, s, []string{page}, SeedOnly(1))
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var pageID int64
	if err := tx.QueryRow(ctx, `INSERT INTO pages (site, url) VALUES ('bips', $1)
		ON CONFLICT (url) DO UPDATE SET last_crawled_at = now() RETURNING id`, page).Scan(&pageID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO fetches (crawl_url_id, page_id, status_code, fetched_at, body)
		VALUES ($1, $2, 200, now(), 'v3')`, d[0], pageID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE crawl_urls SET state = 'done' WHERE id = $1`, d[0]); err != nil {
		t.Fatal(err)
	}
	errc := make(chan error, 1)
	go func() { errc <- notModified(inc2[0], repC) }()
	deadline := time.Now().Add(5 * time.Second)
	for count(t, pool, `SELECT count(*) FROM pg_stat_activity
		WHERE datname = current_database() AND wait_event_type = 'Lock'`) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the 304 did not wait for the in-flight fetch's page lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-errc; !errors.Is(err, ErrNoRepresentation) {
		t.Errorf("304 after a concurrent newer fetch: err = %v, want ErrNoRepresentation", err)
	}
}
