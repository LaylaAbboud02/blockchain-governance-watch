package autoscale

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// health builds a GET /health body in the shape of internal/api's
// healthResponse; mutate the map to break it.
func health(pending, active, processes int) map[string]any {
	q := func(p, s, r, a int) map[string]any {
		return map[string]any{"waiting": p + s + r, "pending": p, "scheduled": s, "retry": r, "active": a, "archived": 0}
	}
	return map[string]any{
		"status": "ok", "api": "ok",
		"postgres":       map[string]any{"status": "ok"},
		"redis":          map[string]any{"status": "ok"},
		"queue_length":   pending,
		"queues":         map[string]any{"crawl": q(pending, 0, 0, active), "crawl-browser": q(0, 0, 0, 0)},
		"active_workers": processes,
		"workers": map[string]any{"processes": processes, "concurrency_slots": 4 * processes, "active_tasks": active,
			"by_queue": map[string]any{
				"crawl":         map[string]any{"processes": processes, "concurrency_slots": 4 * processes, "active_tasks": active},
				"crawl-browser": map[string]any{"processes": 0, "concurrency_slots": 0, "active_tasks": 0},
			}},
		"crawl_backlog": map[string]any{"pending": 0, "queued": pending + active},
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseHealth(t *testing.T) {
	m, err := ParseHealth(200, mustJSON(t, health(60, 3, 2)))
	if err != nil {
		t.Fatal(err)
	}
	want := Metrics{Pending: 60, Active: 3, ActiveTasks: 3, BacklogQueued: 63, HTTPProcesses: 2}
	if m != want {
		t.Fatalf("got %+v, want %+v", m, want)
	}

	broken := map[string]func(h map[string]any){
		"degraded":            func(h map[string]any) { h["status"] = "degraded" },
		"redis unavailable":   func(h map[string]any) { h["redis"] = map[string]any{"status": "unavailable"} },
		"queue_length null":   func(h map[string]any) { h["queue_length"] = nil },
		"workers missing":     func(h map[string]any) { delete(h, "workers") },
		"backlog null":        func(h map[string]any) { h["crawl_backlog"] = nil },
		"crawl queue missing": func(h map[string]any) { delete(h["queues"].(map[string]any), "crawl") },
		"pending missing": func(h map[string]any) {
			delete(h["queues"].(map[string]any)["crawl"].(map[string]any), "pending")
		},
		"negative count": func(h map[string]any) {
			h["queues"].(map[string]any)["crawl"].(map[string]any)["active"] = -1
		},
		"waiting not the sum": func(h map[string]any) {
			h["queues"].(map[string]any)["crawl"].(map[string]any)["waiting"] = 1
		},
		"queue_length not the sum": func(h map[string]any) { h["queue_length"] = 7 },
		"http processes above total": func(h map[string]any) {
			h["workers"].(map[string]any)["by_queue"].(map[string]any)["crawl"].(map[string]any)["processes"] = 9
		},
		"active_workers mismatch": func(h map[string]any) { h["active_workers"] = 5 },
		"wrong type":              func(h map[string]any) { h["queue_length"] = "many" },
	}
	for name, mutate := range broken {
		t.Run(name, func(t *testing.T) {
			h := health(60, 3, 2)
			mutate(h)
			if _, err := ParseHealth(200, mustJSON(t, h)); !errors.Is(err, ErrMetrics) {
				t.Fatalf("got %v, want ErrMetrics", err)
			}
		})
	}
	for name, tc := range map[string]struct {
		code int
		body string
	}{
		"HTTP 503":            {503, string(mustJSON(t, health(0, 0, 1)))},
		"not JSON":            {200, "<html>"},
		"truncated":           {200, `{"status":"ok"`},
		"empty":               {200, ""},
		"trailing garbage":    {200, string(mustJSON(t, health(0, 0, 1))) + "garbage"},
		"trailing JSON value": {200, string(mustJSON(t, health(0, 0, 1))) + `{"status":"ok"}`},
		"two bodies":          {200, string(mustJSON(t, health(0, 0, 1))) + "\n" + string(mustJSON(t, health(500, 0, 1)))},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseHealth(tc.code, []byte(tc.body)); !errors.Is(err, ErrMetrics) {
				t.Fatalf("got %v, want ErrMetrics", err)
			}
		})
	}
}

func TestFetchHealth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(health(30, 0, 1))
	}))
	defer srv.Close()
	m, err := FetchHealth(context.Background(), srv.Client(), strings.TrimPrefix(srv.URL, "http://"))
	if err != nil || m.Pending != 30 {
		t.Fatalf("got %+v, %v", m, err)
	}

	// A redirect, even to a healthy /health elsewhere, is not followed.
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(health(500, 0, 1))
	}))
	defer other.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/health", http.StatusFound)
	}))
	defer redirect.Close()
	if _, err := FetchHealth(context.Background(), redirect.Client(), strings.TrimPrefix(redirect.URL, "http://")); !errors.Is(err, ErrMetrics) {
		t.Fatalf("redirect: got %v, want ErrMetrics", err)
	}
	if redirect.Client().CheckRedirect != nil {
		t.Fatal("FetchHealth changed the caller's client")
	}

	srv.Close()
	if _, err := FetchHealth(context.Background(), srv.Client(), strings.TrimPrefix(srv.URL, "http://")); !errors.Is(err, ErrMetrics) {
		t.Fatalf("unreachable API: got %v, want ErrMetrics", err)
	}
}

func TestDemandThresholdsAndBounds(t *testing.T) {
	c := Config{MinWorkers: 1, MaxWorkers: 4, TasksPerWorker: 25}
	for pending, want := range map[int]int{0: 1, 1: 1, 25: 1, 26: 2, 50: 2, 51: 3, 75: 3, 76: 4, 100: 4, 101: 4, 5000: 4} {
		if got := c.Demand(pending); got != want {
			t.Errorf("Demand(%d) = %d, want %d", pending, got, want)
		}
	}
	c = Config{MinWorkers: 2, MaxWorkers: 3, TasksPerWorker: 10}
	if c.Demand(0) != 2 || c.Demand(1000) != 3 {
		t.Errorf("bounds 2..3 not applied: %d, %d", c.Demand(0), c.Demand(1000))
	}
}

func TestLoadConfig(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	c, err := LoadConfig(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.MinWorkers != 1 || c.MaxWorkers != 4 || c.TasksPerWorker != 25 || c.Interval != 2*time.Second ||
		c.ScaleUpCooldown != 10*time.Second || c.IdleBeforeScaleDown != 30*time.Second {
		t.Fatalf("defaults: %+v", c)
	}
	c, err = LoadConfig(env(map[string]string{"AUTOSCALE_MAX_WORKERS": "3", "AUTOSCALE_INTERVAL": "1s"}))
	if err != nil || c.MaxWorkers != 3 || c.Interval != time.Second {
		t.Fatalf("overrides: %+v, %v", c, err)
	}
	for name, kv := range map[string]map[string]string{
		"min 0":                {"AUTOSCALE_MIN_WORKERS": "0"},
		"max below min":        {"AUTOSCALE_MIN_WORKERS": "3", "AUTOSCALE_MAX_WORKERS": "2"},
		"max above limit":      {"AUTOSCALE_MAX_WORKERS": "9"},
		"not a number":         {"AUTOSCALE_MAX_WORKERS": "four"},
		"tasks per worker 0":   {"AUTOSCALE_TASKS_PER_WORKER": "0"},
		"interval too short":   {"AUTOSCALE_INTERVAL": "10ms"},
		"interval too long":    {"AUTOSCALE_INTERVAL": "2m"},
		"bad duration":         {"AUTOSCALE_SCALE_UP_COOLDOWN": "10"},
		"negative cooldown":    {"AUTOSCALE_SCALE_UP_COOLDOWN": "-1s"},
		"idle too short":       {"AUTOSCALE_IDLE_BEFORE_SCALE_DOWN": "1s"},
		"idle below interval":  {"AUTOSCALE_INTERVAL": "50s", "AUTOSCALE_IDLE_BEFORE_SCALE_DOWN": "30s"},
		"idle above the limit": {"AUTOSCALE_IDLE_BEFORE_SCALE_DOWN": "2h"},
	} {
		if _, err := LoadConfig(env(kv)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// fakeCompose simulates the project's worker containers.
type fakeCompose struct {
	running  int
	countErr error
	addr     string
	addrErr  error
	scaleErr error
	imageErr error
	scales   []int
}

func (f *fakeCompose) ImagesPresent(context.Context) error { return f.imageErr }

func (f *fakeCompose) RunningWorkers(context.Context) (int, error) { return f.running, f.countErr }
func (f *fakeCompose) APIAddress(context.Context) (string, error) {
	return cmpOr(f.addr, "127.0.0.1:18080"), f.addrErr
}
func (f *fakeCompose) ScaleWorkers(_ context.Context, n int) error {
	f.scales = append(f.scales, n)
	if f.scaleErr != nil {
		return f.scaleErr
	}
	f.running = n
	return nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// harness drives a Controller with scripted metrics and a fake clock.
type harness struct {
	t       *testing.T
	c       *Controller
	compose *fakeCompose
	metrics Metrics
	mErr    error
	now     time.Time
}

func newHarness(t *testing.T, running int) *harness {
	h := &harness{t: t, compose: &fakeCompose{running: running}, now: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)}
	h.c = &Controller{
		Config: Config{MinWorkers: 1, MaxWorkers: 4, TasksPerWorker: 25, Interval: 2 * time.Second,
			ScaleUpCooldown: 10 * time.Second, IdleBeforeScaleDown: 30 * time.Second},
		Compose: h.compose,
		Health: func(context.Context, string) (Metrics, error) {
			m := h.metrics
			if m.HTTPProcesses < 0 { // -1: as many processes as containers
				m.HTTPProcesses = h.compose.running
			}
			return m, h.mErr
		},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	return h
}

// busy sets metrics with pending HTTP tasks and running tasks.
func (h *harness) set(pending, active int) {
	h.metrics = Metrics{Pending: pending, Active: active, ActiveTasks: active,
		BacklogQueued: pending + active, HTTPProcesses: -1}
}

// step advances the clock by d and ticks.
func (h *harness) step(d time.Duration) Result {
	h.now = h.now.Add(d)
	return h.c.Tick(context.Background(), h.now)
}

func (h *harness) expect(r Result, action string, running int) {
	h.t.Helper()
	if r.Action != action || h.compose.running != running {
		h.t.Fatalf("at %s: action %s (%s), %d running; want %s, %d running",
			h.now.Format("15:04:05"), r.Action, r.Reason, h.compose.running, action, running)
	}
}

func TestScaleUpWithQueueLength(t *testing.T) {
	h := newHarness(t, 1)
	h.set(20, 4)
	h.expect(h.step(0), ActionHold, 1) // 20 pending: one worker is enough
	h.set(60, 4)
	r := h.step(2 * time.Second)
	h.expect(r, ActionScaleUp, 3)
	if r.Demand != 3 || r.Target != 3 || r.After != 3 || r.Actual != 1 {
		t.Fatalf("result %+v", r)
	}
	h.set(400, 12)
	h.expect(h.step(2*time.Second), ActionHold, 3) // cooldown
	h.expect(h.step(6*time.Second), ActionHold, 3) // 8 s after the scale-up
	h.expect(h.step(2*time.Second), ActionScaleUp, 4)
	h.set(5000, 16)
	h.expect(h.step(20*time.Second), ActionHold, 4) // never above the maximum
	if !slices.Equal(h.compose.scales, []int{3, 4}) {
		t.Fatalf("scale commands %v", h.compose.scales)
	}
}

func TestNoScaleDownWhileWorkRemains(t *testing.T) {
	h := newHarness(t, 4)
	cases := []Metrics{
		{Pending: 3},                       // a few pending tasks: demand 1, but busy
		{Active: 2, ActiveTasks: 2},        // tasks running
		{Retry: 1},                         // waiting to retry
		{Scheduled: 1},                     // scheduled
		{BacklogPending: 5},                // not yet dispatched
		{BacklogQueued: 1},                 // dispatched, not finished
		{BrowserWaiting: 1},                // browser work keeps the crawl busy
		{BrowserActive: 1, ActiveTasks: 1}, // browser task running
	}
	for i := 0; i < 60; i++ { // 2 minutes of busy, low-demand polls
		h.metrics = cases[i%len(cases)]
		h.expect(h.step(2*time.Second), ActionHold, 4)
	}
	if len(h.compose.scales) != 0 {
		t.Fatalf("scaled while busy: %v", h.compose.scales)
	}
}

func TestSustainedIdleScaleDown(t *testing.T) {
	h := newHarness(t, 4)
	h.set(0, 0)
	h.expect(h.step(0), ActionHold, 4) // idle observation starts
	for i := 0; i < 14; i++ {
		h.expect(h.step(2*time.Second), ActionHold, 4) // up to 28 s idle
	}
	h.expect(h.step(2*time.Second), ActionScaleDown, 1) // 30 s idle
	h.expect(h.step(60*time.Second), ActionHold, 1)     // never below the minimum
	if !slices.Equal(h.compose.scales, []int{1}) {
		t.Fatalf("scale commands %v", h.compose.scales)
	}
}

func TestIdleResetWhenActivityReturnsOrMetricsFail(t *testing.T) {
	h := newHarness(t, 4)
	h.set(0, 0)
	h.step(0)
	h.step(20 * time.Second)
	h.set(0, 1) // one task runs again
	h.expect(h.step(2*time.Second), ActionHold, 4)
	h.set(0, 0)
	h.expect(h.step(2*time.Second), ActionHold, 4)  // idle restarts here
	h.expect(h.step(20*time.Second), ActionHold, 4) // 20 s, not 44 s
	h.mErr = fmt.Errorf("%w: HTTP 503", ErrMetrics)
	h.expect(h.step(2*time.Second), ActionNoMetrics, 4)
	h.mErr = nil
	h.expect(h.step(2*time.Second), ActionHold, 4)  // idle restarts again
	h.expect(h.step(28*time.Second), ActionHold, 4) // 28 s
	h.expect(h.step(2*time.Second), ActionScaleDown, 1)
}

func TestNoOscillation(t *testing.T) {
	// A queue that drains and refills around the threshold never makes the
	// count go down: scale-down needs sustained idleness.
	h := newHarness(t, 1)
	var counts []int
	for i := 0; i < 100; i++ {
		pending := []int{80, 10, 0, 60, 5}[i%5]
		h.set(pending, 1)
		h.step(2 * time.Second)
		counts = append(counts, h.compose.running)
	}
	for i := 1; i < len(counts); i++ {
		if counts[i] < counts[i-1] {
			t.Fatalf("worker count went down while busy: %v", counts)
		}
	}
	if len(h.compose.scales) > 2 {
		t.Fatalf("too many scaling commands: %v", h.compose.scales)
	}
}

func TestNoActionOnMissingOrInconsistentMetrics(t *testing.T) {
	for name, setup := range map[string]func(h *harness){
		"health error":           func(h *harness) { h.mErr = fmt.Errorf("%w: malformed", ErrMetrics) },
		"docker ps fails":        func(h *harness) { h.compose.countErr = errors.New("docker: daemon not running") },
		"api not in the project": func(h *harness) { h.compose.addrErr = errors.New("no container found for api_1") },
		"more processes than containers": func(h *harness) {
			h.metrics.HTTPProcesses = 3 // e.g. another project's workers on this Redis
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, 1)
			h.set(500, 4)
			setup(h)
			for i := 0; i < 5; i++ {
				h.expect(h.step(15*time.Second), ActionNoMetrics, 1)
			}
			if len(h.compose.scales) != 0 {
				t.Fatalf("scaled on unusable metrics: %v", h.compose.scales)
			}
		})
	}
}

func TestFewerHeartbeatsThanContainersIsAllowed(t *testing.T) {
	h := newHarness(t, 2)
	h.set(100, 4)
	h.metrics.HTTPProcesses = 1 // a new container has not sent a heartbeat yet
	h.expect(h.step(0), ActionScaleUp, 4)
}

func TestFailedScaleCommand(t *testing.T) {
	h := newHarness(t, 1)
	h.set(100, 4)
	h.compose.scaleErr = errors.New("compose up: no space left on device")
	r := h.step(0)
	h.expect(r, ActionScaleError, 1) // the count is not assumed to have changed
	if r.After != -1 {
		t.Fatalf("after %d, want unknown", r.After)
	}
	h.expect(h.step(2*time.Second), ActionHold, 1) // no retry storm: cooldown
	h.compose.scaleErr = nil
	h.expect(h.step(8*time.Second), ActionScaleUp, 4) // retried after the cooldown
	if !slices.Equal(h.compose.scales, []int{4, 4}) {
		t.Fatalf("scale commands %v", h.compose.scales)
	}

	// A command that "succeeds" but leaves fewer containers is reconciled
	// from docker ps on the next poll.
	h = newHarness(t, 1)
	h.set(100, 4)
	h.c.Compose = &partialCompose{fakeCompose: h.compose}
	r = h.step(0)
	if r.Action != ActionScaleUp || r.After != 2 {
		t.Fatalf("result %+v", r)
	}
	r = h.step(10 * time.Second)
	if r.Action != ActionScaleUp || r.Actual != 2 {
		t.Fatalf("not reconciled: %+v", r)
	}
}

// partialCompose starts only one more container per command.
type partialCompose struct{ *fakeCompose }

func (p *partialCompose) ScaleWorkers(_ context.Context, n int) error {
	p.scales = append(p.scales, n)
	p.running = min(n, p.running+1)
	return nil
}

func TestManualExcessCapacityIsNotRemovedWhileBusy(t *testing.T) {
	// Six workers started by hand, above the maximum of four: kept while
	// work is active, scaled down to the minimum only after sustained idleness.
	h := newHarness(t, 6)
	for i := 0; i < 30; i++ {
		h.set(200, 16)
		h.expect(h.step(2*time.Second), ActionHold, 6)
	}
	h.set(0, 0)
	h.expect(h.step(2*time.Second), ActionHold, 6)
	h.expect(h.step(30*time.Second), ActionScaleDown, 1)
}

func TestNoScalingWhenAnImageIsMissing(t *testing.T) {
	h := newHarness(t, 1)
	h.set(100, 4)
	h.compose.imageErr = errors.New("image(s) not present locally, build them first: bgw-m8_worker")
	for i := 0; i < 5; i++ {
		r := h.step(2 * time.Second)
		h.expect(r, ActionNoImage, 1)
		if r.Target != 1 {
			t.Fatalf("target %d, want the actual count", r.Target)
		}
	}
	if len(h.compose.scales) != 0 {
		t.Fatalf("scaled without the images: %v", h.compose.scales)
	}
	h.compose.imageErr = nil // built by a person: scaling resumes at once
	h.expect(h.step(2*time.Second), ActionScaleUp, 4)
}

func TestScaleUpFromZeroWorkers(t *testing.T) {
	h := newHarness(t, 0)
	h.set(0, 0)
	h.expect(h.step(0), ActionScaleUp, 1) // the minimum is kept
}

func TestDockerComposeCommands(t *testing.T) {
	var calls []string
	d := DockerCompose{Project: "bgw-m8", ComposeFiles: []string{"docker-compose.yml"}, EnvFile: "bench.env",
		Run: func(_ context.Context, name string, args ...string) (string, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			switch {
			case slices.Contains(args, "port"):
				return "0.0.0.0:18080\n", nil
			case args[0] == "ps":
				return "aaa\nbbb\n", nil
			case slices.Contains(args, "--images"):
				return "redis:7-alpine\nbgw-m8_migrate\npostgres:17-alpine\nbgw-m8_worker\n", nil
			}
			return "", nil
		}}
	ctx := context.Background()
	if n, err := d.RunningWorkers(ctx); err != nil || n != 2 {
		t.Fatalf("RunningWorkers = %d, %v", n, err)
	}
	if a, err := d.APIAddress(ctx); err != nil || a != "127.0.0.1:18080" {
		t.Fatalf("APIAddress = %q, %v", a, err)
	}
	if err := d.ImagesPresent(ctx); err != nil {
		t.Fatal(err)
	}
	if err := d.ScaleWorkers(ctx, 3); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"docker ps -q --no-trunc --filter label=com.docker.compose.project=bgw-m8 --filter label=com.docker.compose.service=worker --filter status=running",
		"docker compose -p bgw-m8 --env-file bench.env -f docker-compose.yml port api 8080",
		// The images Compose would use for the worker (and its dependencies), each checked locally.
		"docker compose -p bgw-m8 --env-file bench.env -f docker-compose.yml config --images worker",
		"docker image inspect -f {{.Id}} redis:7-alpine",
		"docker image inspect -f {{.Id}} bgw-m8_migrate",
		"docker image inspect -f {{.Id}} postgres:17-alpine",
		"docker image inspect -f {{.Id}} bgw-m8_worker",
		// Only the worker service; no other service started or recreated. No
		// --no-build: Compose v2.2.1 rejects it for build-only services.
		"docker compose -p bgw-m8 --env-file bench.env -f docker-compose.yml up -d --no-deps --no-recreate -t 15 --scale worker=3 worker",
	}
	if !slices.Equal(calls, want) {
		t.Fatalf("commands:\n%s\nwant:\n%s", strings.Join(calls, "\n"), strings.Join(want, "\n"))
	}
	for _, c := range calls {
		if strings.Contains(c, "browser-worker") || strings.Contains(c, "--build") || strings.Contains(c, " down") {
			t.Fatalf("unexpected command %q", c)
		}
	}

	for _, out := range []string{"", "garbage", ":0", "127.0.0.1:99999"} {
		d.Run = func(context.Context, string, ...string) (string, error) { return out, nil }
		if _, err := d.APIAddress(ctx); err == nil {
			t.Errorf("port output %q accepted", out)
		}
	}
	d.Run = func(context.Context, string, ...string) (string, error) { return "", errors.New("exit status 1") }
	if err := d.ScaleWorkers(ctx, 2); err == nil {
		t.Error("a failed compose command was not reported")
	}
	if err := d.ImagesPresent(ctx); err == nil {
		t.Error("a failed config --images was not reported")
	}

	// One image missing: refused, naming it.
	d.Run = func(_ context.Context, _ string, args ...string) (string, error) {
		switch {
		case slices.Contains(args, "--images"):
			return "postgres:17-alpine\nbgw-m8_worker\n", nil
		case slices.Contains(args, "bgw-m8_worker"):
			return "", errors.New("Error: No such image: bgw-m8_worker")
		}
		return "sha256:abc\n", nil
	}
	if err := d.ImagesPresent(ctx); err == nil || !strings.Contains(err.Error(), "bgw-m8_worker") || strings.Contains(err.Error(), "postgres") {
		t.Errorf("missing worker image: %v", err)
	}
	d.Run = func(context.Context, string, ...string) (string, error) { return "\n", nil }
	if err := d.ImagesPresent(ctx); err == nil {
		t.Error("an empty image list was accepted")
	}
}

func TestProjectValidationAndLock(t *testing.T) {
	for _, p := range []string{"", "../etc", "Bgw", "a b", "-x"} {
		if ValidateProject(p) == nil {
			t.Errorf("project %q accepted", p)
		}
		if _, err := Lock(t.TempDir(), p); err == nil {
			t.Errorf("lock for project %q accepted", p)
		}
	}
	dir := t.TempDir()
	unlock, err := Lock(dir, "bgw-m8")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(dir, "bgw-m8"); !errors.Is(err, ErrLocked) {
		t.Fatalf("second instance for the same project: %v, want ErrLocked", err)
	}
	other, err := Lock(dir, "bgw-other") // another project is independent
	if err != nil {
		t.Fatal(err)
	}
	_ = other()
	if err := unlock(); err != nil {
		t.Fatal(err)
	}
	again, err := Lock(dir, "bgw-m8") // released: a new instance may start
	if err != nil {
		t.Fatal(err)
	}
	_ = again()
}
