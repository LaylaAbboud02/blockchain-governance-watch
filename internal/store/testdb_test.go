package store

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// testDatabaseSuffix is the name suffix a database must have before the
// integration tests will wipe it.
const testDatabaseSuffix = "_test"

// checkTestDatabaseURL refuses any database the integration tests must not
// wipe. They truncate every table, so the target database's name must end in
// "_test"; a development (bgw) or production database is rejected before any
// connection is made.
func checkTestDatabaseURL(raw string) error {
	if raw == "" {
		return errors.New("TEST_DATABASE_URL must be set for integration tests")
	}
	cfg, err := pgx.ParseConfig(raw)
	if err != nil {
		return fmt.Errorf("parsing TEST_DATABASE_URL: %w", err)
	}
	if !strings.HasSuffix(cfg.Database, testDatabaseSuffix) {
		return fmt.Errorf("refusing to run integration tests against database %q: "+
			"they wipe all data, so the database name must end in %q", cfg.Database, testDatabaseSuffix)
	}
	return nil
}

func TestCheckTestDatabaseURL(t *testing.T) {
	tests := []struct {
		name string
		url  string
		ok   bool
	}{
		{"test database", "postgres://bgw:pw@127.0.0.1:55432/bgw_test?sslmode=disable", true},
		{"key-value form", "host=127.0.0.1 user=bgw dbname=bgw_test sslmode=disable", true},
		{"unset", "", false},
		{"development database", "postgres://bgw:pw@postgres:5432/bgw?sslmode=disable", false},
		{"default postgres database", "postgres://bgw:pw@127.0.0.1:5432/postgres", false},
		{"suffix not at the end", "postgres://bgw:pw@127.0.0.1:5432/bgw_test_copy", false},
		{"test without underscore", "postgres://bgw:pw@127.0.0.1:5432/bgwtest", false},
		{"unparseable", "postgres://bgw:pw@127.0.0.1:notaport/bgw_test", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkTestDatabaseURL(tt.url)
			if tt.ok && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !tt.ok && err == nil {
				t.Fatal("expected the database to be refused")
			}
		})
	}
}
