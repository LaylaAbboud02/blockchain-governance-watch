// Command aiworker runs every embedding and language-model call of the
// system as queued jobs (D-91): queue ai-query (interactive search and
// answers) and queue ai-index (background indexing) are served by separate
// Asynq servers, so indexing can never take the capacity reserved for
// queries. It also reconciles lost tasks. The default provider is the
// offline mock; real calls need AI_PROVIDER=openrouter and
// AI_EXTERNAL_CALLS=authorized (D-92).
//
// "aiworker probe" runs the synthetic endpoint verification instead (see
// package aiprobe), so the key never leaves this service's image.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai/openrouter"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aiprobe"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/config"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/extract"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/graph"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/index"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/migrations"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/rag"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ratelimit"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/server"
)

const shutdownTimeout = 30 * time.Second

func main() {
	if len(os.Args) > 1 && os.Args[1] == "key-status" {
		if err := keyStatus(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "aiworker key-status:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "probe" {
		if err := probe(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "aiworker probe:", err)
			os.Exit(1)
		}
		return
	}
	if err := run(); err != nil {
		slog.Error("ai-worker exited with error", "error", err)
		os.Exit(1)
	}
}

// keyStatus prints the key limit and account credits (no model call).
func keyStatus(args []string) error {
	fs := flag.NewFlagSet("key-status", flag.ContinueOnError)
	need := fs.Float64("need", 0, "fail unless the key and the account have at least this much left (USD)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	aiCfg, err := ai.LoadConfig(os.Getenv)
	if err != nil {
		return fmt.Errorf("loading AI config: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return aiprobe.KeyStatus(ctx, os.Stdout, aiCfg, *need)
}

// probe runs the synthetic endpoint verification (package aiprobe).
func probe(args []string) error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}
	aiCfg, err := ai.LoadConfig(os.Getenv)
	if err != nil {
		return fmt.Errorf("loading AI config: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connecting to PostgreSQL: %w", err)
	}
	defer pool.Close()
	if err := migrations.RequireCurrent(ctx, pool); err != nil {
		return err
	}
	return aiprobe.Command(ctx, args, os.Stdout, pool, aiCfg)
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}
	if cfg.DatabaseURL == "" || cfg.RedisAddr == "" {
		return errors.New("DATABASE_URL and REDIS_ADDR are required")
	}
	aiCfg, err := ai.LoadConfig(os.Getenv)
	if err != nil {
		return fmt.Errorf("loading AI config: %w", err)
	}
	logger := server.NewLogger(os.Stdout, "ai-worker", cfg.LogLevel)
	provider, err := openrouter.NewProvider(aiCfg)
	if err != nil {
		return err
	}
	if aiCfg.Provider != "mock" {
		logger.Warn("REAL MODEL CALLS ENABLED", "provider", aiCfg.Provider, "budget_usd", aiCfg.BudgetUSD,
			"embed_model", aiCfg.Embed.Model, "routing", aiCfg.Embed.Route.Providers)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connecting to PostgreSQL: %w", err)
	}
	defer pool.Close()
	if err := migrations.RequireCurrent(ctx, pool); err != nil {
		return err
	}
	// The changed-page demonstration (D-105): synthetic site only, gated.
	if on, err := index.EnableDemoSite(ctx, pool, os.Getenv); err != nil {
		return fmt.Errorf("demonstration site refused: %w", err)
	} else if on {
		logger.Warn("DEMONSTRATION SITE ENABLED: only synthetic content is indexed, extracted and searched", "site", index.DemoSite)
	}

	if aiCfg.Provider != "mock" {
		// Per-model request pacing, shared by all ai-workers through Redis.
		rdb := redis.NewClient(&redis.Options{Addr: cfg.RedisAddr, DB: queue.RedisDB})
		defer func() { _ = rdb.Close() }()
		paced := aijobs.NewPaced(provider, ratelimit.New(rdb, aijobs.PacingMaxWait), aiCfg)
		logger.Info("model request pacing", "requests_per_minute", paced.RPM)
		provider = paced
	}

	redisOpt := asynq.RedisClientOpt{Addr: cfg.RedisAddr, DB: queue.RedisDB}
	client := asynq.NewClient(redisOpt)
	defer func() { _ = client.Close() }()
	inspector := asynq.NewInspector(redisOpt)
	defer func() { _ = inspector.Close() }()

	runner := &aijobs.Runner{
		Store: aijobs.NewStore(pool), Client: client, Inspector: inspector, Logger: logger,
		Policy:   queue.RetryPolicy{Base: aiCfg.RetryBaseDelay},
		Timeouts: aijobs.DefaultTimeouts,
	}
	ix := &index.Indexer{Pool: pool, Provider: provider, Ledger: aijobs.NewLedger(pool, aiCfg.BudgetUSD), Cfg: aiCfg, Logger: logger}
	runner.Register(index.JobKind, ix.Handler())
	if m, ok := provider.(*ai.Mock); ok {
		// Offline stand-ins so the pipeline runs end to end without a model:
		// extractive answers, and no extracted edges.
		m.Respond = func(req ai.ChatRequest) (string, error) {
			if req.Schema != nil && req.Schema.Name == extract.Schema().Name {
				return `{"edges":[]}`, nil
			}
			return rag.ExtractiveMock(req)
		}
	}
	(&rag.Service{Pool: pool, Provider: provider, Ledger: ix.Ledger, Cfg: aiCfg, MaxAttempts: 2}).Register(runner)
	runner.Register(extract.JobKind, (&extract.Pilot{Pool: pool, Provider: provider, Ledger: ix.Ledger, Cfg: aiCfg}).Handler())
	runner.Register(graph.JobKind, (&graph.Extractor{Pool: pool, Provider: provider, Ledger: ix.Ledger, Cfg: aiCfg, Logger: logger.With("component", "graph")}).Handler())

	mux := asynq.NewServeMux()
	mux.Handle(aijobs.TaskType, runner)
	var servers []*asynq.Server
	for _, q := range []struct {
		name        string
		concurrency int
	}{{aijobs.QueueQuery, aiCfg.QueryConcurrency}, {aijobs.QueueIndex, aiCfg.IndexConcurrency}} {
		srv := asynq.NewServer(redisOpt, asynq.Config{
			Concurrency:     q.concurrency,
			Queues:          map[string]int{q.name: 1},
			RetryDelayFunc:  runner.RetryDelay,
			ShutdownTimeout: shutdownTimeout,
			Logger:          aijobs.AsynqLogger{L: logger.With("component", "asynq", "queue", q.name)},
			LogLevel:        asynq.WarnLevel,
		})
		if err := srv.Start(mux); err != nil {
			for _, s := range servers {
				s.Shutdown()
			}
			return fmt.Errorf("starting the %s server: %w", q.name, err)
		}
		servers = append(servers, srv)
	}
	go runner.RunReconciler(ctx, aiCfg.ReconcileInterval, aiCfg.StaleAfter)
	logger.Info("ai-worker started", "provider", aiCfg.Provider, "embedding_space", aiCfg.EmbeddingSpace(),
		"query_concurrency", aiCfg.QueryConcurrency, "index_concurrency", aiCfg.IndexConcurrency)

	<-ctx.Done()
	logger.Info("ai-worker stopping")
	for _, s := range servers {
		s.Shutdown()
	}
	logger.Info("ai-worker stopped")
	return nil
}
