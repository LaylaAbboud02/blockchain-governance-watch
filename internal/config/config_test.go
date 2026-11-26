package config

import (
	"log/slog"
	"testing"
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
}

func TestLoadOverrides(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		"LOG_LEVEL":    "debug",
		"HTTP_ADDR":    ":9090",
		"API_BASE_URL": "http://api:8080",
		"DATABASE_URL": "postgres://user:pass@postgres:5432/db",
		"REDIS_ADDR":   "redis:6379",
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
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Load(env(tt.values)); err == nil {
				t.Error("Load() error = nil, want an error")
			}
		})
	}
}
