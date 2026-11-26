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
	// Not used before the storage milestone.
	DatabaseURL string
	// RedisAddr is the Redis host:port (REDIS_ADDR).
	// Not used before the queue milestone.
	RedisAddr string

	// FetchTimeout bounds one page fetch, including reading the body (FETCH_TIMEOUT).
	FetchTimeout time.Duration
	// FetchMaxBytes is the largest response body accepted, after decompression (FETCH_MAX_BYTES).
	FetchMaxBytes int64
	// CrawlerContact is the contact address (e.g. an email) added to the
	// User-Agent (CRAWLER_CONTACT, COMP-3). Optional while only local test
	// servers are fetched; required before any live crawling (D-33).
	CrawlerContact string
}

// Defaults for optional settings.
const (
	DefaultLogLevel   = "info"
	DefaultHTTPAddr   = ":8080"
	DefaultAPIBaseURL = "http://localhost:8080"

	DefaultFetchTimeout  = 30 * time.Second
	DefaultFetchMaxBytes = 5 << 20 // 5 MiB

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
	}

	level := valueOr(getenv("LOG_LEVEL"), DefaultLogLevel)
	if err := cfg.LogLevel.UnmarshalText([]byte(level)); err != nil {
		return Config{}, fmt.Errorf("LOG_LEVEL: invalid value %q: %w", level, err)
	}

	if err := validateHTTPURL(cfg.APIBaseURL); err != nil {
		return Config{}, fmt.Errorf("API_BASE_URL: %w", err)
	}

	if v := getenv("FETCH_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 || d > MaxFetchTimeout {
			return Config{}, fmt.Errorf("FETCH_TIMEOUT: %q must be a duration between 0 and %s (e.g. 30s)", v, MaxFetchTimeout)
		}
		cfg.FetchTimeout = d
	}

	if v := getenv("FETCH_MAX_BYTES"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			return Config{}, fmt.Errorf("FETCH_MAX_BYTES: %q must be a positive number of bytes", v)
		}
		cfg.FetchMaxBytes = n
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
