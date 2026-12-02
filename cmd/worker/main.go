// Command worker runs a crawl worker: an Asynq server that processes crawl
// tasks through the fetcher, the site adapters and PostgreSQL. It is
// stateless; run several with `docker compose up --scale worker=N`.
//
// By default it serves the plain-HTTP queue. With BROWSER_WORKER=true it
// serves the browser queue instead, rendering pages in one headless Chrome
// (WORKER_CONCURRENCY tabs at most) whose every request goes through the
// same policy-checked HTTP fetcher (D-59, D-63).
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

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/browser"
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
	// A rendered page's requests queue for the shared rate limit together,
	// so a browser worker lets one wait up to its render timeout (D-80).
	maxWait := ratelimit.DefaultMaxWait
	if cfg.BrowserWorker {
		maxWait = max(maxWait, cfg.RenderTimeout)
	}
	limiter := ratelimit.New(rdb, maxWait)
	st := store.New(pool)
	stops := sitestop.New(st, rdb, logger)

	opts := fetch.Options{
		Timeout:  cfg.FetchTimeout,
		MaxBytes: cfg.FetchMaxBytes,
		Contact:  cfg.CrawlerContact,
		Limiter:  limiter,
		Stopper:  stops,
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

	// Each site is fetched with its configured method (T2-3), and each
	// method has its own queue and workers (D-63): a plain-HTTP worker never
	// receives a browser site's task, and a browser worker only those.
	methods := fetch.Methods{sites.FetchHTTP: fetcher}
	queueName := queue.Name
	if cfg.BrowserWorker {
		bf, err := browser.New(browserOptions(cfg, fetcher, stops))
		if err != nil {
			return fmt.Errorf("creating browser fetcher: %w", err)
		}
		// After the server's shutdown below: no render is running any more.
		defer func() {
			bf.Close()
			logger.Info("browser stopped")
		}()
		methods = fetch.Methods{sites.FetchBrowser: bf}
		queueName = queue.BrowserName
	}
	handler := worker.NewHandler(st, registry, methods, logger)
	srv, mux := worker.NewServer(
		asynq.RedisClientOpt{Addr: cfg.RedisAddr, DB: queue.RedisDB},
		handler,
		worker.ServerOptions{
			Queue:           queueName,
			Concurrency:     cfg.WorkerConcurrency,
			Retry:           queue.RetryPolicy{Base: cfg.RetryBaseDelay},
			ShutdownTimeout: shutdownTimeout,
		},
		logger,
	)
	if err := srv.Start(mux); err != nil {
		return fmt.Errorf("starting worker: %w", err)
	}
	logger.Info("worker started", "concurrency", cfg.WorkerConcurrency, "queue", queueName, "browser", cfg.BrowserWorker,
		"real_sites", cfg.BrowserWorker && cfg.BrowserRealSites)

	<-ctx.Done()
	logger.Info("worker stopping")
	srv.Shutdown()
	logger.Info("worker stopped")
	return nil
}

// browserOptions configures a browser worker's fetcher. Real (non-local)
// sites are rendered only with BROWSER_REAL_SITES=true, each rendered page
// checked by the site-wide stop rules (D-60, D-85). It is off by default
// and in the browser-worker container, so that container renders only
// local test sites; the authorized host-browser operations for Site B
// (scripts/siteb/crawl.sh) turn it on. Every real browser site is also
// pilot-only, so nothing is sent without a stage (D-77, D-78).
func browserOptions(cfg config.Config, httpFetcher *fetch.Fetcher, rendered browser.RenderedObserver) browser.Options {
	return browser.Options{
		HTTP:           httpFetcher,
		ExecPath:       cfg.ChromePath,
		MaxTabs:        cfg.WorkerConcurrency,
		RenderTimeout:  cfg.RenderTimeout,
		MaxBytes:       cfg.FetchMaxBytes,
		Rendered:       rendered,
		AllowRealSites: cfg.BrowserRealSites,
	}
}
