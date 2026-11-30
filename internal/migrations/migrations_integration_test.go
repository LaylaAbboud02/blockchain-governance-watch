//go:build integration

package migrations_test

import (
	"context"
	"database/sql"
	"os"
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
