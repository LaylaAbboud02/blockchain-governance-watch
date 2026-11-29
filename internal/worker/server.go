package worker

import (
	"cmp"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/hibiken/asynq"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
)

// ServerOptions configure the Asynq server that runs crawl tasks.
type ServerOptions struct {
	// Queue is the crawl queue served: queue.Name (plain-HTTP sites, the
	// default when empty) or queue.BrowserName (browser sites).
	Queue       string
	Concurrency int
	Retry       queue.RetryPolicy
	// PollInterval is how often an idle server checks for new and due-retry
	// tasks. Zero keeps Asynq's defaults (1s and 5s); tests use a few milliseconds.
	PollInterval time.Duration
	// ShutdownTimeout is how long running tasks may finish on shutdown before
	// Asynq returns them to the queue.
	ShutdownTimeout time.Duration
}

// NewServer returns an Asynq server that processes the crawl queue with h.
func NewServer(redis asynq.RedisConnOpt, h *Handler, opts ServerOptions, logger *slog.Logger) (*asynq.Server, *asynq.ServeMux) {
	mux := asynq.NewServeMux()
	mux.Handle(queue.TypeCrawlURL, h)
	return asynq.NewServer(redis, serverConfig(opts, logger)), mux
}

// serverConfig is the Asynq configuration of a worker server. Every retry,
// including that of a task recovered from a crashed worker (its lease
// expired), is scheduled by opts.Retry.
func serverConfig(opts ServerOptions, logger *slog.Logger) asynq.Config {
	cfg := asynq.Config{
		Concurrency:     opts.Concurrency,
		Queues:          map[string]int{cmp.Or(opts.Queue, queue.Name): 1},
		RetryDelayFunc:  opts.Retry.Delay,
		ShutdownTimeout: opts.ShutdownTimeout,
		Logger:          asynqLogger{logger.With("component", "asynq")},
		LogLevel:        asynq.WarnLevel,
	}
	if opts.PollInterval > 0 {
		cfg.TaskCheckInterval = opts.PollInterval
		cfg.DelayedTaskCheckInterval = opts.PollInterval
	}
	return cfg
}

// asynqLogger routes Asynq's own log lines to slog.
type asynqLogger struct{ l *slog.Logger }

func (a asynqLogger) Debug(args ...any) { a.l.Debug(fmt.Sprint(args...)) }
func (a asynqLogger) Info(args ...any)  { a.l.Info(fmt.Sprint(args...)) }
func (a asynqLogger) Warn(args ...any)  { a.l.Warn(fmt.Sprint(args...)) }
func (a asynqLogger) Error(args ...any) { a.l.Error(fmt.Sprint(args...)) }
func (a asynqLogger) Fatal(args ...any) {
	a.l.Error(fmt.Sprint(args...))
	os.Exit(1)
}
