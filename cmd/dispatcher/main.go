// Command dispatcher reconciles pending crawl work in PostgreSQL with the job queue.
//
// Milestone 1 placeholder: it loads configuration and waits for a shutdown
// signal. Reconciliation arrives with the queue milestone.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/config"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/server"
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
	logger := server.NewLogger(os.Stdout, "dispatcher", cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger.Info("dispatcher started (no reconciliation yet)")
	<-ctx.Done()
	logger.Info("dispatcher stopped")
	return nil
}
