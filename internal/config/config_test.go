package config

import (
	"log/slog"
	"strings"
	"testing"
	"time"
)

// env returns a getenv function backed by a map.
func env(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Errorf("LogLevel = %v, want %v", cfg.LogLevel, slog.LevelInfo)
	}
	if cfg.HTTPAddr != DefaultHTTPAddr {
		t.Errorf("HTTPAddr = %q, want %q", cfg.HTTPAddr, DefaultHTTPAddr)
	}
	if cfg.APIBaseURL != DefaultAPIBaseURL {
		t.Errorf("APIBaseURL = %q, want %q", cfg.APIBaseURL, DefaultAPIBaseURL)
	}
	if cfg.DatabaseURL != "" || cfg.RedisAddr != "" {
		t.Errorf("DatabaseURL/RedisAddr = %q/%q, want empty", cfg.DatabaseURL, cfg.RedisAddr)
	}
	if cfg.FetchTimeout != DefaultFetchTimeout || cfg.FetchMaxBytes != DefaultFetchMaxBytes {
		t.Errorf("FetchTimeout/FetchMaxBytes = %v/%d, want defaults", cfg.FetchTimeout, cfg.FetchMaxBytes)
	}
	if cfg.CrawlerContact != "" {
		t.Errorf("CrawlerContact = %q, want empty (optional)", cfg.CrawlerContact)
	}
	if cfg.WorkerConcurrency != DefaultWorkerConcurrency || cfg.CrawlMaxRetry != DefaultCrawlMaxRetry ||
		cfg.RetryBaseDelay != DefaultRetryBaseDelay || cfg.DispatchInterval != DefaultDispatchInterval ||
		cfg.DispatchStaleAfter != DefaultDispatchStaleAfter || cfg.DispatchBatch != DefaultDispatchBatch {
		t.Errorf("queue settings = %+v, want defaults", cfg)
	}
	if cfg.RenderTimeout != DefaultRenderTimeout || cfg.BrowserWorker || cfg.ChromePath != "" {
		t.Errorf("browser settings = %v/%v/%q, want 60s, an HTTP worker, no Chrome path", cfg.RenderTimeout, cfg.BrowserWorker, cfg.ChromePath)
	}
	// Real sites are refused by a browser worker unless explicitly allowed (D-85).
	if cfg.BrowserRealSites {
		t.Error("BrowserRealSites = true by default, want false")
	}
}

func TestLoadOverrides(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		"LOG_LEVEL":    "debug",
		"HTTP_ADDR":    ":9090",
		"API_BASE_URL": "http://api:8080",
		"DATABASE_URL": "postgres://user:pass@postgres:5432/db",
		"REDIS_ADDR":   "redis:6379",

		"FETCH_TIMEOUT":   "10s",
		"FETCH_MAX_BYTES": "1048576",
		"CRAWLER_CONTACT": " crawler-admin@example.org ",

		"WORKER_CONCURRENCY":   "8",
		"CRAWL_MAX_RETRY":      "0",
		"RETRY_BASE_DELAY":     "500ms",
		"DISPATCH_INTERVAL":    "1s",
		"DISPATCH_STALE_AFTER": "2m",
		"DISPATCH_BATCH":       "50",

		"RENDER_TIMEOUT":     "90s",
		"BROWSER_WORKER":     "true",
		"BROWSER_REAL_SITES": "true",
		"CHROME_PATH":        " /usr/bin/chromium ",
	}))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	want := Config{
		LogLevel:    slog.LevelDebug,
		HTTPAddr:    ":9090",
		APIBaseURL:  "http://api:8080",
		DatabaseURL: "postgres://user:pass@postgres:5432/db",
		RedisAddr:   "redis:6379",

		FetchTimeout:   10 * time.Second,
		FetchMaxBytes:  1 << 20,
		CrawlerContact: "crawler-admin@example.org",

		WorkerConcurrency:  8,
		CrawlMaxRetry:      0,
		RetryBaseDelay:     500 * time.Millisecond,
		DispatchInterval:   time.Second,
		DispatchStaleAfter: 2 * time.Minute,
		DispatchBatch:      50,

		RenderTimeout:    90 * time.Second,
		BrowserWorker:    true,
		BrowserRealSites: true,
		ChromePath:       "/usr/bin/chromium",
	}
	if cfg != want {
		t.Errorf("Load() = %+v, want %+v", cfg, want)
	}
}

func TestLoadInvalid(t *testing.T) {
	tests := []struct {
		name   string
		values map[string]string
	}{
		{"unknown log level", map[string]string{"LOG_LEVEL": "verbose"}},
		{"API URL without scheme", map[string]string{"API_BASE_URL": "api:8080"}},
		{"API URL with unsupported scheme", map[string]string{"API_BASE_URL": "ftp://api:8080"}},
		{"API URL without host", map[string]string{"API_BASE_URL": "http://"}},
		{"unparseable API URL", map[string]string{"API_BASE_URL": "http://api:bad port"}},
		{"fetch timeout not a duration", map[string]string{"FETCH_TIMEOUT": "30"}},
		{"fetch timeout zero", map[string]string{"FETCH_TIMEOUT": "0s"}},
		{"fetch timeout too long", map[string]string{"FETCH_TIMEOUT": "1h"}},
		{"fetch max bytes not a number", map[string]string{"FETCH_MAX_BYTES": "5MB"}},
		{"fetch max bytes zero", map[string]string{"FETCH_MAX_BYTES": "0"}},
		{"contact closes the UA comment", map[string]string{"CRAWLER_CONTACT": "a@example.org) Evil/1.0"}},
		{"contact with newline", map[string]string{"CRAWLER_CONTACT": "a@example.org\nX-Header: 1"}},
		{"contact too long", map[string]string{"CRAWLER_CONTACT": strings.Repeat("a", MaxCrawlerContactLength+1)}},
		{"worker concurrency zero", map[string]string{"WORKER_CONCURRENCY": "0"}},
		{"worker concurrency not a number", map[string]string{"WORKER_CONCURRENCY": "four"}},
		{"max retry negative", map[string]string{"CRAWL_MAX_RETRY": "-1"}},
		{"max retry too large", map[string]string{"CRAWL_MAX_RETRY": "11"}},
		{"retry base delay zero", map[string]string{"RETRY_BASE_DELAY": "0s"}},
		{"dispatch interval not a duration", map[string]string{"DISPATCH_INTERVAL": "2"}},
		{"stale after too long", map[string]string{"DISPATCH_STALE_AFTER": "48h"}},
		{"dispatch batch too large", map[string]string{"DISPATCH_BATCH": "5000"}},
		{"render timeout too long", map[string]string{"RENDER_TIMEOUT": "1h"}},
		{"browser worker not a boolean", map[string]string{"BROWSER_WORKER": "yes"}},
		{"browser real sites not a boolean", map[string]string{"BROWSER_REAL_SITES": "1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Load(env(tt.values)); err == nil {
				t.Error("Load() error = nil, want an error")
			}
		})
	}
}
