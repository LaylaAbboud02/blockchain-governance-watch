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
