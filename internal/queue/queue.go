// Package queue defines the crawl task that the dispatcher enqueues and the
// workers process through Asynq (T3-1, D-24), and the retry delay policy.
package queue

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"strconv"
	"time"

	"github.com/hibiken/asynq"
)

// Names shared by the dispatcher and the workers.
const (
	// Name is the Asynq queue that holds crawl tasks.
	Name = "crawl"
	// TypeCrawlURL is the task type for fetching and storing one crawl URL.
	TypeCrawlURL = "crawl:url"
)

// RedisDB is the Redis database the services use. Integration tests use a
// different one (see internal/testenv).
const RedisDB = 0

// TaskTimeoutMargin is added to the fetch timeout to bound one task run,
// leaving time for extraction and the database transaction.
const TaskTimeoutMargin = 30 * time.Second

// Payload is the body of a crawl task: only the crawl URL's ID. Everything
// else is read from PostgreSQL, the source of truth (D-5).
type Payload struct {
	CrawlURLID int64 `json:"crawl_url_id"`
}

// TaskID is the Asynq task ID of a crawl URL. Asynq refuses a second task
// with the same ID while the first still exists (D-24).
func TaskID(crawlURLID int64) string {
	return "crawl-url-" + strconv.FormatInt(crawlURLID, 10)
}

// NewTask returns the crawl task for a crawl URL.
func NewTask(crawlURLID int64) (*asynq.Task, error) {
	if crawlURLID <= 0 {
		return nil, fmt.Errorf("invalid crawl URL ID %d", crawlURLID)
	}
	body, err := json.Marshal(Payload{CrawlURLID: crawlURLID})
	if err != nil {
		return nil, fmt.Errorf("encoding crawl task: %w", err)
	}
	return asynq.NewTask(TypeCrawlURL, body), nil
}

// ParseTask returns the crawl URL ID of a crawl task.
func ParseTask(t *asynq.Task) (int64, error) {
	if t.Type() != TypeCrawlURL {
		return 0, fmt.Errorf("unexpected task type %q", t.Type())
	}
	var p Payload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		return 0, fmt.Errorf("decoding crawl task: %w", err)
	}
	if p.CrawlURLID <= 0 {
		return 0, fmt.Errorf("invalid crawl URL ID %d in task", p.CrawlURLID)
	}
	return p.CrawlURLID, nil
}

// EnqueueOptions returns the Asynq options for a crawl URL's task: its fixed
// task ID, the crawl queue, the retry limit and the per-run timeout. Tasks
// are not retained after completion, so a task ID only conflicts while the
// task is still pending, scheduled, active, waiting to retry or archived.
func EnqueueOptions(crawlURLID int64, maxRetry int, timeout time.Duration) []asynq.Option {
	return []asynq.Option{
		asynq.TaskID(TaskID(crawlURLID)),
		asynq.Queue(Name),
		asynq.MaxRetry(maxRetry),
		asynq.Timeout(timeout),
	}
}

// RetryAfterError is a retryable task error carrying the server's
// Retry-After delay. The retry policy never retries sooner than After (D-36).
type RetryAfterError struct {
	Err   error
	After time.Duration
}

func (e *RetryAfterError) Error() string {
	return fmt.Sprintf("%v (Retry-After %s)", e.Err, e.After)
}

func (e *RetryAfterError) Unwrap() error { return e.Err }

// RetryPolicy computes retry delays: exponential backoff with jitter, but
// never sooner than a Retry-After the server sent (POL-3, POL-4, D-36).
type RetryPolicy struct {
	// Base is the delay before the first retry.
	Base time.Duration
	// Max caps the backoff (not a server's Retry-After).
	Max time.Duration
	// jitter returns a value in [0, 1); nil means math/rand/v2.
	jitter func() float64
}

// DefaultMaxRetryDelay caps the exponential backoff.
const DefaultMaxRetryDelay = 15 * time.Minute

// MaxRetryAfter is the longest Retry-After the crawler waits for. A longer
// one is never shortened: the worker fails the crawl URL instead of retrying
// early, and the archived task can be retried by an admin later (D-39).
const MaxRetryAfter = 6 * time.Hour

// RetryAfterMargin is added to a server's Retry-After. Asynq stores retry
// times as whole Unix seconds, so a task can become due up to a second
// before the computed time; the margin keeps it from running early.
const RetryAfterMargin = time.Second

// Delay returns the delay before retry n+1, where n is the number of retries
// so far (Asynq's RetryDelayFunc signature). The backoff doubles from Base
// with "equal jitter": a random value between half and all of the doubled
// delay. A Retry-After (plus RetryAfterMargin) is a lower bound.
func (p RetryPolicy) Delay(n int, err error, _ *asynq.Task) time.Duration {
	limit := p.Max
	if limit <= 0 {
		limit = DefaultMaxRetryDelay
	}
	backoff := p.Base
	for i := 0; i < n && backoff < limit; i++ {
		backoff *= 2
	}
	backoff = min(backoff, limit)

	jitter := p.jitter
	if jitter == nil {
		jitter = rand.Float64
	}
	delay := backoff/2 + time.Duration(jitter()*float64(backoff/2))

	var ra *RetryAfterError
	if errors.As(err, &ra) && ra.After > 0 {
		floor := ra.After + RetryAfterMargin
		if floor < ra.After { // overflow: as late as possible, never earlier
			floor = time.Duration(math.MaxInt64)
		}
		delay = max(delay, floor)
	}
	return delay
}
