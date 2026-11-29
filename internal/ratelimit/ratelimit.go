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
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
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
	if interval <= 0 {
		return 0, errors.New("ratelimit: interval must be positive")
	}
	var waited time.Duration
	for {
		res, err := claim.Run(ctx, l.rdb, []string{sentKeyPrefix + host, seqKeyPrefix + host},
			interval.Microseconds()).Int64Slice()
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
