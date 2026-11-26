// Package config loads service configuration from environment variables.
//
// Every service uses the same Config and ignores the fields it does not need.
// Fields are added only when a milestone starts using them.
package config

import (
	"fmt"
	"log/slog"
	"net/url"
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
}

// Defaults for optional settings.
const (
	DefaultLogLevel   = "info"
	DefaultHTTPAddr   = ":8080"
	DefaultAPIBaseURL = "http://localhost:8080"
)

// Load reads configuration through getenv (normally os.Getenv), applies
// defaults for unset values and validates the result.
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		HTTPAddr:    valueOr(getenv("HTTP_ADDR"), DefaultHTTPAddr),
		APIBaseURL:  valueOr(getenv("API_BASE_URL"), DefaultAPIBaseURL),
		DatabaseURL: getenv("DATABASE_URL"),
		RedisAddr:   getenv("REDIS_ADDR"),
	}

	level := valueOr(getenv("LOG_LEVEL"), DefaultLogLevel)
	if err := cfg.LogLevel.UnmarshalText([]byte(level)); err != nil {
		return Config{}, fmt.Errorf("LOG_LEVEL: invalid value %q: %w", level, err)
	}

	if err := validateHTTPURL(cfg.APIBaseURL); err != nil {
		return Config{}, fmt.Errorf("API_BASE_URL: %w", err)
	}

	return cfg, nil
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
