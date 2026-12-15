//go:build integration

package migrations_test

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/migrations"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.RunSerialized(m)) }

// TestMigration2KeepsExistingData applies migration 2 to a database that
// holds Milestone 2 rows: they keep their data and get the documented
// defaults. Runs only against the disposable test database.
func TestMigration2KeepsExistingData(t *testing.T) {
	testenv.ResetDatabase(t) // migrated to the latest version and empty
	ctx := context.Background()
	db, err := sql.Open("pgx", testenv.DatabaseURL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() }) // runs after the schema is restored below
	provider, err := migrations.NewProvider(db)
	if err != nil {
		t.Fatal(err)
	}
	// Leave the test database at the latest version for later tests.
	t.Cleanup(func() {
		if _, err := provider.Up(ctx); err != nil {
			t.Errorf("restoring latest schema: %v", err)
		}
	})

	if _, err := provider.DownTo(ctx, 1); err != nil {
		t.Fatalf("migrating down to version 1: %v", err)
	}
	var crawlID, cuID int64
	if err := db.QueryRowContext(ctx, `INSERT INTO crawls (site) VALUES ('bips') RETURNING id`).Scan(&crawlID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx,
		`INSERT INTO crawl_urls (crawl_id, url, state) VALUES ($1, 'https://bips.dev/9/', 'done') RETURNING id`, crawlID,
	).Scan(&cuID); err != nil {
		t.Fatal(err)
	}

	if _, err := provider.UpTo(ctx, 2); err != nil {
		t.Fatalf("applying migration 2: %v", err)
	}
	var mode, url, state string
	var maxPages, maxDepth int
	var parent sql.NullInt64
	if err := db.QueryRowContext(ctx,
		`SELECT c.mode, c.max_pages, c.max_depth, cu.url, cu.state, cu.parent_id
		 FROM crawls c JOIN crawl_urls cu ON cu.crawl_id = c.id WHERE cu.id = $1`, cuID,
	).Scan(&mode, &maxPages, &maxDepth, &url, &state, &parent); err != nil {
		t.Fatal(err)
	}
	if mode != "full" || maxPages != 1000 || maxDepth != 0 || url != "https://bips.dev/9/" || state != "done" || parent.Valid {
		t.Errorf("existing row after migration 2: mode %q, max_pages %d, max_depth %d, url %q, state %q, parent %v",
			mode, maxPages, maxDepth, url, state, parent)
	}
	var links int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM page_links`).Scan(&links); err != nil || links != 0 {
		t.Errorf("page_links: %d rows, %v", links, err)
	}
}

// TestMigration6IndexesExistingDocuments applies migration 6 (full-text
// search, D-66) to a database that already holds document versions, as the
// development database does: every existing version becomes searchable,
// and no stored value changes.
func TestMigration6IndexesExistingDocuments(t *testing.T) {
	testenv.ResetDatabase(t)
	ctx := context.Background()
	db, err := sql.Open("pgx", testenv.DatabaseURL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	provider, err := migrations.NewProvider(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := provider.Up(ctx); err != nil {
			t.Errorf("restoring latest schema: %v", err)
		}
	})
	if _, err := provider.DownTo(ctx, 5); err != nil {
		t.Fatalf("migrating down to version 5: %v", err)
	}

	const blocks = `[{"type":"heading","level":2,"text":"Abstract"},
		{"type":"paragraph","text":"Version bits allow parallel soft fork deployments."},
		{"type":"list","items":["miner signalling"]},
		{"type":"table","header":["Name","Bit"],"rows":[["csv","0"],["segwit","1"]]}]`
	var versionID int64
	err = db.QueryRowContext(ctx, `
		WITH c AS (INSERT INTO crawls (site) VALUES ('bips') RETURNING id),
		cu AS (INSERT INTO crawl_urls (crawl_id, url, state) SELECT id, 'https://bips.dev/9/', 'done' FROM c RETURNING id),
		p AS (INSERT INTO pages (site, url) VALUES ('bips', 'https://bips.dev/9/') RETURNING id),
		f AS (INSERT INTO fetches (crawl_url_id, page_id, status_code, fetched_at, body)
		      SELECT cu.id, p.id, 200, now(), '\x3c703e'::bytea FROM cu, p RETURNING id, page_id)
		INSERT INTO document_versions (page_id, version, title, blocks, fields, content_hash, fetch_id, crawled_at)
		SELECT f.page_id, 1, 'BIP 9: Version bits', $1::jsonb, '{"bip":9}', repeat('a', 64), f.id, now() FROM f
		RETURNING id`, blocks).Scan(&versionID)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := func() string {
		var s string
		if err := db.QueryRowContext(ctx, `SELECT row(id, page_id, version, title, blocks, fields, content_hash, fetch_id, crawled_at, created_at)::text
			FROM document_versions WHERE id = $1`, versionID).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := snapshot()

	if _, err := provider.UpTo(ctx, 6); err != nil {
		t.Fatalf("applying migration 6: %v", err)
	}
	if after := snapshot(); after != before {
		t.Errorf("migration 6 changed a stored version:\nbefore %s\nafter  %s", before, after)
	}
	for _, q := range []string{"version bits", "deployment", "signalling", "segwit", "abstract"} {
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM document_versions
			WHERE search_vector @@ websearch_to_tsquery('english', $1)`, q).Scan(&n); err != nil || n != 1 {
			t.Errorf("%q: %d matches after the migration, %v; want 1", q, n, err)
		}
	}
	var indexed bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_indexes
		WHERE tablename = 'document_versions' AND indexname = 'document_versions_search_idx' AND indexdef LIKE '%USING gin%')`,
	).Scan(&indexed); err != nil || !indexed {
		t.Errorf("GIN index missing: %v", err)
	}
	// The down migration removes only what migration 6 added.
	if _, err := provider.DownTo(ctx, 5); err != nil {
		t.Fatalf("reverting migration 6: %v", err)
	}
	if after := snapshot(); after != before {
		t.Errorf("reverting migration 6 changed a stored version")
	}
}

// insertVersionAsRestore inserts a document version the way pg_restore
// loads one: with an empty search_path and schema-qualified names. The
// generated search_vector column is computed during the insert.
func insertVersionAsRestore(ctx context.Context, db *sql.DB, pageID, fetchID int64) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // never keeps the row
	if _, err := tx.ExecContext(ctx, `SELECT pg_catalog.set_config('search_path', '', true)`); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO public.document_versions (page_id, version, title, blocks, fields, content_hash, fetch_id, crawled_at)
		VALUES ($1, 1, 'BIP 141: Segregated Witness',
		        '[{"type":"paragraph","text":"Segregated witness moves signatures."}]'::jsonb,
		        '{}'::jsonb, pg_catalog.repeat('b', 64), $2, pg_catalog.now())`, pageID, fetchID)
	return err
}

// TestMigration8MakesDumpsRestorable reproduces the Phase 1 restore failure
// (D-88): pg_restore runs with an empty search_path, so recomputing the
// generated search_vector column failed because bgw_search_vector calls
// bgw_blocks_text without a schema. Migration 8 pins the function's
// search_path; reverting it brings the failure back.
func TestMigration8MakesDumpsRestorable(t *testing.T) {
	testenv.ResetDatabase(t)
	ctx := context.Background()
	db, err := sql.Open("pgx", testenv.DatabaseURL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	provider, err := migrations.NewProvider(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := provider.Up(ctx); err != nil {
			t.Errorf("restoring latest schema: %v", err)
		}
	})

	var pageID, fetchID int64
	err = db.QueryRowContext(ctx, `
		WITH c AS (INSERT INTO crawls (site) VALUES ('bips') RETURNING id),
		cu AS (INSERT INTO crawl_urls (crawl_id, url, state) SELECT id, 'https://bips.dev/141/', 'done' FROM c RETURNING id),
		p AS (INSERT INTO pages (site, url) VALUES ('bips', 'https://bips.dev/141/') RETURNING id),
		f AS (INSERT INTO fetches (crawl_url_id, page_id, status_code, fetched_at, body)
		      SELECT cu.id, p.id, 200, now(), '\x3c703e'::bytea FROM cu, p RETURNING id, page_id)
		SELECT page_id, id FROM f`).Scan(&pageID, &fetchID)
	if err != nil {
		t.Fatal(err)
	}

	// Before migration 8: the restore failure, reproduced.
	if _, err := provider.DownTo(ctx, 7); err != nil {
		t.Fatalf("migrating down to version 7: %v", err)
	}
	err = insertVersionAsRestore(ctx, db, pageID, fetchID)
	if err == nil || !strings.Contains(err.Error(), "bgw_blocks_text") {
		t.Fatalf("at version 7, an insert under an empty search_path: got %v, want the bgw_blocks_text error", err)
	}

	// With migration 8: the same insert succeeds and the row is searchable.
	if _, err := provider.UpTo(ctx, 8); err != nil {
		t.Fatalf("applying migration 8: %v", err)
	}
	if err := insertVersionAsRestore(ctx, db, pageID, fetchID); err != nil {
		t.Fatalf("at version 8, an insert under an empty search_path: %v", err)
	}
	var matches bool
	if err := db.QueryRowContext(ctx, `SELECT public.bgw_search_vector('BIP 141', '[{"type":"paragraph","text":"Segregated witness"}]')
		@@ websearch_to_tsquery('english', 'segregated witness')`).Scan(&matches); err != nil || !matches {
		t.Errorf("bgw_search_vector after migration 8: match %v, %v", matches, err)
	}
	var config sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT array_to_string(proconfig, ',') FROM pg_proc
		WHERE oid = 'public.bgw_search_vector(text, jsonb)'::regprocedure`).Scan(&config); err != nil ||
		config.String != "search_path=pg_catalog, public" {
		t.Errorf("bgw_search_vector settings: %q, %v", config.String, err)
	}

	// Reverting migration 8 removes only the setting.
	if _, err := provider.DownTo(ctx, 7); err != nil {
		t.Fatalf("reverting migration 8: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT array_to_string(proconfig, ',') FROM pg_proc
		WHERE oid = 'public.bgw_search_vector(text, jsonb)'::regprocedure`).Scan(&config); err != nil || config.Valid {
		t.Errorf("bgw_search_vector settings after reverting: %q, %v", config.String, err)
	}
}

// TestMigrations9And10AddAISchema applies and reverts the Phase 2 chunk,
// embedding and AI job tables (D-94, D-95, D-91, D-93) and checks the
// constraints that protect vector compatibility and the budget ledger.
func TestMigrations9And10AddAISchema(t *testing.T) {
	testenv.ResetDatabase(t)
	ctx := context.Background()
	db, err := sql.Open("pgx", testenv.DatabaseURL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	provider, err := migrations.NewProvider(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := provider.Up(ctx); err != nil {
			t.Errorf("restoring latest schema: %v", err)
		}
	})
	if _, err := provider.DownTo(ctx, 8); err != nil {
		t.Fatalf("reverting to version 8: %v", err)
	}
	var tables int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM information_schema.tables
		WHERE table_name IN ('chunks', 'embeddings', 'ai_jobs', 'ai_job_events', 'ai_usage')`).Scan(&tables); err != nil || tables != 0 {
		t.Fatalf("after reverting: %d Phase 2 tables, %v", tables, err)
	}
	if _, err := provider.UpTo(ctx, 10); err != nil {
		t.Fatalf("applying migrations 9 and 10: %v", err)
	}

	// A vector must have the declared number of dimensions.
	if _, err := db.ExecContext(ctx, `INSERT INTO embeddings (space, text_hash, dims, embedding)
		VALUES ('s', 'h1', 3, '[1,0,0]'::vector)`); err != nil {
		t.Fatalf("valid embedding: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO embeddings (space, text_hash, dims, embedding)
		VALUES ('s', 'h2', 3, '[1,0]'::vector)`); err == nil {
		t.Error("an embedding with the wrong number of dimensions was accepted")
	}
	var distance float64
	if err := db.QueryRowContext(ctx, `SELECT embedding <=> '[0,1,0]'::vector FROM embeddings WHERE text_hash = 'h1'`).Scan(&distance); err != nil || distance != 1 {
		t.Errorf("cosine distance: %v, %v; want 1", distance, err)
	}
	// A settled usage row needs a cost; a reserved one must not have one.
	if _, err := db.ExecContext(ctx, `INSERT INTO ai_usage (operation, provider, model, state, reserved_usd)
		VALUES ('embed', 'mock', 'm', 'settled', 0.01)`); err == nil {
		t.Error("a settled usage row without a cost was accepted")
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO ai_jobs (kind, queue, payload, max_attempts) VALUES ('x', 'other', '{}', 1)`); err == nil {
		t.Error("a job on an unknown queue was accepted")
	}
}

func TestRequireCurrent(t *testing.T) {
	pool := testenv.ResetDatabase(t)
	ctx := context.Background()
	if err := migrations.RequireCurrent(ctx, pool); err != nil {
		t.Fatalf("at the latest version: %v", err)
	}
	db, err := sql.Open("pgx", testenv.DatabaseURL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	provider, err := migrations.NewProvider(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = provider.Up(ctx) })
	latest, _ := migrations.LatestVersion()
	if _, err := provider.DownTo(ctx, latest-1); err != nil {
		t.Fatal(err)
	}
	if err := migrations.RequireCurrent(ctx, pool); err == nil || !strings.Contains(err.Error(), "run the migrate service") {
		t.Errorf("one migration behind: %v", err)
	}
}
