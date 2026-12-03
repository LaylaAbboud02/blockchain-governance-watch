package autoscale

import (
	"context"
	"log/slog"
	"strconv"
	"time"
)

// Compose is what the controller needs from Docker, for one project.
type Compose interface {
	// RunningWorkers counts the project's running HTTP worker containers.
	RunningWorkers(ctx context.Context) (int, error)
	// APIAddress is the host address published by the project's own api
	// container, so the metrics come from the targeted project.
	APIAddress(ctx context.Context) (string, error)
	// ImagesPresent fails unless every image the scaling command could
	// need already exists locally. It is a preflight check: an image
	// deleted after it returns would still be built or pulled by Compose.
	ImagesPresent(ctx context.Context) error
	// ScaleWorkers sets the number of HTTP worker containers.
	ScaleWorkers(ctx context.Context, n int) error
}

// HealthFunc reads the metrics from GET /health at addr.
type HealthFunc func(ctx context.Context, addr string) (Metrics, error)

// Actions logged by Tick.
const (
	ActionHold       = "hold"
	ActionScaleUp    = "scale_up"
	ActionScaleDown  = "scale_down"
	ActionNoMetrics  = "no_action_metrics_unavailable"
	ActionScaleError = "scale_failed"
	ActionNoImage    = "no_action_image_missing"
)

// Controller applies the policy, one Tick per interval. It is not safe for
// concurrent use; one process per project is enforced by Lock.
type Controller struct {
	Config  Config
	Compose Compose
	Health  HealthFunc
	Logger  *slog.Logger

	lastScale time.Time // last scaling attempt, successful or not
	idleSince time.Time // zero while busy or unknown
}

// Result describes one Tick (also logged as one line of evidence).
type Result struct {
	Action  string
	Reason  string
	Actual  int // running worker containers before the action
	Demand  int // ceil(pending / TasksPerWorker) within the bounds
	Target  int // worker count asked for (Actual when holding)
	After   int // running worker containers after a scaling command (-1 if unknown)
	Metrics Metrics
}

// Tick observes the project once and scales it if the policy says so.
func (c *Controller) Tick(ctx context.Context, now time.Time) Result {
	r := c.tick(ctx, now)
	c.log(now, r)
	return r
}

func (c *Controller) tick(ctx context.Context, now time.Time) Result {
	r := Result{After: -1, Actual: -1}
	noAction := func(reason string) Result {
		c.idleSince = time.Time{} // unknown state: restart the idle observation
		r.Action, r.Reason, r.Target = ActionNoMetrics, reason, r.Actual
		return r
	}

	actual, err := c.Compose.RunningWorkers(ctx)
	if err != nil {
		return noAction("counting worker containers: " + err.Error())
	}
	r.Actual = actual
	addr, err := c.Compose.APIAddress(ctx)
	if err != nil {
		return noAction("finding the project's api: " + err.Error())
	}
	m, err := c.Health(ctx, addr)
	if err != nil {
		return noAction(err.Error())
	}
	r.Metrics = m
	// Heartbeats may lag behind a starting container (fewer processes than
	// containers), but more processes than containers means the metrics do
	// not describe these containers: another project's workers on the same
	// Redis, or a killed worker whose heartbeat has not expired.
	if m.HTTPProcesses > actual {
		return noAction("health reports more HTTP worker processes than running containers")
	}

	cfg := c.Config
	r.Demand = cfg.Demand(m.Pending)
	r.Target = actual
	if m.Busy() {
		c.idleSince = time.Time{}
	} else if c.idleSince.IsZero() {
		c.idleSince = now
	}
	cooling := !c.lastScale.IsZero() && now.Sub(c.lastScale) < cfg.ScaleUpCooldown

	switch {
	case r.Demand > actual:
		if cooling {
			r.Action, r.Reason = ActionHold, "scale-up cooldown"
			return r
		}
		r.Action, r.Target = ActionScaleUp, r.Demand
	case actual > cfg.MinWorkers && !c.idleSince.IsZero() && now.Sub(c.idleSince) >= cfg.IdleBeforeScaleDown:
		if cooling { // only after a failed command: no retry storm
			r.Action, r.Reason = ActionHold, "cooldown after the last scaling attempt"
			return r
		}
		r.Action, r.Target = ActionScaleDown, cfg.MinWorkers
		r.Reason = "idle for " + now.Sub(c.idleSince).Truncate(time.Second).String()
	default:
		r.Action = ActionHold
		switch {
		case actual > cfg.MinWorkers && m.Busy():
			r.Reason = "work remains: no scale-down while busy"
		case actual > cfg.MinWorkers:
			r.Reason = "idle for " + now.Sub(c.idleSince).Truncate(time.Second).String()
		default:
			r.Reason = "at the demanded capacity"
		}
		return r
	}

	// The attempt starts the cooldown whether or not it succeeds; the next
	// Tick counts the containers again instead of assuming the target.
	// A started scaling command is not interrupted by the autoscaler's own
	// shutdown (it has its own timeout), so Compose never stops half-way.
	if err := c.Compose.ImagesPresent(ctx); err != nil {
		r.Reason = "not scaling to " + strconv.Itoa(r.Target) + ": " + err.Error()
		r.Action, r.Target = ActionNoImage, actual
		return r
	}
	c.lastScale = now
	if err := c.Compose.ScaleWorkers(context.WithoutCancel(ctx), r.Target); err != nil {
		r.Reason = "scaling to " + strconv.Itoa(r.Target) + " failed: " + err.Error()
		r.Action = ActionScaleError
		return r
	}
	if after, err := c.Compose.RunningWorkers(ctx); err == nil {
		r.After = after
	}
	return r
}

func (c *Controller) log(now time.Time, r Result) {
	if c.Logger == nil {
		return
	}
	level := slog.LevelInfo
	if r.Action == ActionScaleError || r.Action == ActionNoMetrics || r.Action == ActionNoImage {
		level = slog.LevelWarn
	}
	m := r.Metrics
	c.Logger.Log(context.Background(), level, "autoscaler tick",
		"at", now.UTC().Format(time.RFC3339Nano),
		"action", r.Action, "reason", r.Reason,
		"actual_workers", r.Actual, "demand_workers", r.Demand, "target_workers", r.Target, "after_workers", r.After,
		"health_http_processes", m.HTTPProcesses,
		"pending", m.Pending, "scheduled", m.Scheduled, "retry", m.Retry, "active", m.Active,
		"active_tasks", m.ActiveTasks, "browser_waiting", m.BrowserWaiting, "browser_active", m.BrowserActive,
		"backlog_pending", m.BacklogPending, "backlog_queued", m.BacklogQueued)
}
