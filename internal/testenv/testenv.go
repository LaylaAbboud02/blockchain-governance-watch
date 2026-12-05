// Package testenv holds the safety checks and setup shared by integration
// tests (build tag "integration") that use PostgreSQL and Redis. The services
// never import it.
//
// Integration tests wipe their databases, so every target is checked first:
//
//   - PostgreSQL: TEST_DATABASE_URL must name a database ending in "_test".
//     Test packages also hold a PostgreSQL advisory lock while they run, so
//     two packages never use the database at the same time, even without
//     "go test -p 1".
//   - Redis: TEST_REDIS_ADDR must be set explicitly and point at a loopback
//     address. Tests use only database 15 (the services use 0), and refuse to
//     wipe it if it holds data that these tests did not create.
package testenv

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib" // database/sql driver for migrations
	"github.com/redis/go-redis/v9"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/migrations"
)

// Environment variables that point the integration tests at disposable services.
const (
	DatabaseURLEnv = "TEST_DATABASE_URL"
	RedisAddrEnv   = "TEST_REDIS_ADDR"
)

// DatabaseSuffix is the name suffix a database must have before tests wipe it.
const DatabaseSuffix = "_test"

// RedisDB is the only Redis database integration tests use and wipe.
const RedisDB = 15

// redisMarkerKey marks a Redis database as owned by these tests. A database
// with keys but no marker is never wiped.
const redisMarkerKey = "bgw:integration-test-db"

// lockKey is the PostgreSQL advisory lock that serializes test packages.
const lockKey int64 = 0x62677774 // "bgwt"

// CheckDatabaseURL refuses a database the integration tests must not wipe:
// its name must end in "_test". No connection is made.
func CheckDatabaseURL(raw string) error {
	if raw == "" {
		return fmt.Errorf("%s must be set for integration tests", DatabaseURLEnv)
	}
	cfg, err := pgx.ParseConfig(raw)
	if err != nil {
		return fmt.Errorf("parsing %s: %w", DatabaseURLEnv, err)
	}
	if !strings.HasSuffix(cfg.Database, DatabaseSuffix) {
		return fmt.Errorf("refusing to run integration tests against database %q: "+
			"they wipe all data, so the database name must end in %q", cfg.Database, DatabaseSuffix)
	}
	return nil
}

// CheckRedisAddr refuses a Redis address that is unset or not on a loopback
// interface, so tests can only reach a disposable local instance.
func CheckRedisAddr(raw string) error {
	if raw == "" {
		return fmt.Errorf("%s must be set for integration tests (a disposable local Redis)", RedisAddrEnv)
	}
	host, port, err := net.SplitHostPort(raw)
	if err != nil || port == "" {
		return fmt.Errorf("%s %q must be host:port", RedisAddrEnv, raw)
	}
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("refusing to run integration tests against Redis %q: only loopback addresses are allowed", raw)
}

// DatabaseURL returns the checked test database URL, or fails the test.
func DatabaseURL(t testing.TB) string {
	t.Helper()
	url := os.Getenv(DatabaseURLEnv)
	if err := CheckDatabaseURL(url); err != nil {
		t.Fatal(err)
	}
	return url
}

// RunSerialized runs a test package's tests while holding the advisory lock
// on the test database, so integration packages never run against it at the
// same time. Call it from TestMain. If TEST_DATABASE_URL is missing or
// unsafe, the tests run unlocked and fail in DatabaseURL.
func RunSerialized(m *testing.M) int {
	url := os.Getenv(DatabaseURLEnv)
	if CheckDatabaseURL(url) != nil {
		return m.Run()
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		fmt.Fprintf(os.Stderr, "testenv: connecting to the test database: %v\n", err)
		return 1
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, lockKey); err != nil {
		fmt.Fprintf(os.Stderr, "testenv: locking the test database: %v\n", err)
		return 1
	}
	defer func() { _, _ = conn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, lockKey) }()
	return m.Run()
}

// ResetDatabase migrates the test database, empties every table and returns
// a pool connected to it. The pool is closed when the test ends.
func ResetDatabase(t testing.TB) *pgxpool.Pool {
	t.Helper()
	url := DatabaseURL(t)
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
		`TRUNCATE site_stops, page_links, document_versions, fetches, pages, crawl_urls, crawls,
			chunks, embeddings, embedding_claims, ai_usage, ai_job_events, ai_jobs RESTART IDENTITY CASCADE`); err != nil {
		t.Fatalf("truncating: %v", err)
	}
	return pool
}

// ResetRedis empties test database 15 of the disposable Redis and returns
// the Asynq connection options for it. It refuses a database that holds keys
// these tests did not create, and never touches any other database.
func ResetRedis(t testing.TB) asynq.RedisClientOpt {
	t.Helper()
	addr := os.Getenv(RedisAddrEnv)
	if err := CheckRedisAddr(addr); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c := redis.NewClient(&redis.Options{Addr: addr, DB: RedisDB})
	defer func() { _ = c.Close() }()

	size, err := c.DBSize(ctx).Result()
	if err != nil {
		t.Fatalf("Redis %s db %d: %v", addr, RedisDB, err)
	}
	if size > 0 {
		marked, err := c.Exists(ctx, redisMarkerKey).Result()
		if err != nil {
			t.Fatalf("Redis %s db %d: %v", addr, RedisDB, err)
		}
		if marked == 0 {
			t.Fatalf("refusing to wipe Redis %s db %d: it holds %d keys not created by these tests", addr, RedisDB, size)
		}
	}
	if err := c.FlushDB(ctx).Err(); err != nil {
		t.Fatalf("flushing Redis %s db %d: %v", addr, RedisDB, err)
	}
	if err := c.Set(ctx, redisMarkerKey, "1", 0).Err(); err != nil {
		t.Fatalf("marking Redis %s db %d: %v", addr, RedisDB, err)
	}
	return asynq.RedisClientOpt{Addr: addr, DB: RedisDB}
}
