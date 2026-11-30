// Package ratelimit is the per-domain request rate limit shared by all
// workers (POL-2, D-47). Each host has a "next free slot" time in Redis. A
// request atomically reserves the next slot with a Lua script (using Redis'
// own clock, so worker clocks do not matter) and waits until it starts.
//
// Work still happens between a slot and the request (the site-stop check,
// which queries PostgreSQL), and it can be slow (a cold connection, a
// stall). So, as the last step before sending, the request is released
// (Claim): only once the previous request to the host was released at least
// an interval ago, by Redis' clock. The same atomic step gives the request
// its release number, so numbers follow the order requests are actually
// released, which the site-wide stop relies on to judge consecutive
// throttling. All workers together therefore release at most one request
// per interval for a host, even when one request was delayed after its slot
// (R-10). A request that has to wait for its release re-runs the caller's
// check (the site stop) after every wait, so it is never released on a stale
// check.
//
// Limitation: the release happens before the HTTP client connects. Opening a
// new connection (TCP, TLS, a proxy) and writing the request happen after
// it, so a request whose connection set-up is slow can still reach the
// remote server less than an interval before the next one. The release spaces
// what the crawler starts to send; it cannot guarantee the spacing of
// arrivals at the server.
package ratelimit

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
)

// DefaultMaxWait is how long a request may wait for its slot. A slot
// further away is not reserved; the caller retries later instead (D-47).
const DefaultMaxWait = 45 * time.Second

// LateTolerance is how late a worker may wake up for its slot and still
// send. A worker that wakes later (a GC pause, an overloaded container)
// would send its request close to the next slot's, so it gives up its slot
// and reserves a new one. Requests to a host therefore leave the workers at
// least interval - LateTolerance apart.
const LateTolerance = 10 * time.Millisecond

// maxLateWakes bounds re-reservations after late wake-ups; after that Wait
// returns a BusyError and the task is retried later.
const maxLateWakes = 3

// keyPrefix namespaces the limiter's slot keys, sentKeyPrefix its send-time
// keys (the Redis time of the host's last release, in µs) and seqKeyPrefix
// its release counters. A counter has no expiry, so release numbers never
// restart while older numbers may still be in use.
const (
	keyPrefix     = "bgw:rate:"
	sentKeyPrefix = "bgw:rate-sent:"
	seqKeyPrefix  = "bgw:rate-seq:"
	// pilotKeyPrefix is a host's pilot stage (a hash: budget, released,
	// stage) and pilotURLsKeyPrefix the URLs it may request (a set), D-77.
	// Neither expires: only an explicit ClearPilot removes them.
	pilotKeyPrefix     = "bgw:pilot:"
	pilotURLsKeyPrefix = "bgw:pilot-urls:"
)

// claim atomically releases a request to the host: KEYS[1] the host's
// send-time key, KEYS[2] its release counter, ARGV[1] the interval in µs.
// Returns {1, release number} when the request is released (the send-time
// key now holds Redis' current time), otherwise {0, µs to wait} until an
// interval has passed since the last release; nothing is changed then.
var claim = redis.NewScript(`
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000000 + tonumber(t[2])
local last = tonumber(redis.call('GET', KEYS[1]) or '0')
local wait = last + tonumber(ARGV[1]) - now
if wait > 0 then
  return {0, wait}
end
redis.call('SET', KEYS[1], string.format('%.0f', now), 'PX', math.ceil(tonumber(ARGV[1]) / 1000) + 1000)
return {1, redis.call('INCR', KEYS[2])}
`)

// claimPilot is claim for a pilot-only site (D-77), in the same atomic step:
// KEYS[1..2] as for claim, KEYS[3] the host's pilot stage, KEYS[4] its
// allowed URLs; ARGV[1] the interval in µs, ARGV[2] the request's URL. A
// stage in mode "urls" (the default when the field is missing) releases
// only its listed URLs; a stage in mode "scope" (D-78) releases any URL the
// fetcher already checked against the site's page scope.
// Returns {-1, 0} without a pilot stage, {-2, 0} for a URL not in the stage,
// {-3, released} once the budget is used up, {-4, 0} when the stage's
// budget or released count is missing, not an integer or negative (nothing
// is changed in any of these cases), and otherwise what claim returns; a
// release also counts against the budget.
var claimPilot = redis.NewScript(`
if redis.call('EXISTS', KEYS[3]) == 0 then
  return {-1, 0}
end
local mode = redis.call('HGET', KEYS[3], 'mode') or 'urls'
if mode ~= 'urls' and mode ~= 'scope' then
  return {-4, 0}
end
if mode == 'urls' and redis.call('SISMEMBER', KEYS[4], ARGV[2]) == 0 then
  return {-2, 0}
end
local budget = tonumber(redis.call('HGET', KEYS[3], 'budget') or 'x')
local released = tonumber(redis.call('HGET', KEYS[3], 'released') or 'x')
if budget == nil or released == nil or budget < 0 or released < 0
   or budget ~= math.floor(budget) or released ~= math.floor(released) then
  return {-4, 0}
end
if released >= budget then
  return {-3, released}
end
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000000 + tonumber(t[2])
local last = tonumber(redis.call('GET', KEYS[1]) or '0')
local wait = last + tonumber(ARGV[1]) - now
if wait > 0 then
  return {0, wait}
end
redis.call('SET', KEYS[1], string.format('%.0f', now), 'PX', math.ceil(tonumber(ARGV[1]) / 1000) + 1000)
redis.call('HINCRBY', KEYS[3], 'released', 1)
return {1, redis.call('INCR', KEYS[2])}
`)

// setPilot creates a host's pilot stage, only if none exists: KEYS[1] the
// stage, KEYS[2] its URLs; ARGV[1] budget, ARGV[2] stage label, ARGV[3]
// mode ("urls" or "scope"), ARGV[4...] the URLs ("urls" mode). Returns 0 if
// a stage already exists (nothing is changed).
var setPilot = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 1 or redis.call('EXISTS', KEYS[2]) == 1 then
  return 0
end
redis.call('HSET', KEYS[1], 'budget', ARGV[1], 'released', 0, 'stage', ARGV[2], 'mode', ARGV[3])
for i = 4, #ARGV do
  redis.call('SADD', KEYS[2], ARGV[i])
end
return 1
`)

// reserve atomically reserves the next free slot of a host.
// KEYS[1]: the host's key. ARGV[1]: interval in µs. ARGV[2]: max wait in µs.
// Returns {1, wait_us} when a slot was reserved, {0, wait_us} when the next
// slot is further away than the max wait (nothing is reserved).
var reserve = redis.NewScript(`
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000000 + tonumber(t[2])
local nextFree = tonumber(redis.call('GET', KEYS[1]) or '0')
local slot = math.max(now, nextFree)
local wait = slot - now
if wait > tonumber(ARGV[2]) then
  return {0, wait}
end
local after = slot + tonumber(ARGV[1])
redis.call('SET', KEYS[1], string.format('%.0f', after), 'PX', math.ceil((after - now) / 1000) + 1000)
return {1, wait}
`)

// BusyError means the host's next free slot is further away than the
// limiter's max wait. RetryAfter says when to try again.
type BusyError struct {
	Host string
	Wait time.Duration
}

func (e *BusyError) Error() string {
	return fmt.Sprintf("rate limit for %s: next request slot in %s", e.Host, e.Wait.Round(time.Millisecond))
}

// RetryAfter is the time until the next free slot.
func (e *BusyError) RetryAfter() time.Duration { return e.Wait }

// Limiter reserves request slots per host in Redis.
type Limiter struct {
	rdb     redis.Scripter
	maxWait time.Duration
	// sleep waits for d; tests replace it to simulate a worker waking late.
	sleep func(ctx context.Context, d time.Duration) error
}

// New returns a limiter. maxWait 0 means DefaultMaxWait.
func New(rdb redis.Scripter, maxWait time.Duration) *Limiter {
	if maxWait <= 0 {
		maxWait = DefaultMaxWait
	}
	return &Limiter{rdb: rdb, maxWait: maxWait, sleep: sleepCtx}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Wait reserves the next request slot for host and blocks until it starts.
// interval is the minimum time between two requests to the host, across all
// workers. It returns a *BusyError (nothing reserved) if the slot is more
// than the max wait away, and the context's error if ctx ends first. A slot
// reserved but not used (the context ended, or the worker woke too late) is
// simply skipped, which only slows the host down.
func (l *Limiter) Wait(ctx context.Context, host string, interval time.Duration) error {
	if interval <= 0 {
		return errors.New("ratelimit: interval must be positive")
	}
	for range maxLateWakes {
		res, err := reserve.Run(ctx, l.rdb, []string{keyPrefix + host},
			interval.Microseconds(), l.maxWait.Microseconds()).Int64Slice()
		if err != nil {
			return fmt.Errorf("ratelimit: reserving a slot for %s: %w", host, err)
		}
		// The slot's local time, from when the reply arrived: Redis ran the
		// script during the round trip, so this is at most half a round trip
		// after the true slot (well under a millisecond on the Compose network).
		replied := time.Now()
		if len(res) != 2 {
			return fmt.Errorf("ratelimit: unexpected script result %v", res)
		}
		wait := time.Duration(res[1]) * time.Microsecond
		if res[0] == 0 {
			return &BusyError{Host: host, Wait: wait}
		}
		if err := l.sleep(ctx, wait); err != nil {
			return err
		}
		if time.Since(replied.Add(wait)) <= LateTolerance {
			return nil
		}
		// Woke too late: sending now could follow the previous request too
		// closely and precede the next slot's. Reserve a new slot instead.
	}
	return &BusyError{Host: host, Wait: interval}
}

// Claim releases a request to host, as the last step before it is sent,
// after Wait and the caller's check. It returns once at least interval has
// passed since the previous request to the host was released by any worker,
// by Redis' clock, with this request's release number: numbers increase in
// release order. Waiting here only ever delays a request. After every wait,
// Claim calls recheck (when not nil) before trying again and returns its
// error, so the caller's check is never older than one recheck at the
// release. When several workers wait for the same moment, one is released
// and the others wait again; a request gives up with a *BusyError (nothing
// released, retried later) only once its waits would add up to more than the
// max wait. It returns the context's error if ctx ends first.
func (l *Limiter) Claim(ctx context.Context, host string, interval time.Duration, recheck func(context.Context) error) (int64, error) {
	return l.claimLoop(ctx, host, interval, recheck, func() ([]int64, error) {
		return claim.Run(ctx, l.rdb, []string{sentKeyPrefix + host, seqKeyPrefix + host},
			interval.Microseconds()).Int64Slice()
	})
}

// Pilot refusals (D-77): nothing is released.
var (
	// ErrNoPilotStage: the site is pilot-only and no pilot stage is set
	// for its host (fail closed).
	ErrNoPilotStage = fmt.Errorf("%w: no pilot stage is configured for this pilot-only site", sites.ErrPilotRefused)
	// ErrPilotURLNotAllowed: the URL is not one the pilot stage authorized.
	ErrPilotURLNotAllowed = fmt.Errorf("%w: URL is not authorized by the pilot stage", sites.ErrPilotRefused)
	// ErrPilotStageMalformed: the pilot stage's budget or released count is
	// missing or invalid; it is never reset, nothing is released.
	ErrPilotStageMalformed = fmt.Errorf("%w: pilot stage budget fields are missing or invalid", sites.ErrPilotRefused)
	// ErrPilotBudgetExhausted: the pilot stage's request budget is used up.
	ErrPilotBudgetExhausted = fmt.Errorf("%w: pilot request budget exhausted", sites.ErrPilotRefused)
)

// ClaimPilot is Claim for a pilot-only site (D-77): in the same atomic Redis
// step as the release it requires the host's pilot stage, the URL to be one
// the stage authorized, and a remaining budget, and it counts the release
// against the budget. Every request (robots.txt, pages, retries, redirects)
// goes through it, so at most the budget is ever released, by all workers
// together. Without a stage, or once the budget is used up, nothing is
// released; there is no automatic reset.
func (l *Limiter) ClaimPilot(ctx context.Context, host string, interval time.Duration, url string, recheck func(context.Context) error) (int64, error) {
	return l.claimLoop(ctx, host, interval, recheck, func() ([]int64, error) {
		res, err := claimPilot.Run(ctx, l.rdb,
			[]string{sentKeyPrefix + host, seqKeyPrefix + host, pilotKeyPrefix + host, pilotURLsKeyPrefix + host},
			interval.Microseconds(), url).Int64Slice()
		if err != nil || len(res) != 2 {
			return res, err
		}
		switch res[0] {
		case -1:
			return nil, fmt.Errorf("%w: %s", ErrNoPilotStage, host)
		case -2:
			return nil, fmt.Errorf("%w: %s", ErrPilotURLNotAllowed, url)
		case -3:
			return nil, fmt.Errorf("%w: %s (%d released)", ErrPilotBudgetExhausted, host, res[1])
		case -4:
			return nil, fmt.Errorf("%w: %s", ErrPilotStageMalformed, host)
		}
		return res, nil
	})
}

// Pilot stage modes.
const (
	// PilotModeURLs releases only the stage's listed URLs (D-77).
	PilotModeURLs = "urls"
	// PilotModeScope releases any URL that passed the site's page-scope
	// checks in the fetcher, within the budget (D-78: the full crawl).
	PilotModeScope = "scope"
)

// PilotStage is a host's pilot stage (D-77, D-78).
type PilotStage struct {
	Budget, Released int64
	Stage            string
	Mode             string
	URLs             []string
}

// SetPilot creates the host's pilot stage: at most budget requests, only to
// urls. It fails if a stage already exists: a stage is never replaced or
// reset implicitly; ClearPilot removes it first, explicitly.
func (l *Limiter) SetPilot(ctx context.Context, host string, budget int64, stage string, urls []string) error {
	if len(urls) == 0 {
		return errors.New("ratelimit: a pilot stage in URL mode needs at least one URL")
	}
	return l.setPilotStage(ctx, host, budget, stage, PilotModeURLs, urls)
}

// SetPilotScope creates the host's pilot stage in scope mode (D-78): at
// most budget requests in total, to any URL the fetcher accepted under the
// site's page scope (robots.txt included). Like SetPilot it never replaces
// an existing stage.
func (l *Limiter) SetPilotScope(ctx context.Context, host string, budget int64, stage string) error {
	return l.setPilotStage(ctx, host, budget, stage, PilotModeScope, nil)
}

func (l *Limiter) setPilotStage(ctx context.Context, host string, budget int64, stage, mode string, urls []string) error {
	if budget < 1 || strings.TrimSpace(stage) == "" {
		return errors.New("ratelimit: a pilot stage needs a positive budget and a label")
	}
	args := []any{budget, stage, mode}
	for _, u := range urls {
		args = append(args, u)
	}
	ok, err := setPilot.Run(ctx, l.rdb, []string{pilotKeyPrefix + host, pilotURLsKeyPrefix + host}, args...).Int()
	if err != nil {
		return fmt.Errorf("ratelimit: setting the pilot stage of %s: %w", host, err)
	}
	if ok != 1 {
		return fmt.Errorf("ratelimit: a pilot stage already exists for %s; clear it explicitly first", host)
	}
	return nil
}

// Pilot returns the host's pilot stage; ok is false if none exists.
func (l *Limiter) Pilot(ctx context.Context, host string) (PilotStage, bool, error) {
	c, ok := l.rdb.(redis.Cmdable)
	if !ok {
		return PilotStage{}, false, errors.New("ratelimit: the Redis client cannot read the pilot stage")
	}
	h, err := c.HGetAll(ctx, pilotKeyPrefix+host).Result()
	if err != nil {
		return PilotStage{}, false, fmt.Errorf("ratelimit: reading the pilot stage of %s: %w", host, err)
	}
	if len(h) == 0 {
		return PilotStage{}, false, nil
	}
	urls, err := c.SMembers(ctx, pilotURLsKeyPrefix+host).Result()
	if err != nil {
		return PilotStage{}, false, fmt.Errorf("ratelimit: reading the pilot URLs of %s: %w", host, err)
	}
	p := PilotStage{Stage: h["stage"], Mode: cmp.Or(h["mode"], PilotModeURLs), URLs: urls}
	var errB, errR error
	p.Budget, errB = strconv.ParseInt(h["budget"], 10, 64)
	p.Released, errR = strconv.ParseInt(h["released"], 10, 64)
	if errB != nil || errR != nil || p.Budget < 0 || p.Released < 0 || (p.Mode != PilotModeURLs && p.Mode != PilotModeScope) {
		return p, true, fmt.Errorf("%w: %s (budget %q, released %q)", ErrPilotStageMalformed, host, h["budget"], h["released"])
	}
	return p, true, nil
}

// ClearPilot removes the host's pilot stage. A pilot-only site then sends
// nothing until a new stage is set.
func (l *Limiter) ClearPilot(ctx context.Context, host string) error {
	c, ok := l.rdb.(redis.Cmdable)
	if !ok {
		return errors.New("ratelimit: the Redis client cannot clear the pilot stage")
	}
	if err := c.Del(ctx, pilotKeyPrefix+host, pilotURLsKeyPrefix+host).Err(); err != nil {
		return fmt.Errorf("ratelimit: clearing the pilot stage of %s: %w", host, err)
	}
	return nil
}

// claimLoop runs a claim script until the request is released, a wait
// would exceed the max wait, the recheck fails or ctx ends.
func (l *Limiter) claimLoop(ctx context.Context, host string, interval time.Duration, recheck func(context.Context) error,
	run func() ([]int64, error)) (int64, error) {
	if interval <= 0 {
		return 0, errors.New("ratelimit: interval must be positive")
	}
	var waited time.Duration
	for {
		res, err := run()
		if errors.Is(err, sites.ErrPilotRefused) {
			return 0, err
		}
		if err != nil {
			return 0, fmt.Errorf("ratelimit: releasing a request to %s: %w", host, err)
		}
		if len(res) != 2 {
			return 0, fmt.Errorf("ratelimit: unexpected script result %v", res)
		}
		if res[0] == 1 {
			return res[1], nil
		}
		wait := time.Duration(res[1]) * time.Microsecond
		if waited+wait > l.maxWait {
			return 0, &BusyError{Host: host, Wait: wait}
		}
		if err := l.sleep(ctx, wait); err != nil {
			return 0, err
		}
		waited += wait
		if recheck != nil {
			if err := recheck(ctx); err != nil {
				return 0, err
			}
		}
	}
}
