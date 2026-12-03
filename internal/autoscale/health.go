package autoscale

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// The queue names of internal/queue, as GET /health reports them.
const (
	httpQueue    = "crawl"
	browserQueue = "crawl-browser"
)

// maxHealthBytes bounds the /health body read; a real one is under 2 KB.
const maxHealthBytes = 64 << 10

// Metrics are the GET /health values the policy uses.
type Metrics struct {
	// Pending tasks of the HTTP crawl queue: the scale-up demand.
	Pending int
	// Other work that keeps the crawl busy (never scale down while > 0).
	Scheduled, Retry, Active      int // HTTP crawl queue
	BrowserWaiting, BrowserActive int
	ActiveTasks                   int // tasks running in any worker
	BacklogPending, BacklogQueued int // unfinished crawl URLs (dispatcher)
	// HTTPProcesses is the number of worker processes serving the HTTP
	// queue with a live heartbeat.
	HTTPProcesses int
}

// Busy reports whether any crawl work is waiting, scheduled, retrying,
// running or not yet dispatched.
func (m Metrics) Busy() bool {
	return m.Pending+m.Scheduled+m.Retry+m.Active+m.BrowserWaiting+m.BrowserActive+
		m.ActiveTasks+m.BacklogPending+m.BacklogQueued > 0
}

// healthBody mirrors the fields of internal/api's healthResponse the
// autoscaler reads. Pointers detect missing fields.
type healthBody struct {
	Status   string `json:"status"`
	Postgres struct {
		Status string `json:"status"`
	} `json:"postgres"`
	Redis struct {
		Status string `json:"status"`
	} `json:"redis"`
	QueueLength   *int                            `json:"queue_length"`
	Queues        map[string]*queueBody           `json:"queues"`
	ActiveWorkers *int                            `json:"active_workers"`
	Workers       *workersBody                    `json:"workers"`
	CrawlBacklog  *struct{ Pending, Queued *int } `json:"crawl_backlog"`
}

type queueBody struct {
	Waiting, Pending, Scheduled, Retry, Active *int
}

type workersBody struct {
	Processes   *int                    `json:"processes"`
	ActiveTasks *int                    `json:"active_tasks"`
	ByQueue     map[string]*workersBody `json:"by_queue"`
}

// ErrMetrics marks metrics the autoscaler must not act on.
var ErrMetrics = errors.New("metrics unusable")

func metricsErr(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrMetrics, fmt.Sprintf(format, args...))
}

// ParseHealth validates a GET /health response and extracts the metrics.
// Anything other than a healthy, complete and self-consistent body is an
// ErrMetrics error.
func ParseHealth(statusCode int, body []byte) (Metrics, error) {
	if statusCode != http.StatusOK {
		return Metrics{}, metricsErr("GET /health answered HTTP %d", statusCode)
	}
	var h healthBody
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(&h); err != nil {
		return Metrics{}, metricsErr("malformed JSON: %v", err)
	}
	// Exactly one JSON value: anything after it, even valid JSON, is a
	// malformed response.
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Metrics{}, metricsErr("unexpected data after the JSON body")
	}
	if h.Status != "ok" || h.Postgres.Status != "ok" || h.Redis.Status != "ok" {
		return Metrics{}, metricsErr("unhealthy: status %q, postgres %q, redis %q", h.Status, h.Postgres.Status, h.Redis.Status)
	}
	if h.QueueLength == nil || h.ActiveWorkers == nil || h.Workers == nil || h.CrawlBacklog == nil || h.Queues == nil {
		return Metrics{}, metricsErr("queue, worker or backlog metrics missing")
	}
	q, b := h.Queues[httpQueue], h.Queues[browserQueue]
	waiting := 0
	for name, qb := range map[string]*queueBody{httpQueue: q, browserQueue: b} {
		if qb == nil || !allSet(qb.Waiting, qb.Pending, qb.Scheduled, qb.Retry, qb.Active) {
			return Metrics{}, metricsErr("queue %q metrics missing", name)
		}
		if !nonNegative(*qb.Waiting, *qb.Pending, *qb.Scheduled, *qb.Retry, *qb.Active) ||
			*qb.Waiting != *qb.Pending+*qb.Scheduled+*qb.Retry {
			return Metrics{}, metricsErr("queue %q counts inconsistent", name)
		}
		waiting += *qb.Waiting
	}
	if *h.QueueLength != waiting {
		return Metrics{}, metricsErr("queue_length %d is not the sum of the waiting tasks %d", *h.QueueLength, waiting)
	}
	w := h.Workers
	hw := w.ByQueue[httpQueue]
	if !allSet(w.Processes, w.ActiveTasks) || hw == nil || !allSet(hw.Processes) ||
		!allSet(h.CrawlBacklog.Pending, h.CrawlBacklog.Queued) {
		return Metrics{}, metricsErr("worker or backlog metrics missing")
	}
	if !nonNegative(*w.Processes, *w.ActiveTasks, *hw.Processes, *h.CrawlBacklog.Pending, *h.CrawlBacklog.Queued) ||
		*hw.Processes > *w.Processes || *h.ActiveWorkers != *w.Processes {
		return Metrics{}, metricsErr("worker or backlog counts inconsistent")
	}
	return Metrics{
		Pending: *q.Pending, Scheduled: *q.Scheduled, Retry: *q.Retry, Active: *q.Active,
		BrowserWaiting: *b.Waiting, BrowserActive: *b.Active,
		ActiveTasks:    *w.ActiveTasks,
		BacklogPending: *h.CrawlBacklog.Pending, BacklogQueued: *h.CrawlBacklog.Queued,
		HTTPProcesses: *hw.Processes,
	}, nil
}

func allSet(vs ...*int) bool {
	for _, v := range vs {
		if v == nil {
			return false
		}
	}
	return true
}

func nonNegative(vs ...int) bool {
	for _, v := range vs {
		if v < 0 {
			return false
		}
	}
	return true
}

// FetchHealth reads GET http://ADDR/health. Redirects are not followed:
// the metrics must come from the project's own /health, so a 3xx answer
// is rejected like any other non-200 status.
func FetchHealth(ctx context.Context, client *http.Client, addr string) (Metrics, error) {
	noRedirect := *client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client = &noRedirect
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/health", nil)
	if err != nil {
		return Metrics{}, metricsErr("building the request: %v", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return Metrics{}, metricsErr("GET /health: %v", err)
	}
	defer func() { _ = resp.Body.Close() }() // read-only body: a close error changes nothing
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxHealthBytes))
	if err != nil {
		return Metrics{}, metricsErr("reading /health: %v", err)
	}
	return ParseHealth(resp.StatusCode, body)
}
