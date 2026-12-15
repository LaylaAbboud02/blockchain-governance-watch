// Command api runs the REST API service (Milestone 6). Every route except
// GET /health needs HTTP Basic authentication (D-65). Without complete
// account settings the API still starts, so the stack runs from a clean
// checkout, but every protected route answers 503 until they are set.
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

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/api"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/config"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/graph"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/server"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/production"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

// redisTimeout bounds each Redis call, so a health check of an unreachable
// Redis answers in time.
const redisTimeout = 2 * time.Second

func main() {
	if err := run(); err != nil {
		slog.Error("api exited with error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}
	logger := server.NewLogger(os.Stdout, "api", cfg.LogLevel)
	if cfg.DatabaseURL == "" {
		return errors.New("DATABASE_URL is required")
	}
	if cfg.RedisAddr == "" {
		return errors.New("REDIS_ADDR is required")
	}

	accounts, err := api.NewAccounts(api.Credentials{
		AdminUser: cfg.APIAdminUser, AdminPassword: cfg.APIAdminPassword,
		ViewerUser: cfg.APIViewerUser, ViewerPassword: cfg.APIViewerPassword,
	})
	if err != nil {
		// The message names the missing settings, never their values.
		logger.Warn("every route except GET /health answers 503 until this is fixed", "error", err)
	}
	registry, err := production.Registry()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Connections are opened on first use, so the API starts (and reports
	// itself degraded) while PostgreSQL or Redis is down.
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("configuring PostgreSQL: %w", err)
	}
	defer pool.Close()
	rdb := redis.NewClient(&redis.Options{Addr: cfg.RedisAddr, DB: queue.RedisDB,
		DialTimeout: redisTimeout, ReadTimeout: redisTimeout, WriteTimeout: redisTimeout})
	defer func() { _ = rdb.Close() }()
	redisOpt := asynq.RedisClientOpt{Addr: cfg.RedisAddr, DB: queue.RedisDB,
		DialTimeout: redisTimeout, ReadTimeout: redisTimeout, WriteTimeout: redisTimeout}
	insp := asynq.NewInspector(redisOpt)
	defer func() { _ = insp.Close() }()
	client := asynq.NewClient(redisOpt)
	defer func() { _ = client.Close() }()

	// Search and ask jobs: the API only submits and reads them (D-91).
	aiRunner := &aijobs.Runner{Store: aijobs.NewStore(pool), Client: client, Logger: logger, Timeouts: aijobs.DefaultTimeouts}
	router := api.NewRouter(api.Deps{
		Logger:       logger,
		Store:        store.New(pool),
		Inspector:    insp,
		Enqueuer:     client,
		RedisPing:    func(ctx context.Context) error { return rdb.Ping(ctx).Err() },
		Registry:     registry,
		Accounts:     accounts,
		MaxRetry:     cfg.CrawlMaxRetry,
		TaskTimeouts: queue.NewTaskTimeouts(cfg.FetchTimeout, cfg.RenderTimeout),
		AI:           aiRunner,
		AISettings:   api.AISettings{ChunkConfig: os.Getenv("AI_QUERY_CHUNK_CONFIG")},
		Graph:        graph.Reader{Pool: pool},
	})
	return server.RunHTTP(ctx, logger, cfg.HTTPAddr, router)
}
