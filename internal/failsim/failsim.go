// Package failsim injects deterministic failures into a local test server's
// responses, so the crawler's failure handling can be reproduced without
// contacting any real site (FAIL-5). The demo fixture server and the
// end-to-end tests use it; the crawler itself never does.
//
// A failure is selected by query parameters on the page URL, so a failing
// URL is still a valid page URL for the site adapter (for the BIPs adapter,
// "/<number>/?fail=503"):
//
//	fail=<status>     answer with this HTTP status (400-599) instead of the page
//	retry_after=<v>   with fail: send "Retry-After: <v>" (seconds or an HTTP date)
//	delay=<duration>  wait this long (a Go duration, at most MaxDelay) before
//	                  answering; longer than the crawler's FETCH_TIMEOUT, this
//	                  is a network timeout. Without fail, the page follows.
//	times=<n>         fail (or delay) only the first n requests for this exact
//	                  URL, then serve the page normally: a temporary failure
//	                  followed by success. Without times, every request fails.
//
// Requests are counted per request URI (path and query as sent), so any
// extra parameter, such as "run=2", starts a fresh count. Requests without
// fail or delay pass through unchanged; invalid parameters get 400.
package failsim

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// Query parameters that select a failure.
const (
	ParamFail       = "fail"
	ParamRetryAfter = "retry_after"
	ParamDelay      = "delay"
	ParamTimes      = "times"
)

// MaxDelay bounds delay, so a held request never ties up the server for long.
const MaxDelay = 5 * time.Minute

// Handler wraps a page handler with failure injection. It is safe for
// concurrent use.
type Handler struct {
	next   http.Handler
	logger *slog.Logger

	mu    sync.Mutex
	count map[string]int // requests seen per request URI, for "times"
}

// New returns next wrapped with failure injection.
func New(next http.Handler, logger *slog.Logger) *Handler {
	return &Handler{next: next, logger: logger, count: map[string]int{}}
}

// spec is a parsed failure request.
type spec struct {
	status     int // 0: no status failure (delay only)
	retryAfter string
	delay      time.Duration
	times      int // 0: every request
}

func (s spec) active() bool { return s.status != 0 || s.delay > 0 }

// parse reads the failure parameters. A query without fail or delay is
// inactive; parameters that only make sense with them are then an error.
func parse(q url.Values) (spec, error) {
	var s spec
	if v := q.Get(ParamFail); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 400 || n > 599 {
			return s, fmt.Errorf("%s=%q: want an HTTP status from 400 to 599", ParamFail, v)
		}
		s.status = n
	}
	if v := q.Get(ParamDelay); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 || d > MaxDelay {
			return s, fmt.Errorf("%s=%q: want a positive Go duration up to %s", ParamDelay, v, MaxDelay)
		}
		s.delay = d
	}
	if v := q.Get(ParamRetryAfter); v != "" {
		if s.status == 0 {
			return s, fmt.Errorf("%s needs %s", ParamRetryAfter, ParamFail)
		}
		s.retryAfter = v
	}
	if v := q.Get(ParamTimes); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return s, fmt.Errorf("%s=%q: want a positive number", ParamTimes, v)
		}
		if !s.active() {
			return s, fmt.Errorf("%s needs %s or %s", ParamTimes, ParamFail, ParamDelay)
		}
		s.times = n
	}
	return s, nil
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s, err := parse(r.URL.Query())
	if err != nil {
		http.Error(w, "failsim: "+err.Error(), http.StatusBadRequest)
		return
	}
	if !s.active() {
		h.next.ServeHTTP(w, r)
		return
	}
	uri := r.URL.RequestURI()
	n := h.seen(uri)
	log := h.logger.With("uri", uri, "request", n)
	if s.times > 0 && n > s.times {
		log.Info("failsim: failures used up; serving the page", "times", s.times)
		h.next.ServeHTTP(w, r)
		return
	}
	if s.delay > 0 {
		t := time.NewTimer(s.delay)
		defer t.Stop()
		select {
		case <-t.C:
		case <-r.Context().Done():
			// The client gave up (its timeout): nothing is written.
			log.Info("failsim: client gave up during the delay", "delay", s.delay, "error", r.Context().Err())
			return
		}
	}
	if s.status == 0 {
		log.Info("failsim: delayed; serving the page", "delay", s.delay)
		h.next.ServeHTTP(w, r)
		return
	}
	if s.retryAfter != "" {
		w.Header().Set("Retry-After", s.retryAfter)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(s.status)
	_, _ = fmt.Fprintf(w, "<html><body><p>failsim: simulated HTTP %d (request %d)</p></body></html>\n", s.status, n)
	log.Info("failsim: simulated failure", "status", s.status, "retry_after", s.retryAfter, "delay", s.delay)
}

// seen counts a request for uri and returns its 1-based number.
func (h *Handler) seen(uri string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.count[uri]++
	return h.count[uri]
}
