// Package autoscale is the host-side worker autoscaler (BONUS-1, D-87). It
// reads the API's public GET /health of one Docker Compose project and scales
// that project's HTTP "worker" service with "docker compose up --scale":
//
//   - scale-up demand is the number of pending tasks in the plain-HTTP crawl
//     queue: ceil(pending / TasksPerWorker), bounded to MinWorkers..MaxWorkers;
//     browser tasks and tasks waiting for a retry or a schedule do not count;
//   - it scales up at most once per ScaleUpCooldown;
//   - it scales down, to MinWorkers only, after IdleBeforeScaleDown of
//     sustained inactivity: no waiting, scheduled, retrying or active task in
//     any crawl queue, no running task and no unfinished crawl URL;
//   - on missing, unhealthy, malformed or inconsistent metrics it does nothing.
//
// It never touches another service, checks before each scaling command that
// every image exists locally (a preflight check, so Compose has nothing to
// build), and never changes the crawler: workers keep their graceful
// shutdown, the shared rate limiter and every other safeguard.
package autoscale

import (
	"fmt"
	"strconv"
	"time"
)

// Defaults of the approved policy (D-87).
const (
	DefaultMinWorkers          = 1
	DefaultMaxWorkers          = 4
	DefaultTasksPerWorker      = 25
	DefaultInterval            = 2 * time.Second
	DefaultScaleUpCooldown     = 10 * time.Second
	DefaultIdleBeforeScaleDown = 30 * time.Second
)

// Bounds that reject values that are almost certainly mistakes. MaxWorkers
// stays small: every worker container needs memory in a ~2 GB Docker VM.
const (
	LimitWorkers        = 8
	LimitTasksPerWorker = 1000
	MinInterval         = 500 * time.Millisecond
	MaxInterval         = time.Minute
	MaxCooldown         = 10 * time.Minute
	MinIdle             = 5 * time.Second
	MaxIdle             = time.Hour
)

// Config is the scaling policy.
type Config struct {
	MinWorkers          int
	MaxWorkers          int
	TasksPerWorker      int
	Interval            time.Duration
	ScaleUpCooldown     time.Duration
	IdleBeforeScaleDown time.Duration
}

// LoadConfig reads the AUTOSCALE_* variables through getenv, applies the
// defaults for unset ones and validates the result.
func LoadConfig(getenv func(string) string) (Config, error) {
	c := Config{
		MinWorkers:          DefaultMinWorkers,
		MaxWorkers:          DefaultMaxWorkers,
		TasksPerWorker:      DefaultTasksPerWorker,
		Interval:            DefaultInterval,
		ScaleUpCooldown:     DefaultScaleUpCooldown,
		IdleBeforeScaleDown: DefaultIdleBeforeScaleDown,
	}
	ints := []struct {
		name string
		dst  *int
		max  int
	}{
		{"AUTOSCALE_MIN_WORKERS", &c.MinWorkers, LimitWorkers},
		{"AUTOSCALE_MAX_WORKERS", &c.MaxWorkers, LimitWorkers},
		{"AUTOSCALE_TASKS_PER_WORKER", &c.TasksPerWorker, LimitTasksPerWorker},
	}
	for _, v := range ints {
		if s := getenv(v.name); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil {
				return Config{}, fmt.Errorf("%s: %q is not a whole number", v.name, s)
			}
			*v.dst = n
		}
	}
	durations := []struct {
		name string
		dst  *time.Duration
	}{
		{"AUTOSCALE_INTERVAL", &c.Interval},
		{"AUTOSCALE_SCALE_UP_COOLDOWN", &c.ScaleUpCooldown},
		{"AUTOSCALE_IDLE_BEFORE_SCALE_DOWN", &c.IdleBeforeScaleDown},
	}
	for _, v := range durations {
		if s := getenv(v.name); s != "" {
			d, err := time.ParseDuration(s)
			if err != nil {
				return Config{}, fmt.Errorf("%s: %q is not a duration (e.g. 10s)", v.name, s)
			}
			*v.dst = d
		}
	}
	return c, c.Validate()
}

// Validate checks every value against its bounds.
func (c Config) Validate() error {
	switch {
	case c.MinWorkers < 1 || c.MinWorkers > LimitWorkers:
		return fmt.Errorf("AUTOSCALE_MIN_WORKERS %d must be from 1 to %d", c.MinWorkers, LimitWorkers)
	case c.MaxWorkers < c.MinWorkers || c.MaxWorkers > LimitWorkers:
		return fmt.Errorf("AUTOSCALE_MAX_WORKERS %d must be from AUTOSCALE_MIN_WORKERS (%d) to %d", c.MaxWorkers, c.MinWorkers, LimitWorkers)
	case c.TasksPerWorker < 1 || c.TasksPerWorker > LimitTasksPerWorker:
		return fmt.Errorf("AUTOSCALE_TASKS_PER_WORKER %d must be from 1 to %d", c.TasksPerWorker, LimitTasksPerWorker)
	case c.Interval < MinInterval || c.Interval > MaxInterval:
		return fmt.Errorf("AUTOSCALE_INTERVAL %s must be from %s to %s", c.Interval, MinInterval, MaxInterval)
	case c.ScaleUpCooldown < 0 || c.ScaleUpCooldown > MaxCooldown:
		return fmt.Errorf("AUTOSCALE_SCALE_UP_COOLDOWN %s must be from 0s to %s", c.ScaleUpCooldown, MaxCooldown)
	case c.IdleBeforeScaleDown < MinIdle || c.IdleBeforeScaleDown > MaxIdle:
		return fmt.Errorf("AUTOSCALE_IDLE_BEFORE_SCALE_DOWN %s must be from %s to %s", c.IdleBeforeScaleDown, MinIdle, MaxIdle)
	case c.IdleBeforeScaleDown < c.Interval:
		return fmt.Errorf("AUTOSCALE_IDLE_BEFORE_SCALE_DOWN %s must not be shorter than AUTOSCALE_INTERVAL %s", c.IdleBeforeScaleDown, c.Interval)
	}
	return nil
}

// Demand is the worker count the pending HTTP tasks call for:
// ceil(pending / TasksPerWorker), bounded to MinWorkers..MaxWorkers.
func (c Config) Demand(pending int) int {
	n := (pending + c.TasksPerWorker - 1) / c.TasksPerWorker
	return min(max(n, c.MinWorkers), c.MaxWorkers)
}
