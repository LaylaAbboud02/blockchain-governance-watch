//go:build integration

// Integration tests against a real PostgreSQL. Run with:
//
//	TEST_DATABASE_URL=postgres://... go test -tags integration ./internal/store/
//
// The database is wiped before each test, so its name must end in "_test"
// (checkTestDatabaseURL); never point this at real data.
package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/migrations"
)

func newTestStore(t *testing.T) (*Store, *pgxpool.Pool) {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if err := checkTestDatabaseURL(url); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	db, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatalf("opening database: %v", err)
	}
	defer func() { _ = db.Close() }()
	if _, err := migrations.Up(ctx, db); err != nil {
		t.Fatalf("migrating: %v", err)
	}

	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatalf("connecting: %v", err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx,
		`TRUNCATE document_versions, fetches, pages, crawl_urls, crawls RESTART IDENTITY CASCADE`); err != nil {
		t.Fatalf("truncating: %v", err)
	}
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
	want := CrawlURL{ID: cuID, CrawlID: crawlID, Site: "bips", URL: "https://bips.dev/9/", State: StatePending}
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
