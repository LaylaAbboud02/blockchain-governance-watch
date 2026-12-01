//go:build integration

package e2e

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/browser"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/govtool"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/submit"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/worker"
)

// archiveSiteName is GovTool's practice copy (archiveSite). GovTool was the
// provisional Site B until D-79; its adapter stays tested on local data.
const archiveSiteName = "govtool-practice"

// archiveServer serves the synthetic budget-proposal archive and counts
// requests per path.
type archiveServer struct {
	*httptest.Server
	mu   sync.Mutex
	hits map[string]int
	uas  map[string]bool
}

func newArchiveServer(t *testing.T, proposals int) *archiveServer {
	t.Helper()
	return newCountingArchive(t, govtool.SyntheticArchive{Proposals: proposals}.Handler())
}

// newCountingArchive serves h and counts requests per URI and User-Agent.
func newCountingArchive(t *testing.T, h http.Handler) *archiveServer {
	t.Helper()
	s := &archiveServer{hits: map[string]int{}, uas: map[string]bool{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.hits[r.URL.RequestURI()]++
		s.uas[r.UserAgent()] = true
		s.mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *archiveServer) snapshot() (map[string]int, map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hits, uas := map[string]int{}, map[string]bool{}
	for k, v := range s.hits {
		hits[k] = v
	}
	for k := range s.uas {
		uas[k] = true
	}
	return hits, uas
}

// archiveSite is the GovTool definition, unchanged except for its origin (a
// local server), the Local flag, enabled fetching, a fast rate and its
// robots.txt requirement: the synthetic archive reproduces GovTool's HTML
// robots.txt, which the requirement refuses (TestGovToolStaysBlocked); the
// practice run exercises the browser path only. Same adapter, render
// selectors, "Read more" click, link rules and limits.
func archiveSite(t *testing.T, serverURL string) sites.Site {
	t.Helper()
	u, err := url.Parse(serverURL)
	if err != nil {
		t.Fatal(err)
	}
	s := govtool.Site()
	s.Name, s.Scheme, s.Host = archiveSiteName, u.Scheme, u.Host
	s.FetchEnabled, s.Local, s.RateInterval = true, true, time.Millisecond
	s.RequireRobotsTxt = false
	return s
}

// chromePath finds a local Chrome. Without one the browser e2e tests
// (Site B, web UI) are skipped locally, but fail in CI, so they can never
// be skipped there silently (the runner has Chrome preinstalled).
func chromePath(t *testing.T) string {
	t.Helper()
	var candidates []string
	if runtime.GOOS == "darwin" {
		candidates = append(candidates, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "headless-shell"} {
		if p, err := exec.LookPath(name); err == nil {
			candidates = append(candidates, p)
		}
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			t.Logf("browser: %s", p)
			return p
		}
	}
	if os.Getenv("CI") != "" {
		t.Fatal("no Chrome or Chromium found; the browser end-to-end tests must run in CI")
	}
	t.Skip("no Chrome or Chromium found; skipping the browser end-to-end tests")
	return ""
}

// newBrowserHandler is the browser worker's task handler, as cmd/worker
// builds it with BROWSER_WORKER=true: the same policy-checked HTTP fetcher
// (robots.txt, shared rate limit, site-wide stop) under a headless Chrome
// with concurrency tabs, whose rendered pages the site-wide stop checks.
func newBrowserHandler(t *testing.T, st *store.Store, rdb *redis.Client, registry *sites.Registry, opts options,
	logger *slog.Logger) *worker.Handler {
	t.Helper()
	fetcher, stops := newPageFetcher(t, st, rdb, opts, logger)
	bopts := browser.Options{HTTP: fetcher, ExecPath: chromePath(t), MaxTabs: opts.concurrency,
		RenderTimeout: 20 * time.Second, MaxBytes: 5 << 20}
	if stops != nil {
		bopts.Rendered = stops
	}
	bf, err := browser.New(bopts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bf.Close) // after the worker servers have shut down
	return worker.NewHandler(st, registry, fetch.Methods{sites.FetchBrowser: bf}, logger)
}

// TestGovToolPracticeRun crawls a synthetic budget-proposal archive with the
// GovTool definition (local origin) through the dispatcher, the
// browser queue and two browser workers, with the robots.txt checker, the
// shared limiter and the site-wide stop: 150 proposals, found through the
// rendered list page, each rendered, expanded and stored as a valid
// document. Every page's content is absent from the HTML as served (kept as
// initial_body) and present in the rendered DOM (body). The plain-HTTP
// worker receives no task. SYNTHETIC documents only: this says nothing
// about the real site.
func TestGovToolPracticeRun(t *testing.T) {
	const proposals = 150
	p := newPipeline(t, options{workers: 1, dispatch: true, archive: proposals, browserWorkers: 2})
	seed := p.archive.URL + "/budget_discussion"

	crawlID, _, site, opts, err := submit.Crawl(bgctx, p.store, p.registry, []string{seed}, submit.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	if site.Name != archiveSiteName || opts != (store.CrawlOptions{Mode: store.ModeFull, MaxPages: 250, MaxDepth: 1}) {
		t.Fatalf("crawl recorded for %s with %+v", site.Name, opts)
	}
	start := time.Now()
	p.waitForCrawlWithin(crawlID, 4*time.Minute)
	t.Logf("crawl of %d proposals took %s", proposals, time.Since(start).Round(time.Millisecond))

	if n := p.count(`SELECT count(*) FROM crawl_urls WHERE crawl_id = $1 AND state = 'done'`, crawlID); n != 1+proposals {
		t.Errorf("%d crawl URLs done, want %d", n, 1+proposals)
	}
	if n := p.count(`SELECT count(*) FROM crawl_urls WHERE crawl_id = $1 AND state <> 'done'`, crawlID); n != 0 {
		t.Errorf("%d crawl URLs not done", n)
	}
	// One complete document per proposal, none for the list page.
	if n := p.count(`SELECT count(*) FROM document_versions`); n != proposals {
		t.Errorf("versions = %d, want %d", n, proposals)
	}
	if n := p.count(`SELECT count(DISTINCT (fields->>'proposal_id')::int) FROM document_versions
		WHERE fields->>'complete' = 'true' AND fields->>'proposer' LIKE 'synthetic_proposer_%'
		AND fields->>'category' <> '' AND jsonb_array_length(blocks) >= 14`); n != proposals {
		t.Errorf("%d complete proposal documents with the expected fields and blocks, want %d", n, proposals)
	}
	if n := p.count(`SELECT count(*) FROM document_versions WHERE blocks::text LIKE '%Synthetic Builders%'
		OR blocks::text LIKE '%synthetic_handle%' OR blocks::text LIKE '%synthetic_commenter%'
		OR blocks::text LIKE '%Read more%'`); n != 0 {
		t.Errorf("%d documents contain contact details, comments or buttons", n)
	}

	// The browser was needed: every stored page as served is the empty
	// shell, and the rendered DOM it was extracted from holds the proposal.
	if n := p.count(`SELECT count(*) FROM fetches WHERE initial_body IS NOT NULL`); n != 1+proposals {
		t.Errorf("%d fetches keep the initial HTML, want %d", n, 1+proposals)
	}
	if n := p.count(`SELECT count(*) FROM fetches f JOIN pages pg ON pg.id = f.page_id
		WHERE pg.url LIKE '%/budget_discussion/%'
		AND position('Synthetic budget proposal' in convert_from(f.initial_body, 'UTF8')) = 0
		AND position('title-content' in convert_from(f.initial_body, 'UTF8')) = 0
		AND position('Synthetic budget proposal' in convert_from(f.body, 'UTF8')) > 0
		AND position('exists only after JavaScript runs' in convert_from(f.body, 'UTF8')) > 0`); n != proposals {
		t.Errorf("%d proposal fetches with the content only in the rendered DOM, want %d", n, proposals)
	}

	// Routing: browser tasks went to the browser workers only.
	for i, c := range p.processed {
		if n := c.Load(); n != 0 {
			t.Errorf("plain-HTTP worker %d ran %d tasks, want none", i, n)
		}
	}
	ran := int64(0)
	for _, c := range p.browserProcessed {
		ran += c.Load()
	}
	if ran < 1+proposals {
		t.Errorf("browser workers ran %d tasks, want at least %d", ran, 1+proposals)
	}

	// Requests: each page and each JSON file once, robots.txt once, the
	// script once per rendered page (no browser cache, D-59), nothing else.
	hits, uas := p.archive.snapshot()
	for uri, n := range hits {
		switch {
		case uri == "/assets/app.js":
			if n != 1+proposals {
				t.Errorf("%s requested %d times, want once per page (%d)", uri, n, 1+proposals)
			}
		case uri == "/robots.txt", uri == "/budget_discussion", uri == "/budget-proposals-2025/list.json",
			strings.HasPrefix(uri, "/budget_discussion/"), strings.HasPrefix(uri, "/budget-proposals-2025/"):
			if n != 1 {
				t.Errorf("%s requested %d times, want 1", uri, n)
			}
		default:
			t.Errorf("out-of-scope request %s (%d)", uri, n)
		}
	}
	if want := 1 + 1 + 1 + 2*proposals + 1; len(hits) != want {
		t.Errorf("%d distinct request URIs, want %d", len(hits), want)
	}
	if len(uas) != 1 {
		t.Errorf("User-Agents = %v, want the crawler's only", uas)
	}
}
