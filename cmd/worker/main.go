// Command worker runs a crawl worker: an Asynq server that processes crawl
// tasks through the fetcher, the site adapters and PostgreSQL. It is
// stateless; run several with `docker compose up --scale worker=N`.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/config"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ratelimit"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/robots"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/server"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/production"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sitestop"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/worker"
)

// shutdownTimeout is how long running tasks may finish before Asynq returns
// them to the queue for another worker.
const shutdownTimeout = 10 * time.Second

func main() {
	if err := run(); err != nil {
		slog.Error("worker exited with error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}
	if cfg.DatabaseURL == "" || cfg.RedisAddr == "" {
		return errors.New("DATABASE_URL and REDIS_ADDR are required")
	}
	hostname, err := os.Hostname()
	if err != nil {
		return fmt.Errorf("reading hostname: %w", err)
	}
	logger := server.NewLogger(os.Stdout, "worker", cfg.LogLevel).With("hostname", hostname)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connecting to PostgreSQL: %w", err)
	}
	defer pool.Close()

	registry, err := production.Registry()
	if err != nil {
		return fmt.Errorf("building site registry: %w", err)
	}
	// Without a crawler contact the worker still starts, so the local demo
	// runs from a clean checkout (GR-4), but the fetcher refuses every real
	// site before any network access (D-50, amended by D-54).
	if err := registry.RequireContact(cfg.CrawlerContact); err != nil {
		logger.Warn("CRAWLER_CONTACT is not set: real sites are refused, only local sites are fetched", "error", err)
	}
	// Shared politeness state in Redis: the per-host rate limit (D-47) and
	// the robots.txt cache (D-46). The site-wide stop is in PostgreSQL, with
	// its throttling state in Redis (D-51).
	rdb := redis.NewClient(&redis.Options{Addr: cfg.RedisAddr, DB: queue.RedisDB})
	defer func() { _ = rdb.Close() }()
	limiter := ratelimit.New(rdb, ratelimit.DefaultMaxWait)
	st := store.New(pool)

	opts := fetch.Options{
		Timeout:  cfg.FetchTimeout,
		MaxBytes: cfg.FetchMaxBytes,
		Contact:  cfg.CrawlerContact,
		Limiter:  limiter,
		Stopper:  sitestop.New(st, rdb, logger),
	}
	// robots.txt is fetched without the robots.txt gate, but rate-limited
	// and under the site-wide stop.
	robotsFetcher, err := fetch.New(opts)
	if err != nil {
		return fmt.Errorf("creating robots.txt fetcher: %w", err)
	}
	opts.Gate = robots.NewChecker(rdb, robotsFetcher, robots.Options{})
	fetcher, err := fetch.New(opts)
	if err != nil {
		return fmt.Errorf("creating fetcher: %w", err)
	}

	// Each site is fetched with its configured method (T2-3). No headless
	// browser is deployed yet (O-4), so a browser site would be refused
	// before any network access; the production registry has none.
	handler := worker.NewHandler(st, registry, fetch.Methods{sites.FetchHTTP: fetcher}, logger)
	srv, mux := worker.NewServer(
		asynq.RedisClientOpt{Addr: cfg.RedisAddr, DB: queue.RedisDB},
		handler,
		worker.ServerOptions{
			Concurrency:     cfg.WorkerConcurrency,
			Retry:           queue.RetryPolicy{Base: cfg.RetryBaseDelay},
			ShutdownTimeout: shutdownTimeout,
		},
		logger,
	)
	if err := srv.Start(mux); err != nil {
		return fmt.Errorf("starting worker: %w", err)
	}
	logger.Info("worker started", "concurrency", cfg.WorkerConcurrency, "queue", queue.Name)

	<-ctx.Done()
	logger.Info("worker stopping")
	srv.Shutdown()
	logger.Info("worker stopped")
	return nil
}
