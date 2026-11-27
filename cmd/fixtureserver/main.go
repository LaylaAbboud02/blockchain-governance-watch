// Command fixtureserver serves the saved, licensed BIP fixtures over HTTP for
// the local Docker Compose demo (D-38, "demo" profile). Workers crawl it as
// the code-defined site http://fixture-server:8080; it never contacts any
// other site. It is a first piece of the local test server (D-10).
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/config"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/server"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
)

func main() {
	if err := run(); err != nil {
		slog.Error("fixture server exited with error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}
	logger := server.NewLogger(os.Stdout, "fixtureserver", cfg.LogLevel)

	pages, err := bips.Fixtures()
	if err != nil {
		return fmt.Errorf("loading fixtures: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger.Info("serving BIP fixtures", "addr", cfg.HTTPAddr, "pages", len(pages))
	return server.RunHTTP(ctx, logger, cfg.HTTPAddr, handler(pages, logger))
}

func handler(pages map[string][]byte, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			_, _ = w.Write([]byte("ok"))
			return
		}
		body, ok := pages[r.URL.Path]
		if !ok || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
			http.NotFound(w, r)
			return
		}
		logger.Info("fixture served", "path", r.URL.Path, "user_agent", r.UserAgent())
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(body)
	})
}
