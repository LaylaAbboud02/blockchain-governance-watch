package queue

import (
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/hibiken/asynq"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
)

func TestTaskRoundTrip(t *testing.T) {
	task, err := NewTask(42)
	if err != nil {
		t.Fatal(err)
	}
	if task.Type() != TypeCrawlURL || string(task.Payload()) != `{"crawl_url_id":42}` {
		t.Errorf("task = %s %s", task.Type(), task.Payload())
	}
	id, err := ParseTask(task)
	if err != nil || id != 42 {
		t.Errorf("ParseTask() = %d, %v", id, err)
	}
	if TaskID(42) != "crawl-url-42" {
		t.Errorf("TaskID(42) = %q", TaskID(42))
	}
}

func TestNewTaskRejectsInvalidID(t *testing.T) {
	for _, id := range []int64{0, -1} {
		if _, err := NewTask(id); err == nil {
			t.Errorf("NewTask(%d) error = nil", id)
		}
	}
}

func TestParseTaskRejectsBadTasks(t *testing.T) {
	for name, task := range map[string]*asynq.Task{
		"other type": asynq.NewTask("other", []byte(`{"crawl_url_id":1}`)),
		"bad JSON":   asynq.NewTask(TypeCrawlURL, []byte(`{`)),
		"zero ID":    asynq.NewTask(TypeCrawlURL, []byte(`{"crawl_url_id":0}`)),
		"missing ID": asynq.NewTask(TypeCrawlURL, []byte(`{}`)),
	} {
		if _, err := ParseTask(task); err == nil {
			t.Errorf("%s: ParseTask() error = nil", name)
		}
	}
}

func TestRetryPolicyBacksOffExponentially(t *testing.T) {
	low := RetryPolicy{Base: time.Second, Max: time.Minute, jitter: func() float64 { return 0 }}
	high := RetryPolicy{Base: time.Second, Max: time.Minute, jitter: func() float64 { return 0.999999 }}
	err := errors.New("HTTP 503")

	// n retries so far -> backoff Base*2^n, jittered into [backoff/2, backoff).
	for n, backoff := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second, time.Minute, time.Minute} {
		if got := low.Delay(n, err, nil); got != backoff/2 {
			t.Errorf("n=%d: lowest delay = %v, want %v", n, got, backoff/2)
		}
		if got := high.Delay(n, err, nil); got < backoff*99/100 || got > backoff {
			t.Errorf("n=%d: highest delay = %v, want just under %v", n, got, backoff)
		}
	}
	if got := low.Delay(1000, err, nil); got != 30*time.Second {
		t.Errorf("huge n: delay = %v, want capped at Max/2 with zero jitter", got)
	}
}

func TestRetryPolicyJitterVaries(t *testing.T) {
	p := RetryPolicy{Base: time.Second, Max: time.Minute}
	seen := map[time.Duration]bool{}
	for i := 0; i < 50; i++ {
		d := p.Delay(3, errors.New("x"), nil)
		if d < 4*time.Second || d > 8*time.Second {
			t.Fatalf("delay %v outside [4s, 8s]", d)
		}
		seen[d] = true
	}
	if len(seen) < 10 {
		t.Errorf("only %d distinct delays in 50 draws; jitter looks broken", len(seen))
	}
}

func TestRetryPolicyHonorsRetryAfter(t *testing.T) {
	p := RetryPolicy{Base: 10 * time.Millisecond, Max: time.Second, jitter: func() float64 { return 0.5 }}
	wrapped := fmt.Errorf("task: %w", &RetryAfterError{Err: errors.New("HTTP 429"), After: 30 * time.Second})

	if got := p.Delay(0, wrapped, nil); got != 30*time.Second+RetryAfterMargin {
		t.Errorf("Retry-After 30s: delay = %v, want 30s plus the margin (not the 10ms backoff, not the 1s cap)", got)
	}
	long := RetryPolicy{Base: time.Minute, Max: time.Hour, jitter: func() float64 { return 0.5 }}
	short := &RetryAfterError{Err: errors.New("HTTP 429"), After: time.Second}
	if got := long.Delay(4, short, nil); got != long.Delay(4, errors.New("HTTP 429"), nil) {
		t.Errorf("Retry-After shorter than the backoff: delay = %v, want the backoff", got)
	}
}

// TestRetryPolicyNeverShortensLongRetryAfter: delays beyond six hours are
// kept in full; only the worker decides not to wait that long (D-39).
func TestRetryPolicyNeverShortensLongRetryAfter(t *testing.T) {
	p := RetryPolicy{Base: 10 * time.Millisecond, Max: time.Second, jitter: func() float64 { return 0.5 }}
	for _, after := range []time.Duration{
		MaxRetryAfter + time.Second,
		7 * time.Hour,
		48 * time.Hour,
		30 * 24 * time.Hour,
	} {
		err := &RetryAfterError{Err: errors.New("HTTP 429"), After: after}
		if got := p.Delay(0, err, nil); got != after+RetryAfterMargin {
			t.Errorf("Retry-After %v: delay = %v, want %v (never shortened)", after, got, after+RetryAfterMargin)
		}
	}
	longest := &RetryAfterError{Err: errors.New("HTTP 429"), After: time.Duration(math.MaxInt64)}
	if got := p.Delay(0, longest, nil); got != time.Duration(math.MaxInt64) {
		t.Errorf("largest Retry-After: delay = %v, want the largest duration (no overflow)", got)
	}
}

func TestEnqueueOptions(t *testing.T) {
	opts := EnqueueOptions(7, BrowserName, 3, time.Minute)
	if len(opts) != 4 {
		t.Fatalf("len(opts) = %d", len(opts))
	}
	want := []asynq.OptionType{asynq.TaskIDOpt, asynq.QueueOpt, asynq.MaxRetryOpt, asynq.TimeoutOpt}
	for i, o := range opts {
		if o.Type() != want[i] {
			t.Errorf("opts[%d] = %v, want type %v", i, o, want[i])
		}
	}
	if opts[0].Value() != "crawl-url-7" || opts[1].Value() != BrowserName || opts[2].Value() != 3 || opts[3].Value() != time.Minute {
		t.Errorf("option values = %v %v %v %v", opts[0].Value(), opts[1].Value(), opts[2].Value(), opts[3].Value())
	}
}

func TestBrowserSitesHaveTheirOwnQueue(t *testing.T) {
	if NameFor(sites.FetchHTTP) != Name || NameFor(sites.FetchBrowser) != BrowserName || Name == BrowserName {
		t.Fatalf("queues: http %q, browser %q", NameFor(sites.FetchHTTP), NameFor(sites.FetchBrowser))
	}
	if NameFor("") != Name {
		t.Errorf("an unknown method goes to %q, want the HTTP queue (its worker refuses it)", NameFor(""))
	}
}

// TestBrowserTaskTimeoutCoversTheRender: a browser task may fetch the page
// for up to the fetch timeout and then render it for up to the render
// timeout, so its run bound must exceed both together (M5-B gate 2).
func TestBrowserTaskTimeoutCoversTheRender(t *testing.T) {
	tt := NewTaskTimeouts(30*time.Second, 60*time.Second)
	if tt.HTTP != 30*time.Second+TaskTimeoutMargin {
		t.Errorf("HTTP bound = %v", tt.HTTP)
	}
	if tt.Browser <= 90*time.Second || tt.Browser != 90*time.Second+TaskTimeoutMargin {
		t.Errorf("browser bound = %v, want fetch + render + margin", tt.Browser)
	}
	if tt.For(BrowserName) != tt.Browser || tt.For(Name) != tt.HTTP || !tt.Valid() || (TaskTimeouts{}).Valid() {
		t.Error("For or Valid wrong")
	}
}
