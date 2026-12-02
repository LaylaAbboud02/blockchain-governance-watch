// Package config loads service configuration from environment variables.
//
// Every service uses the same Config and ignores the fields it does not need.
// Fields are added only when a milestone starts using them.
package config

import (
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Config holds settings shared by the API, web UI, worker and dispatcher.
type Config struct {
	// LogLevel is the minimum log level (LOG_LEVEL: debug, info, warn, error).
	LogLevel slog.Level
	// HTTPAddr is the listen address for HTTP services (HTTP_ADDR).
	HTTPAddr string
	// APIBaseURL is the REST API's base URL, used by the web UI (API_BASE_URL).
	APIBaseURL string
	// DatabaseURL is the PostgreSQL connection URL (DATABASE_URL).
	DatabaseURL string
	// RedisAddr is the Redis host:port (REDIS_ADDR).
	RedisAddr string

	// FetchTimeout bounds one page fetch, including reading the body (FETCH_TIMEOUT).
	FetchTimeout time.Duration
	// FetchMaxBytes is the largest response body accepted, after decompression (FETCH_MAX_BYTES).
	FetchMaxBytes int64
	// CrawlerContact is the contact address (e.g. an email) added to the
	// User-Agent (CRAWLER_CONTACT, COMP-3). Optional while only local test
	// servers are fetched; required before any live crawling (D-33).
	CrawlerContact string

	// WorkerConcurrency is the number of crawl tasks one worker container runs at once (WORKER_CONCURRENCY).
	WorkerConcurrency int
	// CrawlMaxRetry is how many times a failed crawl task is retried; a task
	// runs at most CrawlMaxRetry+1 times (CRAWL_MAX_RETRY).
	CrawlMaxRetry int
	// RetryBaseDelay is the first retry delay; later retries back off exponentially (RETRY_BASE_DELAY).
	RetryBaseDelay time.Duration
	// DispatchInterval is how often the dispatcher claims and reconciles work (DISPATCH_INTERVAL).
	DispatchInterval time.Duration
	// DispatchStaleAfter is how long a row may stay queued before the
	// dispatcher checks its task in the queue (DISPATCH_STALE_AFTER).
	DispatchStaleAfter time.Duration
	// DispatchBatch is the most rows the dispatcher claims or reconciles per round (DISPATCH_BATCH).
	DispatchBatch int

	// RenderTimeout bounds one headless-browser render, after the page
	// itself was fetched (RENDER_TIMEOUT). The dispatcher adds it to the
	// task bound of browser sites.
	RenderTimeout time.Duration
	// BrowserWorker makes a worker serve the browser queue with a headless
	// Chrome instead of the plain-HTTP queue (BROWSER_WORKER=true).
	BrowserWorker bool
	// BrowserRealSites lets a browser worker render real (non-local) sites
	// (BROWSER_REAL_SITES=true; default false, D-85). Off, every real site
	// is refused before any network access (D-60), so only local test
	// sites are rendered. Only the authorized host-browser operations
	// (scripts/siteb/crawl.sh) turn it on; the browser-worker container
	// keeps it off.
	BrowserRealSites bool
	// ChromePath is the Chrome or Chromium binary of a browser worker
	// (CHROME_PATH); empty means the usual install locations.
	ChromePath string

	// API accounts (D-65): one admin and one viewer, HTTP Basic. They have
	// no defaults; the API checks them (internal/api.NewAccounts) and,
	// while they are missing or invalid, refuses every route except GET
	// /health. They must never be logged (API_ADMIN_USER,
	// API_ADMIN_PASSWORD, API_VIEWER_USER, API_VIEWER_PASSWORD).
	APIAdminUser, APIAdminPassword   string
	APIViewerUser, APIViewerPassword string

	// WebCookieSecure declares that the web UI is served over HTTPS (for
	// example behind a TLS proxy): its session cookie gets the Secure flag
	// and logins are accepted from any host. Without it, logins are
	// accepted only on localhost (WEB_COOKIE_SECURE=true, D-69).
	WebCookieSecure bool
}

// Defaults for optional settings.
const (
	DefaultLogLevel   = "info"
	DefaultHTTPAddr   = ":8080"
	DefaultAPIBaseURL = "http://localhost:8080"

	DefaultFetchTimeout  = 30 * time.Second
	DefaultFetchMaxBytes = 5 << 20 // 5 MiB

	DefaultWorkerConcurrency  = 4
	DefaultCrawlMaxRetry      = 3
	DefaultRetryBaseDelay     = 10 * time.Second
	DefaultDispatchInterval   = 2 * time.Second
	DefaultDispatchStaleAfter = 5 * time.Minute
	DefaultDispatchBatch      = 100
	DefaultRenderTimeout      = 60 * time.Second

	// MaxFetchTimeout and MaxCrawlerContactLength reject values that are
	// almost certainly mistakes.
	MaxFetchTimeout         = 5 * time.Minute
	MaxCrawlerContactLength = 200
)

// Load reads configuration through getenv (normally os.Getenv), applies
// defaults for unset values and validates the result.
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		HTTPAddr:    valueOr(getenv("HTTP_ADDR"), DefaultHTTPAddr),
		APIBaseURL:  valueOr(getenv("API_BASE_URL"), DefaultAPIBaseURL),
		DatabaseURL: getenv("DATABASE_URL"),
		RedisAddr:   getenv("REDIS_ADDR"),

		FetchTimeout:   DefaultFetchTimeout,
		FetchMaxBytes:  DefaultFetchMaxBytes,
		CrawlerContact: strings.TrimSpace(getenv("CRAWLER_CONTACT")),

		WorkerConcurrency:  DefaultWorkerConcurrency,
		CrawlMaxRetry:      DefaultCrawlMaxRetry,
		RetryBaseDelay:     DefaultRetryBaseDelay,
		DispatchInterval:   DefaultDispatchInterval,
		DispatchStaleAfter: DefaultDispatchStaleAfter,
		DispatchBatch:      DefaultDispatchBatch,
		RenderTimeout:      DefaultRenderTimeout,
		ChromePath:         strings.TrimSpace(getenv("CHROME_PATH")),

		APIAdminUser:      getenv("API_ADMIN_USER"),
		APIAdminPassword:  getenv("API_ADMIN_PASSWORD"),
		APIViewerUser:     getenv("API_VIEWER_USER"),
		APIViewerPassword: getenv("API_VIEWER_PASSWORD"),
	}

	level := valueOr(getenv("LOG_LEVEL"), DefaultLogLevel)
	if err := cfg.LogLevel.UnmarshalText([]byte(level)); err != nil {
		return Config{}, fmt.Errorf("LOG_LEVEL: invalid value %q: %w", level, err)
	}

	if err := validateHTTPURL(cfg.APIBaseURL); err != nil {
		return Config{}, fmt.Errorf("API_BASE_URL: %w", err)
	}

	durations := []struct {
		name string
		dst  *time.Duration
		max  time.Duration
	}{
		{"FETCH_TIMEOUT", &cfg.FetchTimeout, MaxFetchTimeout},
		{"RETRY_BASE_DELAY", &cfg.RetryBaseDelay, time.Hour},
		{"DISPATCH_INTERVAL", &cfg.DispatchInterval, time.Hour},
		{"DISPATCH_STALE_AFTER", &cfg.DispatchStaleAfter, 24 * time.Hour},
		{"RENDER_TIMEOUT", &cfg.RenderTimeout, MaxFetchTimeout},
	}
	for _, d := range durations {
		if err := parseDuration(getenv(d.name), d.dst, d.max); err != nil {
			return Config{}, fmt.Errorf("%s: %w", d.name, err)
		}
	}

	if v := getenv("FETCH_MAX_BYTES"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			return Config{}, fmt.Errorf("FETCH_MAX_BYTES: %q must be a positive number of bytes", v)
		}
		cfg.FetchMaxBytes = n
	}

	ints := []struct {
		name     string
		dst      *int
		min, max int
	}{
		{"WORKER_CONCURRENCY", &cfg.WorkerConcurrency, 1, 64},
		{"CRAWL_MAX_RETRY", &cfg.CrawlMaxRetry, 0, 10},
		{"DISPATCH_BATCH", &cfg.DispatchBatch, 1, 1000},
	}
	for _, n := range ints {
		if err := parseInt(getenv(n.name), n.dst, n.min, n.max); err != nil {
			return Config{}, fmt.Errorf("%s: %w", n.name, err)
		}
	}

	switch v := getenv("BROWSER_WORKER"); v {
	case "", "false":
	case "true":
		cfg.BrowserWorker = true
	default:
		return Config{}, fmt.Errorf("BROWSER_WORKER: %q must be true or false", v)
	}
	switch v := getenv("BROWSER_REAL_SITES"); v {
	case "", "false":
	case "true":
		cfg.BrowserRealSites = true
	default:
		return Config{}, fmt.Errorf("BROWSER_REAL_SITES: %q must be true or false", v)
	}
	switch v := getenv("WEB_COOKIE_SECURE"); v {
	case "", "false":
	case "true":
		cfg.WebCookieSecure = true
	default:
		return Config{}, fmt.Errorf("WEB_COOKIE_SECURE: %q must be true or false", v)
	}

	if err := validateContact(cfg.CrawlerContact); err != nil {
		return Config{}, fmt.Errorf("CRAWLER_CONTACT: %w", err)
	}

	return cfg, nil
}

// validateContact keeps the User-Agent well-formed: the contact is placed
// inside its parenthesized comment, so it must be short, printable and free
// of the characters that would end or split that comment.
func validateContact(contact string) error {
	if len(contact) > MaxCrawlerContactLength {
		return fmt.Errorf("longer than %d characters", MaxCrawlerContactLength)
	}
	for _, r := range contact {
		if r > unicode.MaxASCII || !unicode.IsPrint(r) || strings.ContainsRune("();\\", r) {
			return fmt.Errorf("%q contains a character not allowed in a User-Agent comment", contact)
		}
	}
	return nil
}

// parseDuration sets *dst from v (a Go duration such as "30s") unless v is empty.
func parseDuration(v string, dst *time.Duration, max time.Duration) error {
	if v == "" {
		return nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 || d > max {
		return fmt.Errorf("%q must be a duration greater than 0 and at most %s (e.g. 30s)", v, max)
	}
	*dst = d
	return nil
}

// parseInt sets *dst from v unless v is empty.
func parseInt(v string, dst *int, min, max int) error {
	if v == "" {
		return nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < min || n > max {
		return fmt.Errorf("%q must be a whole number from %d to %d", v, min, max)
	}
	*dst = n
	return nil
}

func valueOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func validateHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid URL %q: %w", raw, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("URL %q must use http or https", raw)
	}
	if u.Host == "" {
		return fmt.Errorf("URL %q has no host", raw)
	}
	return nil
}
