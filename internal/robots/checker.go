package robots

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
)

// Defaults for a Checker (D-46).
const (
	// DefaultTTL keeps a parsed (or 4xx) robots.txt for a day (RFC 9309 §2.4).
	DefaultTTL = 24 * time.Hour
	// DefaultUnavailableTTL keeps "unavailable" for a short time, or until
	// the server's Retry-After if that is later.
	DefaultUnavailableTTL = time.Minute
	// DefaultLockTTL bounds one worker's first fetch of a site's robots.txt
	// (a fetch timeout plus waiting for a request slot).
	DefaultLockTTL = 90 * time.Second
	// DefaultMaxWait is how long a worker waits for another worker's fetch.
	DefaultMaxWait = 20 * time.Second
	// DefaultPoll is how often a waiting worker checks the cache.
	DefaultPoll = 100 * time.Millisecond
)

const (
	cachePrefix = "bgw:robots:"
	lockPrefix  = "bgw:robots-lock:"
)

// Fetcher fetches a site's robots.txt (implemented by *fetch.Fetcher).
type Fetcher interface {
	FetchRobots(ctx context.Context, site sites.Site) (*fetch.RobotsResult, error)
}

// Options configure a Checker. Zero durations use the defaults.
type Options struct {
	TTL            time.Duration
	UnavailableTTL time.Duration
	LockTTL        time.Duration
	MaxWait        time.Duration
	Poll           time.Duration
}

// Checker enforces robots.txt for every page request (D-45, D-46). It
// implements fetch.Gate. Results are cached in Redis and shared by all
// workers; the first fetch of a site's robots.txt is coordinated with a
// Redis lock, so simultaneous cache misses send a single request.
type Checker struct {
	rdb     redis.UniversalClient
	fetcher Fetcher
	opts    Options
	// afterMiss runs after a cache miss, before taking the lock; tests use
	// it to let another worker finish in between.
	afterMiss func()
}

// NewChecker returns a checker that fetches robots.txt with fetcher (which
// must not itself be gated by this checker).
func NewChecker(rdb redis.UniversalClient, fetcher Fetcher, opts Options) *Checker {
	set := func(d *time.Duration, def time.Duration) {
		if *d <= 0 {
			*d = def
		}
	}
	set(&opts.TTL, DefaultTTL)
	set(&opts.UnavailableTTL, DefaultUnavailableTTL)
	set(&opts.LockTTL, DefaultLockTTL)
	set(&opts.MaxWait, DefaultMaxWait)
	set(&opts.Poll, DefaultPoll)
	return &Checker{rdb: rdb, fetcher: fetcher, opts: opts}
}

// state is what is known about a site's robots.txt.
type state string

const (
	stateRules       state = "rules"       // 2xx: parse and apply the body
	stateAllowAll    state = "allow_all"   // 4xx except 401, 403 and 429: no restrictions (RFC 9309 §2.3.1.3)
	stateUnavailable state = "unavailable" // 429, 5xx, network error: fetch nothing (§2.3.1.4); also 401 and 403 (D-53)
	// stateInvalid: the site requires a valid robots.txt (RequireRobotsTxt)
	// and the response is not one: fetch nothing (D-60, D-79).
	stateInvalid state = "invalid"
)

type entry struct {
	State     state     `json:"state"`
	Status    int       `json:"status,omitempty"`
	Body      string    `json:"body,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	FetchedAt time.Time `json:"fetched_at"`
}

// Allow implements fetch.Gate. It returns nil if the URL may be fetched,
// an error wrapping fetch.ErrDisallowed for an explicit disallow, a
// *fetch.UnavailableError while robots.txt cannot be obtained (After is
// when the cached "unavailable" result expires), or another error if the
// cache cannot be used. In every non-nil case nothing may be fetched.
func (c *Checker) Allow(ctx context.Context, site sites.Site, rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("robots: parsing %q: %w", rawURL, err)
	}
	target := u.EscapedPath()
	if u.RawQuery != "" {
		target += "?" + u.RawQuery
	}
	if target == "/robots.txt" {
		return nil
	}

	e, ttl, err := c.lookup(ctx, site)
	if err != nil {
		return err
	}
	switch e.State {
	case stateAllowAll:
		return nil
	case stateRules:
		if Parse([]byte(e.Body)).Allowed(fetch.ProductToken, target) {
			return nil
		}
		return fmt.Errorf("%w: %s", fetch.ErrDisallowed, target)
	case stateInvalid:
		return fmt.Errorf("%w: %s", fetch.ErrRobotsInvalid, e.Reason)
	default:
		return &fetch.UnavailableError{Err: errors.New(e.Reason), After: ttl}
	}
}

func origin(site sites.Site) string { return site.Scheme + "://" + site.Host }

// CacheKey is the Redis key of a site's cached robots.txt result. Resuming a
// stopped site deletes it, so robots.txt is checked again first (D-53).
func CacheKey(site sites.Site) string { return cachePrefix + origin(site) }

// lookup returns the site's cached robots.txt result and its remaining
// lifetime, fetching it if no worker has yet.
func (c *Checker) lookup(ctx context.Context, site sites.Site) (entry, time.Duration, error) {
	key, lock := CacheKey(site), lockPrefix+origin(site)
	deadline := time.Now().Add(c.opts.MaxWait)
	for {
		e, ttl, found, err := c.cached(ctx, key)
		if err != nil || found {
			return e, ttl, err
		}
		if c.afterMiss != nil {
			c.afterMiss()
		}

		token, err := randomToken()
		if err != nil {
			return entry{}, 0, err
		}
		won, err := c.rdb.SetNX(ctx, lock, token, c.opts.LockTTL).Result()
		if err != nil {
			return entry{}, 0, fmt.Errorf("robots: taking the fetch lock: %w", err)
		}
		if won {
			// Another worker may have stored the result and released the lock
			// between our cache miss and taking the lock: check again.
			e, ttl, found, err := c.cached(ctx, key)
			if err == nil && !found {
				e, ttl, err = c.fetchAndStore(ctx, site, key)
			}
			c.release(lock, token)
			return e, ttl, err
		}

		// Another worker is fetching it: wait for its result.
		if time.Now().After(deadline) {
			return entry{}, 0, &fetch.UnavailableError{
				Err: errors.New("another worker's robots.txt fetch did not finish in time"), After: c.opts.Poll * 10}
		}
		timer := time.NewTimer(c.opts.Poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return entry{}, 0, ctx.Err()
		case <-timer.C:
		}
	}
}

func (c *Checker) cached(ctx context.Context, key string) (entry, time.Duration, bool, error) {
	raw, err := c.rdb.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return entry{}, 0, false, nil
	}
	if err != nil {
		return entry{}, 0, false, fmt.Errorf("robots: reading the cache: %w", err)
	}
	var e entry
	if err := json.Unmarshal(raw, &e); err != nil {
		return entry{}, 0, false, fmt.Errorf("robots: decoding the cache: %w", err)
	}
	ttl, err := c.rdb.PTTL(ctx, key).Result()
	if err != nil {
		return entry{}, 0, false, fmt.Errorf("robots: reading the cache lifetime: %w", err)
	}
	if ttl < 0 {
		ttl = 0
	}
	return e, ttl, true, nil
}

// fetchAndStore fetches robots.txt, classifies the result per RFC 9309 and
// caches it. Failures that say nothing about the site (our own rate limit,
// shutdown, Redis) are returned without caching, and so is a stopped site:
// with the site-wide stop, a 401, 403 or bot challenge on robots.txt stops
// the site (the fetcher returns KindStopped) and nothing is cached (D-53).
func (c *Checker) fetchAndStore(ctx context.Context, site sites.Site, key string) (entry, time.Duration, error) {
	e := entry{FetchedAt: time.Now().UTC()}
	ttl := c.opts.TTL
	res, err := c.fetcher.FetchRobots(ctx, site)
	switch {
	case err != nil:
		var fe *fetch.Error
		if errors.As(err, &fe) && (fe.Kind == fetch.KindRateLimited || fe.Kind == fetch.KindCancelled ||
			fe.Kind == fetch.KindPolicy || fe.Kind == fetch.KindStopped) {
			return entry{}, 0, err
		}
		if errors.Is(err, sites.ErrPilotRefused) {
			// Nothing was sent (D-77): not a property of the site, not cached.
			return entry{}, 0, err
		}
		// Network error, timeout, TLS, or a redirect off the site: unreachable.
		e.State, e.Reason, ttl = stateUnavailable, err.Error(), c.opts.UnavailableTTL
	case site.RequireRobotsTxt && !validRobotsTxt(res):
		// Not permission to crawl (D-60): only a real robots.txt is. Kept
		// briefly, so a corrected file is seen soon; 429/5xx stay temporary.
		e.State, e.Status = stateInvalid, res.StatusCode
		e.Reason = fmt.Sprintf("HTTP %d (%s) for %s is not a plain-text robots.txt, which this site requires",
			res.StatusCode, res.ContentType, res.URL)
		ttl = c.opts.UnavailableTTL
	case res.StatusCode >= 200 && res.StatusCode < 300:
		e.State, e.Status, e.Body = stateRules, res.StatusCode, string(res.Body)
	case res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500:
		e.State, e.Status = stateUnavailable, res.StatusCode
		e.Reason = fmt.Sprintf("HTTP %d for %s", res.StatusCode, res.URL)
		// Never ask again before the server's Retry-After.
		ttl = max(c.opts.UnavailableTTL, res.RetryAfter)
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		// Stricter than RFC 9309, which allows everything after any 4xx: a
		// site that refuses robots.txt is not crawled (D-53). Only reached
		// without the site-wide stop, which stops the site instead.
		e.State, e.Status = stateUnavailable, res.StatusCode
		e.Reason = fmt.Sprintf("HTTP %d for %s (robots.txt refused; not treated as allow-all)", res.StatusCode, res.URL)
		ttl = c.opts.UnavailableTTL
	case res.StatusCode >= 400:
		e.State, e.Status = stateAllowAll, res.StatusCode
	default: // 1xx, or a 3xx that could not be followed
		e.State, e.Status = stateUnavailable, res.StatusCode
		e.Reason = fmt.Sprintf("HTTP %d for %s", res.StatusCode, res.URL)
		ttl = c.opts.UnavailableTTL
	}

	raw, err := json.Marshal(e)
	if err != nil {
		return entry{}, 0, err
	}
	if err := c.rdb.Set(ctx, key, raw, ttl).Err(); err != nil {
		return entry{}, 0, fmt.Errorf("robots: writing the cache: %w", err)
	}
	return e, ttl, nil
}

// validRobotsTxt reports whether a response is a real robots.txt for a site
// that requires one (D-79): HTTP 2xx, media type text/plain, and a body
// that does not start like an HTML document. A 429 or 5xx is not judged
// here: it stays "unavailable" (temporary), and 401/403 stop the site.
func validRobotsTxt(res *fetch.RobotsResult) bool {
	if res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500 {
		return true
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden
	}
	mediaType, _, err := mime.ParseMediaType(res.ContentType)
	if err != nil || mediaType != "text/plain" {
		return false
	}
	// robots.txt lines never start with "<"; an HTML page always does.
	return !strings.HasPrefix(strings.TrimSpace(string(res.Body)), "<")
}

// releaseLock deletes the lock only if this worker still holds it.
var releaseLock = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0`)

func (c *Checker) release(lock, token string) {
	// Best effort with a fresh context: the lock also expires on its own.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = releaseLock.Run(ctx, c.rdb, []string{lock}, token).Err()
}

func randomToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("robots: lock token: %w", err)
	}
	return hex.EncodeToString(b), nil
}
