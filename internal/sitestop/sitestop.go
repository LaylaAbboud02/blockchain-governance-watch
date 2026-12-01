// Package sitestop is the site-wide crawl stop shared by all workers
// (D-51 to D-53). It implements fetch.Stopper.
//
// A stop is a row in PostgreSQL (site_stops), so it survives a Redis loss.
// Every request checks it immediately before it is sent (Authorize), and
// every response is classified (Observe): a 403, a bot challenge, an
// authentication or legal block, or a Retry-After longer than the crawler
// waits stops the site at once; ThrottleThreshold consecutive 429 or 5xx
// responses stop it too. Only a person resumes a site (Resume).
//
// Consecutive throttling is judged in the order requests were sent, not the
// order responses arrive: every request gets a release number from the
// shared rate limiter, assigned atomically with its release, so numbers
// follow the actual send order (fetch.Ticket, R-10 review), and Redis keeps
// the numbers of recent throttled and successful requests. The site stops as soon as two throttled requests
// are known with no success sent between them. A success that is still on
// its way cannot delay a stop; at worst it would have shown that the two
// were not consecutive, so out-of-order responses can make a stop come
// sooner, never later.
//
// The race that remains: a request checked just before another worker
// records a stop is still sent. The last check comes right before the
// release (it is repeated after every wait for the release), so the window
// is one check plus the release, not the wait. After the stop is committed,
// no new request passes Authorize.
package sitestop

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/robots"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

// ThrottleThreshold is how many consecutive 429 or 5xx responses stop a
// site (D-51). Fixed on purpose, with no configuration: the rule in
// observeThrottle looks for a pair of throttled requests.
const ThrottleThreshold = 2

// counterTTL drops a site's throttling state after an hour without requests.
const counterTTL = time.Hour

// keepOutcomes is how many recent throttled and successful request numbers
// are kept per site.
const keepOutcomes = 1000

// Keys returns the Redis keys of a site's throttling state: the former
// request sequence number (no longer written: release numbers come from the
// rate limiter; still deleted on resume), and sorted sets of the release
// numbers of recent throttled and successful requests. Resume deletes them
// (D-53).
func Keys(site string) (seq, throttled, ok string) {
	return "bgw:site-seq:" + site, "bgw:site-throttled:" + site, "bgw:site-ok:" + site
}

// ErrNotStopped is returned by Resume for a site without an active stop.
var ErrNotStopped = errors.New("site is not stopped")

// Store is the part of *store.Store the stop uses.
type Store interface {
	StopSite(ctx context.Context, stop store.SiteStop) (store.SiteStop, bool, error)
	ActiveSiteStop(ctx context.Context, site string) (store.SiteStop, bool, error)
	ClearSiteStop(ctx context.Context, site, note string) (bool, error)
}

// Stops records, checks and clears site stops.
type Stops struct {
	store  Store
	rdb    redis.UniversalClient
	logger *slog.Logger
}

// New returns the site stop backed by st (PostgreSQL) and rdb (the shared
// throttling count).
func New(st Store, rdb redis.UniversalClient, logger *slog.Logger) *Stops {
	return &Stops{store: st, rdb: rdb, logger: logger}
}

// StoppedError reports an active stop. It wraps fetch.ErrSiteStopped.
type StoppedError struct{ Stop store.SiteStop }

func (e *StoppedError) Error() string {
	return fmt.Sprintf("site %q stopped since %s (%s): %s", e.Stop.Site,
		e.Stop.StoppedAt.UTC().Format(time.RFC3339), e.Stop.Kind, e.Stop.Reason)
}

func (e *StoppedError) Unwrap() error { return fetch.ErrSiteStopped }

// observeThrottle records a throttled request and returns the sequence
// number of another throttled request with no known success sent between
// the two (0 if there is none): KEYS[1] throttled set, KEYS[2] success set,
// ARGV[1] the request's sequence number, ARGV[2] TTL in ms, ARGV[3] how
// many entries to keep. Both neighbours are checked, because the responses
// of earlier and later requests may arrive in any order.
var observeThrottle = redis.NewScript(`
local s = tonumber(ARGV[1])
redis.call('ZADD', KEYS[1], s, ARGV[1])
local function quiet(a, b)
  return #redis.call('ZRANGEBYSCORE', KEYS[2], '(' .. a, '(' .. b, 'LIMIT', 0, 1) == 0
end
local pair = 0
local prev = redis.call('ZREVRANGEBYSCORE', KEYS[1], '(' .. s, '-inf', 'LIMIT', 0, 1)
if #prev == 1 and quiet(prev[1], s) then
  pair = tonumber(prev[1])
else
  local nxt = redis.call('ZRANGEBYSCORE', KEYS[1], '(' .. s, '+inf', 'LIMIT', 0, 1)
  if #nxt == 1 and quiet(s, nxt[1]) then pair = tonumber(nxt[1]) end
end
redis.call('ZREMRANGEBYRANK', KEYS[1], 0, -(tonumber(ARGV[3]) + 1))
redis.call('PEXPIRE', KEYS[1], ARGV[2])
redis.call('PEXPIRE', KEYS[2], ARGV[2])
return pair`)

// observeSuccess records a successful request: KEYS[1] success set, ARGV as
// for observeThrottle.
var observeSuccess = redis.NewScript(`
redis.call('ZADD', KEYS[1], tonumber(ARGV[1]), ARGV[1])
redis.call('ZREMRANGEBYRANK', KEYS[1], 0, -(tonumber(ARGV[3]) + 1))
redis.call('PEXPIRE', KEYS[1], ARGV[2])
return 0`)

// Authorize implements fetch.Stopper. It is called before each request is
// released, and again after every wait for the release: a stopped site, or
// a check that cannot be made, sends nothing. It has no side effects.
func (s *Stops) Authorize(ctx context.Context, site sites.Site) error {
	stop, ok, err := s.store.ActiveSiteStop(ctx, site.Name)
	if err != nil {
		return err
	}
	if ok {
		return &StoppedError{Stop: stop}
	}
	return nil
}

// Observe implements fetch.Stopper: it applies the stop rules to the
// response of the request t released.
func (s *Stops) Observe(ctx context.Context, site sites.Site, t fetch.Ticket, r fetch.Response) error {
	v := Classify(r)
	if site.StopOnFirstServerError && (r.StatusCode == http.StatusTooManyRequests || r.StatusCode >= 500 && r.StatusCode <= 599) &&
		v.Signal != Stop {
		// D-81: one throttling or server-error response to any request of
		// the site, robots.txt, scripts and data files included, stops it.
		v = Verdict{Signal: Stop, Kind: store.StopThrottled,
			Reason: fmt.Sprintf("HTTP %d (this site stops on its first 429 or 5xx response, D-81)", r.StatusCode)}
	}
	_, throttled, ok := Keys(site.Name)
	switch v.Signal {
	case Neutral:
		return nil
	case Success:
		err := observeSuccess.Run(ctx, s.rdb, []string{ok}, t.Seq, counterTTL.Milliseconds(), keepOutcomes).Err()
		if err != nil {
			return fmt.Errorf("sitestop: recording a success for %q: %w", site.Name, err)
		}
		return nil
	case Throttle:
		pair, err := observeThrottle.Run(ctx, s.rdb, []string{throttled, ok}, t.Seq, counterTTL.Milliseconds(), keepOutcomes).Int64()
		if err != nil {
			return fmt.Errorf("sitestop: recording a throttling response for %q: %w", site.Name, err)
		}
		if pair == 0 {
			return nil
		}
		v = Verdict{Signal: Stop, Kind: store.StopThrottled,
			Reason: fmt.Sprintf("%d consecutive throttling responses (429 or 5xx), requests #%d and #%d; this one: %s",
				ThrottleThreshold, min(pair, t.Seq), max(pair, t.Seq), v.Reason)}
	}
	return s.trip(ctx, store.SiteStop{Site: site.Name, Kind: v.Kind, Reason: v.Reason,
		URL: r.URL, StatusCode: r.StatusCode, Evidence: evidence(r)})
}

// ObserveRendered applies the challenge rule to the DOM a headless browser
// rendered (browser.RenderedObserver): a bot challenge or CAPTCHA that
// JavaScript put into the page stops the site at once, like one in a
// response (M5-B gate 1). Throttling is judged from responses only, so a
// rendered page records no success and no throttling.
func (s *Stops) ObserveRendered(ctx context.Context, site sites.Site, pageURL string, html []byte) error {
	marker := challengeMarker(fetch.Response{Header: http.Header{"Content-Type": {"text/html"}}, Body: html})
	if marker == "" {
		return nil
	}
	return s.trip(ctx, store.SiteStop{Site: site.Name, Kind: store.StopChallenge, URL: pageURL,
		Reason: "bot challenge in the rendered page: " + marker})
}

func (s *Stops) trip(ctx context.Context, stop store.SiteStop) error {
	active, created, err := s.store.StopSite(ctx, stop)
	if err != nil {
		return err
	}
	if created {
		s.logger.Warn("site stopped; no further requests are sent until a person resumes it",
			"site", active.Site, "kind", active.Kind, "reason", active.Reason, "url", active.URL, "status", active.StatusCode)
	}
	return &StoppedError{Stop: active}
}

// Stop stops a site by hand, for example after a complaint or a new terms
// page. It returns the active stop and whether this call created it.
func (s *Stops) Stop(ctx context.Context, site, reason string) (store.SiteStop, bool, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return store.SiteStop{}, false, errors.New("a reason is required to stop a site")
	}
	return s.store.StopSite(ctx, store.SiteStop{Site: site, Kind: store.StopManual, Reason: reason})
}

// Active returns the site's active stop, if any.
func (s *Stops) Active(ctx context.Context, site string) (store.SiteStop, bool, error) {
	return s.store.ActiveSiteStop(ctx, site)
}

// Resume clears a site's stop (D-53). It first drops the site's cached
// robots.txt result, so robots.txt is checked again before any page, and
// its throttling state; only then does it clear the PostgreSQL stop. If
// the Redis step fails the site stays stopped.
func (s *Stops) Resume(ctx context.Context, site sites.Site, note string) error {
	note = strings.TrimSpace(note)
	if note == "" {
		return errors.New("a note is required to resume a site")
	}
	if _, ok, err := s.store.ActiveSiteStop(ctx, site.Name); err != nil {
		return err
	} else if !ok {
		return fmt.Errorf("%w: %q", ErrNotStopped, site.Name)
	}
	seqKey, throttled, ok := Keys(site.Name)
	if err := s.rdb.Del(ctx, robots.CacheKey(site), seqKey, throttled, ok).Err(); err != nil {
		return fmt.Errorf("site %q stays stopped: clearing its robots.txt cache and throttling count: %w", site.Name, err)
	}
	cleared, err := s.store.ClearSiteStop(ctx, site.Name, note)
	if err != nil {
		return err
	}
	if !cleared {
		return fmt.Errorf("%w: %q (resumed by someone else)", ErrNotStopped, site.Name)
	}
	s.logger.Info("site resumed", "site", site.Name, "note", note)
	return nil
}
