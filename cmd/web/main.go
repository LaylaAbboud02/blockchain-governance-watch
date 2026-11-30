// Command web runs the server-rendered web UI service.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/config"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/server"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/webui"
)

func main() {
	if err := run(); err != nil {
		slog.Error("web exited with error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}
	logger := server.NewLogger(os.Stdout, "web", cfg.LogLevel)

	ui, err := webui.New(webui.Options{Logger: logger, APIBaseURL: cfg.APIBaseURL,
		Client: &http.Client{Timeout: 10 * time.Second}, CookieSecure: cfg.WebCookieSecure})
	if err != nil {
		return fmt.Errorf("initializing web UI: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger.Info("using REST API", "api_base_url", cfg.APIBaseURL, "cookie_secure", cfg.WebCookieSecure)
	return server.RunHTTP(ctx, logger, cfg.HTTPAddr, ui.Routes())
}
