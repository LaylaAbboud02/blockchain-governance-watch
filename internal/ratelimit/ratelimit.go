// Package ratelimit is the per-domain request rate limit shared by all
// workers (POL-2, D-47). Each host has a "next free slot" time in Redis. A
// request atomically reserves the next slot with a Lua script (using Redis'
// own clock, so worker clocks do not matter) and waits until it starts.
//
// Work still happens between a slot and the request (the site-stop check,
// which queries PostgreSQL and Redis), and it can be slow (a cold
// connection, a stall). So, as the last step before sending, the request
// also claims the host's send time (Claim): a request is sent only once the
// previous one to the host was claimed at least an interval ago, by Redis'
// clock. All workers together therefore claim at most one request per
// interval for a host, even when one request was delayed after its slot (R-10).
//
// Limitation: the claim is taken before the HTTP client connects. Opening a
// new connection (TCP, TLS, a proxy) and writing the request happen after
// it, so a request whose connection set-up is slow can still reach the
// remote server less than an interval before the next one. The claim spaces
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
// keys (the Redis time of the host's last claimed send, in µs).
const (
	keyPrefix     = "bgw:rate:"
	sentKeyPrefix = "bgw:rate-sent:"
)

// claim atomically claims the host's send time. KEYS[1]: the host's
// send-time key. ARGV[1]: interval in µs. Returns 0 when the send was
// claimed (the key now holds Redis' current time), otherwise the µs to wait
// until an interval has passed since the last claimed send.
var claim = redis.NewScript(`
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000000 + tonumber(t[2])
local last = tonumber(redis.call('GET', KEYS[1]) or '0')
local wait = last + tonumber(ARGV[1]) - now
if wait > 0 then
  return wait
end
redis.call('SET', KEYS[1], string.format('%.0f', now), 'PX', math.ceil(tonumber(ARGV[1]) / 1000) + 1000)
return 0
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

// Claim is the last step before a request to host is sent, after Wait and
// any other check: it returns once at least interval has passed since the
// previous request claimed by any worker, by Redis' clock, and records this
// one. Waiting here only ever delays a request. When several workers wait
// for the same moment, one claims it and the others wait again; a request
// gives up with a *BusyError (nothing claimed, retried later) only once its
// waits would add up to more than the max wait. It returns the context's
// error if ctx ends first.
func (l *Limiter) Claim(ctx context.Context, host string, interval time.Duration) error {
	if interval <= 0 {
		return errors.New("ratelimit: interval must be positive")
	}
	var waited time.Duration
	for {
		us, err := claim.Run(ctx, l.rdb, []string{sentKeyPrefix + host}, interval.Microseconds()).Int64()
		if err != nil {
			return fmt.Errorf("ratelimit: claiming a send to %s: %w", host, err)
		}
		if us <= 0 {
			return nil
		}
		wait := time.Duration(us) * time.Microsecond
		if waited+wait > l.maxWait {
			return &BusyError{Host: host, Wait: wait}
		}
		if err := l.sleep(ctx, wait); err != nil {
			return err
		}
		waited += wait
	}
}
