// Command autoscaler scales the HTTP "worker" containers of one Docker
// Compose project with the length of the plain-HTTP crawl queue (BONUS-1,
// D-87). It runs on the host, next to Docker, never in a container:
//
//	go run ./cmd/autoscaler -project NAME [-f docker-compose.yml]... [-env-file FILE]
//
// Pass the same Compose and env files the project was started with. It
// reads the project's own GET /health (the api service must be running and
// publish port 8080) and logs one JSON line per poll on standard output.
// The policy comes from the AUTOSCALE_* variables (.env.example). Stop it
// with Ctrl-C: it leaves the worker count as it is.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/autoscale"
)

type fileList []string

func (f *fileList) String() string     { return strings.Join(*f, ",") }
func (f *fileList) Set(v string) error { *f = append(*f, v); return nil }

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "autoscaler:", err)
		os.Exit(1)
	}
}

func run() error {
	var files fileList
	project := flag.String("project", "", "Docker Compose project to scale (required)")
	envFile := flag.String("env-file", "", "env file the project was started with (optional)")
	flag.Var(&files, "f", "Compose file the project was started with (repeatable; default docker-compose.yml)")
	flag.Parse()
	if flag.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", flag.Args())
	}
	if err := autoscale.ValidateProject(*project); err != nil {
		return fmt.Errorf("-project: %w", err)
	}
	if len(files) == 0 {
		files = fileList{"docker-compose.yml"}
	}
	cfg, err := autoscale.LoadConfig(os.Getenv)
	if err != nil {
		return err
	}

	unlock, err := autoscale.Lock(os.TempDir(), *project)
	if err != nil {
		return err
	}
	defer func() { _ = unlock() }()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil)).With("service", "autoscaler", "project", *project)
	client := &http.Client{Timeout: 5 * time.Second}
	c := &autoscale.Controller{
		Config: cfg,
		Compose: autoscale.DockerCompose{Project: *project, ComposeFiles: files, EnvFile: *envFile,
			Run: autoscale.ExecRunner},
		Health: func(ctx context.Context, addr string) (autoscale.Metrics, error) {
			return autoscale.FetchHealth(ctx, client, addr)
		},
		Logger: logger,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger.Info("autoscaler started", "min_workers", cfg.MinWorkers, "max_workers", cfg.MaxWorkers,
		"tasks_per_worker", cfg.TasksPerWorker, "interval", cfg.Interval.String(),
		"scale_up_cooldown", cfg.ScaleUpCooldown.String(), "idle_before_scale_down", cfg.IdleBeforeScaleDown.String())
	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()
	for {
		c.Tick(ctx, time.Now())
		select {
		case <-ctx.Done():
			logger.Info("autoscaler stopped; the worker count is left as it is")
			if errors.Is(ctx.Err(), context.Canceled) {
				return nil
			}
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
