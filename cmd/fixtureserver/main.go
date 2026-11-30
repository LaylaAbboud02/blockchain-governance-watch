// Command fixtureserver serves the local Compose demo site (D-38, "demo"
// profile): a synthetic home page linking to the three saved, licensed BIP
// fixtures, those BIPs, and bips.dev's recorded robots.txt. Every page has a
// weak ETag and a Last-Modified date and answers matching conditional
// requests with 304, so the demo can show a full crawl followed by an
// incremental one. Workers crawl it as the code-defined site
// http://fixture-server:8080; it never contacts any other site. It is the
// local test server (D-10): query parameters on a page URL inject delays,
// timeouts, error statuses with Retry-After and temporary or permanent
// failures on demand (internal/failsim, FAIL-5), for example
// http://fixture-server:8080/9/?fail=503&times=1.
//
// With FIXTURE_MODE=bench it serves the local benchmark site instead
// (internal/benchsite, D-72), as http://bench-server:8080: BENCH_PAGES
// synthetic pages with fixed per-page delays, plus the controlled edits
// BENCH_EDITED and BENCH_REMOVED for the versioning and removal demos.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/benchsite"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/config"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/failsim"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/server"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
)

func main() {
	if err := run(); err != nil {
		slog.Error("fixture server exited with error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}
	logger := server.NewLogger(os.Stdout, "fixtureserver", cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch mode := os.Getenv("FIXTURE_MODE"); mode {
	case "", "demo":
	case "bench":
		// The local benchmark site (D-72), served as http://bench-server:8080.
		bc, err := benchsite.ConfigFromEnv(os.Getenv)
		if err != nil {
			return fmt.Errorf("benchmark site config: %w", err)
		}
		site, err := benchsite.New(bc)
		if err != nil {
			return fmt.Errorf("generating the benchmark site: %w", err)
		}
		logger.Info("serving benchmark pages", "addr", cfg.HTTPAddr, "documents", site.Documents(),
			"delay_min", bc.DelayMin, "delay_max", bc.DelayMax, "edited", keys(bc.Edited), "removed", keys(bc.Removed))
		return server.RunHTTP(ctx, logger, cfg.HTTPAddr, withFailures(site.Handler(logger), logger))
	default:
		return fmt.Errorf("FIXTURE_MODE %q must be demo or bench", mode)
	}

	pages, err := bips.DemoPages()
	if err != nil {
		return fmt.Errorf("loading fixtures: %w", err)
	}
	logger.Info("serving demo pages", "addr", cfg.HTTPAddr, "pages", len(pages))
	return server.RunHTTP(ctx, logger, cfg.HTTPAddr, withFailures(handler(pages, logger), logger))
}

// keys returns a page set's numbers in ascending order, for the log.
func keys(set map[int]bool) []int {
	out := make([]int, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// withFailures adds on-demand failure injection (internal/failsim) to the
// demo pages. Requests without failure parameters are served unchanged.
func withFailures(pages http.Handler, logger *slog.Logger) http.Handler {
	return failsim.New(pages, logger)
}

// lastModified is every demo page's Last-Modified date: when the saved BIP
// fixtures were fetched (testdata/README.md). The pages never change while
// the server runs.
var lastModified = time.Date(2026, 11, 26, 13, 37, 0, 0, time.UTC)

type page struct {
	body []byte
	etag string
}

// handler serves the demo pages with validators. http.ServeContent answers
// If-None-Match (weak comparison) and, without it, If-Modified-Since with
// 304 Not Modified, as RFC 9110 specifies.
func handler(pages map[string][]byte, logger *slog.Logger) http.Handler {
	served := make(map[string]page, len(pages))
	for path, body := range pages {
		sum := sha256.Sum256(body)
		served[path] = page{body: body, etag: `W/"` + hex.EncodeToString(sum[:8]) + `"`}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			_, _ = w.Write([]byte("ok"))
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/robots.txt" {
			logger.Info("robots.txt served", "user_agent", r.UserAgent())
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte(bips.RecordedRobotsTxt))
			return
		}
		p, ok := served[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("ETag", p.etag)
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		http.ServeContent(rec, r, "", lastModified, bytes.NewReader(p.body))
		logger.Info("fixture served", "path", r.URL.Path, "status", rec.status,
			"conditional", r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Modified-Since") != "",
			"user_agent", r.UserAgent())
	})
}

// statusRecorder remembers the status code for the log line.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}
