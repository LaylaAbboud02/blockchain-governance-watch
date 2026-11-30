package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
)

// healthTimeout bounds each dependency check of GET /health.
const healthTimeout = 2 * time.Second

// Dependency statuses.
const (
	statusOK          = "ok"
	statusDegraded    = "degraded"
	statusUnavailable = "unavailable"
)

// healthResponse is the body of GET /health (API-8). It is public, so it
// holds counts and states only, never URLs, credentials or configuration.
type healthResponse struct {
	// Status is ok when PostgreSQL and Redis answer, degraded otherwise
	// (the response is then 503).
	Status   string     `json:"status"`
	API      string     `json:"api"`
	Postgres dependency `json:"postgres"`
	Redis    dependency `json:"redis"`
	// QueueLength is the number of crawl tasks waiting in the crawl queues
	// (pending, scheduled and waiting to retry), not counting the ones
	// being processed or archived; null when Redis is unavailable.
	QueueLength *int                   `json:"queue_length"`
	Queues      map[string]*queueStats `json:"queues"`
	// ActiveWorkers is the number of running worker processes (one per
	// worker container), from their Asynq heartbeats; null when Redis is
	// unavailable. Workers has the details.
	ActiveWorkers *int         `json:"active_workers"`
	Workers       *workerStats `json:"workers"`
	// CrawlBacklog counts unfinished crawl URLs in PostgreSQL; null when
	// PostgreSQL is unavailable.
	CrawlBacklog *backlog `json:"crawl_backlog"`
}

type dependency struct {
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

// queueStats are one crawl queue's task counts.
type queueStats struct {
	Waiting   int `json:"waiting"` // Pending + Scheduled + Retry
	Pending   int `json:"pending"`
	Scheduled int `json:"scheduled"`
	Retry     int `json:"retry"`
	Active    int `json:"active"`
	Archived  int `json:"archived"` // the dead-letter queue
}

// workerStats distinguish worker processes from their concurrency slots
// and the tasks they are running.
type workerStats struct {
	// Processes is the number of worker processes (Asynq servers) with a
	// live heartbeat that serve a crawl queue. A killed worker disappears
	// once its heartbeat expires.
	Processes int `json:"processes"`
	// ConcurrencySlots is the number of tasks they can run at once (the
	// sum of their WORKER_CONCURRENCY).
	ConcurrencySlots int `json:"concurrency_slots"`
	// ActiveTasks is the number of tasks they are running now.
	ActiveTasks int                     `json:"active_tasks"`
	ByQueue     map[string]*workerStats `json:"by_queue,omitempty"`
}

type backlog struct {
	Pending int `json:"pending"`
	Queued  int `json:"queued"`
}

func (s *server) health(w http.ResponseWriter, r *http.Request) {
	resp := healthResponse{Status: statusOK, API: statusOK,
		Postgres: dependency{Status: statusOK}, Redis: dependency{Status: statusOK}}

	pgCtx, cancel := context.WithTimeout(r.Context(), healthTimeout)
	defer cancel()
	if err := s.Store.Ping(pgCtx); err != nil {
		resp.Postgres = s.unavailable("postgres", err)
	} else if b, err := s.Store.GetBacklog(pgCtx); err != nil {
		resp.Postgres = s.unavailable("postgres", err)
	} else {
		resp.CrawlBacklog = &backlog{Pending: b.Pending, Queued: b.Queued}
	}

	redisCtx, cancel := context.WithTimeout(r.Context(), healthTimeout)
	defer cancel()
	if err := s.RedisPing(redisCtx); err != nil {
		resp.Redis = s.unavailable("redis", err)
	} else if err := s.queueHealth(&resp); err != nil {
		resp.Redis = s.unavailable("redis", err)
		resp.QueueLength, resp.Queues, resp.ActiveWorkers, resp.Workers = nil, nil, nil, nil
	}

	status := http.StatusOK
	if resp.Postgres.Status != statusOK || resp.Redis.Status != statusOK {
		resp.Status = statusDegraded
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, r, status, resp)
}

// unavailable logs a dependency failure and returns its public status. The
// public message is generic: error texts can hold addresses.
func (s *server) unavailable(name string, err error) dependency {
	s.Logger.Warn("health check: dependency unavailable", "dependency", name, "error", err)
	return dependency{Status: statusUnavailable, Error: name + " is not reachable"}
}

// queueHealth fills in the queue and worker statistics from Asynq.
func (s *server) queueHealth(resp *healthResponse) error {
	names, err := s.Inspector.Queues()
	if err != nil {
		return fmt.Errorf("listing queues: %w", err)
	}
	resp.Queues = make(map[string]*queueStats, len(queue.Names))
	length := 0
	for _, q := range queue.Names {
		st := &queueStats{}
		resp.Queues[q] = st
		if !slices.Contains(names, q) { // Asynq creates a queue with its first task
			continue
		}
		info, err := s.Inspector.GetQueueInfo(q)
		if err != nil {
			return fmt.Errorf("reading queue %q: %w", q, err)
		}
		*st = queueStats{Pending: info.Pending, Scheduled: info.Scheduled, Retry: info.Retry,
			Active: info.Active, Archived: info.Archived}
		st.Waiting = st.Pending + st.Scheduled + st.Retry
		length += st.Waiting
	}
	resp.QueueLength = &length

	servers, err := s.Inspector.Servers()
	if err != nil {
		return fmt.Errorf("listing worker servers: %w", err)
	}
	ws := &workerStats{ByQueue: make(map[string]*workerStats, len(queue.Names))}
	for _, q := range queue.Names {
		ws.ByQueue[q] = &workerStats{}
	}
	for _, srv := range servers {
		if srv.Status != "active" {
			continue
		}
		serves := false
		for _, q := range queue.Names {
			if _, ok := srv.Queues[q]; !ok {
				continue
			}
			serves = true
			bq := ws.ByQueue[q]
			bq.Processes++
			bq.ConcurrencySlots += srv.Concurrency
			for _, a := range srv.ActiveWorkers {
				if a.Queue == q {
					bq.ActiveTasks++
				}
			}
		}
		if serves {
			ws.Processes++
			ws.ConcurrencySlots += srv.Concurrency
			ws.ActiveTasks += len(srv.ActiveWorkers)
		}
	}
	resp.Workers = ws
	resp.ActiveWorkers = &ws.Processes
	return nil
}
