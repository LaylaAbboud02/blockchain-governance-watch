// Command dispatcher moves pending crawl work from PostgreSQL into the job
// queue and reconciles the two (see internal/dispatcher).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/config"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/dispatcher"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/server"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/production"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

func main() {
	if err := run(); err != nil {
		slog.Error("dispatcher exited with error", "error", err)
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
	logger := server.NewLogger(os.Stdout, "dispatcher", cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connecting to PostgreSQL: %w", err)
	}
	defer pool.Close()

	// The registry gives each crawl URL's site its fetch method, which
	// selects the task's queue (browser sites have their own, D-63).
	registry, err := production.Registry()
	if err != nil {
		return fmt.Errorf("building site registry: %w", err)
	}
	d, err := dispatcher.New(store.New(pool), asynq.RedisClientOpt{Addr: cfg.RedisAddr, DB: queue.RedisDB}, dispatcher.Options{
		Interval:     cfg.DispatchInterval,
		StaleAfter:   cfg.DispatchStaleAfter,
		Batch:        cfg.DispatchBatch,
		MaxRetry:     cfg.CrawlMaxRetry,
		TaskTimeouts: queue.NewTaskTimeouts(cfg.FetchTimeout, cfg.RenderTimeout),
		Registry:     registry,
	}, logger)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()

	logger.Info("dispatcher started", "interval", cfg.DispatchInterval.String(),
		"stale_after", cfg.DispatchStaleAfter.String(), "max_retry", cfg.CrawlMaxRetry)
	err = d.Run(ctx)
	logger.Info("dispatcher stopped")
	return err
}
