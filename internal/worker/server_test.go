package worker

import (
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/hibiken/asynq"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
)

// TestServerSchedulesRetriesWithThePolicy: the worker's Asynq server uses
// the retry policy for every retry: handler errors (exponential backoff with
// jitter), Retry-After (never shortened) and tasks recovered from a crashed
// worker (asynq.ErrLeaseExpired, POL-3, POL-4, FAIL-1).
func TestServerSchedulesRetriesWithThePolicy(t *testing.T) {
	base := 10 * time.Second
	cfg := serverConfig(ServerOptions{Concurrency: 3, Retry: queue.RetryPolicy{Base: base, Max: time.Minute},
		ShutdownTimeout: 7 * time.Second}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if cfg.Concurrency != 3 || cfg.ShutdownTimeout != 7*time.Second || len(cfg.Queues) != 1 || cfg.Queues[queue.Name] != 1 {
		t.Errorf("config = %+v", cfg)
	}
	if cfg.RetryDelayFunc == nil {
		t.Fatal("no RetryDelayFunc: Asynq's default backoff would be used")
	}
	task := asynq.NewTask(queue.TypeCrawlURL, nil)
	for _, err := range []error{errors.New("HTTP 503"), asynq.ErrLeaseExpired} {
		for n, want := range []time.Duration{base, 2 * base, 4 * base, time.Minute, time.Minute} {
			for range 20 {
				if d := cfg.RetryDelayFunc(n, err, task); d < want/2 || d > want {
					t.Fatalf("%v: retry %d delay %v, want within [%v, %v]", err, n, d, want/2, want)
				}
			}
		}
	}
	ra := &queue.RetryAfterError{Err: errors.New("HTTP 429"), After: 5 * time.Minute}
	if d := cfg.RetryDelayFunc(0, ra, task); d < 5*time.Minute+queue.RetryAfterMargin {
		t.Errorf("Retry-After 5m: delay %v, want at least 5m1s", d)
	}
	if cfg.TaskCheckInterval != 0 || cfg.DelayedTaskCheckInterval != 0 {
		t.Errorf("poll intervals set without PollInterval: %v, %v", cfg.TaskCheckInterval, cfg.DelayedTaskCheckInterval)
	}
}

// TestServerServesOneCrawlQueue: a worker serves the plain-HTTP queue by
// default and only the browser queue in browser mode (D-63).
func TestServerServesOneCrawlQueue(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if q := serverConfig(ServerOptions{Concurrency: 1}, logger).Queues; len(q) != 1 || q[queue.Name] != 1 {
		t.Errorf("default queues = %v, want only %q", q, queue.Name)
	}
	if q := serverConfig(ServerOptions{Concurrency: 1, Queue: queue.BrowserName}, logger).Queues; len(q) != 1 || q[queue.BrowserName] != 1 {
		t.Errorf("browser queues = %v, want only %q", q, queue.BrowserName)
	}
}
