package failsim

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// newServer serves "page" for every path, wrapped with failure injection.
func newServer(t *testing.T) *httptest.Server {
	t.Helper()
	page := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "page")
	})
	srv := httptest.NewServer(New(page, slog.New(slog.NewTextHandler(io.Discard, nil))))
	t.Cleanup(srv.Close)
	return srv
}

func get(t *testing.T, client *http.Client, url string) (int, http.Header, string, error) {
	t.Helper()
	resp, err := client.Get(url)
	if err != nil {
		return 0, nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, string(body), nil
}

func TestPassThroughWithoutFailure(t *testing.T) {
	srv := newServer(t)
	for _, path := range []string{"/1/", "/1/?run=2", "/robots.txt"} {
		code, _, body, err := get(t, srv.Client(), srv.URL+path)
		if err != nil || code != 200 || body != "page" {
			t.Errorf("%s: %d %q %v, want the page", path, code, body, err)
		}
	}
}

func TestAlwaysFails(t *testing.T) {
	srv := newServer(t)
	for i := range 3 {
		code, _, body, err := get(t, srv.Client(), srv.URL+"/1/?fail=503")
		if err != nil || code != 503 || !strings.Contains(body, "simulated HTTP 503") {
			t.Errorf("request %d: %d %q %v, want 503", i+1, code, body, err)
		}
	}
}

func TestRetryAfterIsSent(t *testing.T) {
	srv := newServer(t)
	date := "Wed, 21 Oct 2026 07:28:00 GMT"
	for _, tc := range []struct{ query, want string }{
		{"fail=429&retry_after=2", "2"},
		{"fail=503&retry_after=" + strings.ReplaceAll(date, " ", "%20"), date},
	} {
		code, h, _, err := get(t, srv.Client(), srv.URL+"/1/?"+tc.query)
		if err != nil || code < 429 || h.Get("Retry-After") != tc.want {
			t.Errorf("%s: %d Retry-After %q %v, want %q", tc.query, code, h.Get("Retry-After"), err, tc.want)
		}
	}
}

// TestTemporaryFailureThenSuccess: times=n fails exactly the first n
// requests of that URL; other URLs, and the same path with another query,
// have their own count.
func TestTemporaryFailureThenSuccess(t *testing.T) {
	srv := newServer(t)
	var codes []int
	for range 4 {
		code, _, _, err := get(t, srv.Client(), srv.URL+"/1/?fail=503&times=2")
		if err != nil {
			t.Fatal(err)
		}
		codes = append(codes, code)
	}
	if want := []int{503, 503, 200, 200}; !slices.Equal(codes, want) {
		t.Errorf("codes = %v, want %v", codes, want)
	}
	if code, _, _, _ := get(t, srv.Client(), srv.URL+"/1/?fail=503&times=2&run=2"); code != 503 {
		t.Errorf("a fresh run started with %d, want 503", code)
	}
	if code, _, _, _ := get(t, srv.Client(), srv.URL+"/2/?fail=503&times=2"); code != 503 {
		t.Errorf("another path started with %d, want 503", code)
	}
}

// TestConcurrentRequestsAreCountedExactly: with times=n, exactly n of many
// concurrent requests fail.
func TestConcurrentRequestsAreCountedExactly(t *testing.T) {
	srv := newServer(t)
	var mu sync.Mutex
	failed := 0
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			code, _, _, err := get(t, srv.Client(), srv.URL+"/1/?fail=500&times=5")
			if err != nil {
				t.Error(err)
				return
			}
			if code == 500 {
				mu.Lock()
				failed++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if failed != 5 {
		t.Errorf("%d requests failed, want exactly 5", failed)
	}
}

// TestDelayIsATimeoutForAShorterClient: a client whose timeout is shorter
// than the delay times out; once times is used up the page comes at once.
func TestDelayIsATimeoutForAShorterClient(t *testing.T) {
	srv := newServer(t)
	client := &http.Client{Timeout: 100 * time.Millisecond}
	url := srv.URL + "/1/?delay=2s&times=1"
	start := time.Now()
	if _, _, _, err := get(t, client, url); err == nil {
		t.Fatal("first request succeeded, want a client timeout")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("timeout took %v", elapsed)
	}
	code, _, body, err := get(t, client, url)
	if err != nil || code != 200 || body != "page" {
		t.Errorf("second request: %d %q %v, want the page", code, body, err)
	}
}

func TestDelayThenPageOrFailure(t *testing.T) {
	srv := newServer(t)
	start := time.Now()
	code, _, body, err := get(t, srv.Client(), srv.URL+"/1/?delay=150ms")
	if err != nil || code != 200 || body != "page" || time.Since(start) < 150*time.Millisecond {
		t.Errorf("delay only: %d %q %v after %v", code, body, err, time.Since(start))
	}
	start = time.Now()
	code, _, _, err = get(t, srv.Client(), srv.URL+"/1/?delay=150ms&fail=504")
	if err != nil || code != 504 || time.Since(start) < 150*time.Millisecond {
		t.Errorf("delay and fail: %d %v after %v", code, err, time.Since(start))
	}
}

// TestHeldRequestEndsWhenTheClientGivesUp: a delayed request does not keep
// the handler busy after the client has gone.
func TestHeldRequestEndsWhenTheClientGivesUp(t *testing.T) {
	h := New(http.NotFoundHandler(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/1/?delay=1m", nil)
	done := make(chan struct{})
	go func() { defer close(done); h.ServeHTTP(httptest.NewRecorder(), req) }()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handler still holding the request after the client gave up")
	}
}

func TestInvalidParametersAreRejected(t *testing.T) {
	srv := newServer(t)
	for _, q := range []string{
		"fail=200", "fail=600", "fail=abc", "delay=-1s", "delay=10m", "delay=soon",
		"retry_after=5", "times=2", "fail=503&times=0", "fail=503&times=x",
	} {
		code, _, _, err := get(t, srv.Client(), srv.URL+"/1/?"+q)
		if err != nil || code != 400 {
			t.Errorf("%s: %d %v, want 400", q, code, err)
		}
	}
}
