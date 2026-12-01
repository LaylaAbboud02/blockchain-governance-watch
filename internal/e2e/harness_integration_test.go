//go:build integration

package e2e

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/dispatcher"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/failsim"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/links"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ratelimit"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/robots"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bitcointalk"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/forkcast"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sitestop"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/testenv"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/worker"
)

func TestMain(m *testing.M) {
	if os.Getenv(helperWorkerEnv) != "" {
		// A worker process started by a test (failure_integration_test.go):
		// the parent test holds the database lock and owns the data.
		os.Exit(m.Run())
	}
	os.Exit(testenv.RunSerialized(m))
}

// testSiteName is the local site the tests crawl. It uses the real BIPs adapter.
const testSiteName = "bips-test"

// reply is one scripted response of the fixture server.
type reply struct {
	status     int
	retryAfter string
	header     http.Header // extra response headers
	body       string      // replaces the default body when set
}

// fixtureServer is a local httptest server serving BIP pages by path, with
// optional scripted failures before a page is served. It is wrapped in the
// local test server's failure injection (internal/failsim), so a page URL
// with failure parameters ("/1/?fail=503&times=1") fails on demand; every
// request is recorded, failed or not.
type fixtureServer struct {
	*httptest.Server
	delay time.Duration

	mu        sync.Mutex
	pages     map[string][]byte
	script    map[string][]reply
	redirects map[string]string
	hits      map[string][]time.Time
	headers   map[string][]http.Header
	uas       map[string]bool
	// validators per path: sent with the page; a matching conditional
	// request gets 304 (If-None-Match when the page has an ETag, otherwise
	// If-Modified-Since).
	validators map[string]validator
}

type validator struct{ etag, lastModified string }

func newFixtureServer(t *testing.T) *fixtureServer {
	t.Helper()
	f := &fixtureServer{pages: map[string][]byte{}, script: map[string][]reply{}, redirects: map[string]string{},
		hits: map[string][]time.Time{}, headers: map[string][]http.Header{}, uas: map[string]bool{},
		validators: map[string]validator{}}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	failures := failsim.New(http.HandlerFunc(f.serve), logger)
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		failures.ServeHTTP(w, r)
	}))
	t.Cleanup(f.Close)
	return f
}

// record notes a request by path, before any failure is injected.
func (f *fixtureServer) record(r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hits[r.URL.Path] = append(f.hits[r.URL.Path], time.Now())
	f.headers[r.URL.Path] = append(f.headers[r.URL.Path], r.Header.Clone())
	f.uas[r.UserAgent()] = true
}

func (f *fixtureServer) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	v, hasValidators := f.validators[r.URL.Path]
	var next *reply
	if s := f.script[r.URL.Path]; len(s) > 0 {
		next, f.script[r.URL.Path] = &s[0], s[1:]
	}
	body, ok := f.pages[r.URL.Path]
	redirect := f.redirects[r.URL.Path]
	delay := f.delay
	f.mu.Unlock()

	time.Sleep(delay)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	switch {
	case redirect != "":
		http.Redirect(w, r, redirect, http.StatusFound)
	case next != nil:
		if next.retryAfter != "" {
			w.Header().Set("Retry-After", next.retryAfter)
		}
		for k, v := range next.header {
			w.Header()[k] = v
		}
		w.WriteHeader(next.status)
		switch {
		case next.status == http.StatusNotModified:
		case next.body != "":
			_, _ = w.Write([]byte(next.body))
		default:
			_, _ = w.Write([]byte("<p>scripted failure</p>"))
		}
	case ok && hasValidators:
		if v.etag != "" {
			w.Header().Set("ETag", v.etag)
		}
		if v.lastModified != "" {
			w.Header().Set("Last-Modified", v.lastModified)
		}
		if (v.etag != "" && r.Header.Get("If-None-Match") == v.etag) ||
			(v.etag == "" && v.lastModified != "" && r.Header.Get("If-Modified-Since") == v.lastModified) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write(body)
	case ok:
		_, _ = w.Write(body)
	default:
		http.NotFound(w, r)
	}
}

// setValidated serves a page with an ETag and/or Last-Modified.
func (f *fixtureServer) setValidated(path string, body []byte, etag, lastModified string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pages[path] = body
	f.validators[path] = validator{etag: etag, lastModified: lastModified}
}

// requestHeaders returns the headers of every request for path, in order.
func (f *fixtureServer) requestHeaders(path string) []http.Header {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]http.Header(nil), f.headers[path]...)
}

func (f *fixtureServer) setRedirect(path, target string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.redirects[path] = target
}

// allHits returns the times of every request the server received, sorted.
func (f *fixtureServer) allHits() []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	var all []time.Time
	for _, ts := range f.hits {
		all = append(all, ts...)
	}
	slices.SortFunc(all, func(a, b time.Time) int { return a.Compare(b) })
	return all
}

func (f *fixtureServer) setPage(path string, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pages[path] = body
}

func (f *fixtureServer) setScript(path string, replies ...reply) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.script[path] = replies
}

func (f *fixtureServer) hitTimes(path string) []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]time.Time(nil), f.hits[path]...)
}

func (f *fixtureServer) hitCount(path string) int { return len(f.hitTimes(path)) }

func (f *fixtureServer) url(path string) string { return f.URL + path }

// bipPage builds a small page in bips.dev's structure for BIP n.
func bipPage(n int, text string) []byte {
	return fmt.Appendf(nil, `<html><head><title>BIP %[1]d: Generated %[1]d</title></head><body><div><article>
<pre><code>  BIP: %[1]d
  Title: Generated %[1]d
  Authors: Test Author &lt;author@example.org&gt;
  Status: Draft
  Type: Informational
</code></pre>
<h2>Abstract</h2>
<p>%[2]s</p>
</article></div></body></html>`, n, text)
}

type options struct {
	workers     int
	concurrency int
	maxRetry    int
	staleAfter  time.Duration
	dispatch    bool // run the dispatcher loop in the background
	paged       bool // also register the paginated test site (pagedSiteName)
	practice    bool // also register Site A's practice copy (practiceSiteName)
	// forum also registers Site C's practice copy (forumSiteName) on a
	// local synthetic forum with these topics, 40 per listing page.
	forum int
	// rate is the local test site's request interval (default 1ms).
	rate time.Duration
	// robotsUnavailableTTL is how long an unavailable robots.txt is cached
	// (default 200ms).
	robotsUnavailableTTL time.Duration
	// noStop runs without the site-wide stop (D-51), for the tests of the
	// retry machinery itself (D-37, D-39), which the stop would cut short.
	noStop bool
	// fetchTimeout is FETCH_TIMEOUT (default 5s).
	fetchTimeout time.Duration
	// retryBase and retryMax are the workers' retry policy (default 20ms
	// doubling to at most 200ms).
	retryBase, retryMax time.Duration
	// local marks the test site Local, like the demo fixture site: the only
	// kind of site an admin retry accepts (D-58).
	local bool
	// slowFirstAuthorize delays the first site-stop authorization by this
	// long, after its rate-limit slot: a stand-in for a cold or stalled
	// PostgreSQL/Redis call between the slot and the request (R-10).
	slowFirstAuthorize time.Duration
	// archive also registers Site B's practice copy (archiveSiteName) on a
	// local synthetic budget-proposal archive with this many proposals, and
	// starts browserWorkers browser workers (default 1) on the browser queue.
	archive        int
	browserWorkers int
	// forkcast also registers Site B's practice copy (forkcastSiteName) on a
	// local synthetic Forkcast archive (forkcastArchive), pilot-only like the
	// production definition, and starts browser workers as for archive.
	forkcast *forkcast.SyntheticArchive
	// forkcastFail answers these paths of the Forkcast practice copy with
	// these status codes instead of the archive's response.
	forkcastFail map[string]int
	// pilot marks the default test site and the forum pilot-only (D-77):
	// every request needs a pilot stage set in Redis by the test.
	pilot bool
}

// withDefaults fills in the options a test did not set.
func (o options) withDefaults() options {
	if o.concurrency == 0 {
		o.concurrency = 2
	}
	if o.staleAfter == 0 {
		o.staleAfter = time.Hour // reconciliation only where a test asks for it
	}
	if o.rate == 0 {
		o.rate = time.Millisecond
	}
	if o.robotsUnavailableTTL == 0 {
		o.robotsUnavailableTTL = 200 * time.Millisecond
	}
	if o.fetchTimeout == 0 {
		o.fetchTimeout = 5 * time.Second
	}
	if o.retryBase == 0 {
		o.retryBase = 20 * time.Millisecond
	}
	if o.retryMax == 0 {
		o.retryMax = 200 * time.Millisecond
	}
	return o
}

// pipeline is the system under test: PostgreSQL, Redis, Asynq worker servers
// running the real handler, the real fetcher, and the dispatcher.
type pipeline struct {
	t         *testing.T
	pool      *pgxpool.Pool
	store     *store.Store
	redis     asynq.RedisClientOpt
	inspector *asynq.Inspector
	client    *asynq.Client
	fixtures  *fixtureServer
	paged     *fixtureServer // the paginated test site, when options.paged
	practice  *fixtureServer // Site A's practice copy, when options.practice
	forum     *forumServer   // Site C's practice copy, when options.forum > 0
	archive   *archiveServer // GovTool's practice copy, when options.archive > 0
	calls     *archiveServer // Site B's (Forkcast) practice copy, when options.forkcast is set
	registry  *sites.Registry
	rdb       *redis.Client
	stops     *sitestop.Stops // nil with options.noStop
	handler   *worker.Handler
	disp      *dispatcher.Dispatcher
	opts      options

	processed []*atomic.Int64 // tasks run per worker server
	servers   []*asynq.Server
	// browserProcessed counts the tasks run by browser workers.
	browserProcessed []*atomic.Int64
}

func newPipeline(t *testing.T, opts options) *pipeline {
	t.Helper()
	opts = opts.withDefaults()
	p := &pipeline{t: t, opts: opts}
	p.pool = testenv.ResetDatabase(t)
	p.store = store.New(p.pool)
	p.redis = testenv.ResetRedis(t)
	p.inspector = asynq.NewInspector(p.redis)
	p.client = asynq.NewClient(p.redis)
	t.Cleanup(func() { _ = p.inspector.Close(); _ = p.client.Close() })
	p.fixtures = newFixtureServer(t)

	// The real bips.dev definition (fetching disabled) is registered too.
	test := localSite(t, p.fixtures.URL, opts.rate)
	test.Local = opts.local
	test.PilotOnly = opts.pilot
	list := []sites.Site{bips.Site(), test}
	var err error
	if opts.paged {
		p.paged = newFixtureServer(t)
		list = append(list, pagedSite(t, p.paged.URL))
	}
	if opts.practice {
		p.practice = newFixtureServer(t)
		list = append(list, practiceSite(t, p.practice.URL))
	}
	if opts.forum > 0 {
		p.forum = newForumServer(t, bitcointalk.SyntheticForum{Topics: opts.forum, PerPage: 40})
		fs := forumSite(t, p.forum.URL)
		fs.PilotOnly = opts.pilot
		list = append(list, fs)
	}
	if opts.archive > 0 {
		p.archive = newArchiveServer(t, opts.archive)
		list = append(list, archiveSite(t, p.archive.URL))
	}
	if opts.forkcast != nil {
		h := opts.forkcast.Handler()
		if len(opts.forkcastFail) > 0 {
			inner := h
			h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if code, ok := opts.forkcastFail[r.URL.Path]; ok {
					http.Error(w, http.StatusText(code), code)
					return
				}
				inner.ServeHTTP(w, r)
			})
		}
		p.calls = newCountingArchive(t, h)
		list = append(list, forkcastSite(t, p.calls.URL))
	}
	if p.registry, err = sites.NewRegistry(list...); err != nil {
		t.Fatal(err)
	}
	rdb := redis.NewClient(&redis.Options{Addr: p.redis.Addr, DB: p.redis.DB})
	t.Cleanup(func() { _ = rdb.Close() })
	p.rdb = rdb
	logger := testLogger()
	p.handler, p.stops = newHandler(t, p.store, rdb, p.registry, opts, logger)

	if p.disp, err = dispatcher.New(p.store, p.redis, dispatcher.Options{
		Interval: 50 * time.Millisecond, StaleAfter: opts.staleAfter, Batch: 100,
		MaxRetry: opts.maxRetry, TaskTimeouts: queue.NewTaskTimeouts(30*time.Second, 30*time.Second),
		Registry: p.registry,
	}, logger); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.disp.Close() })

	for range opts.workers {
		p.startWorker(p.handler)
	}
	if opts.archive > 0 || opts.forkcast != nil {
		bh := newBrowserHandler(t, p.store, rdb, p.registry, opts, logger)
		for range max(opts.browserWorkers, 1) {
			p.startWorkerOn(bh, queue.BrowserName)
		}
	}
	if opts.dispatch {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); _ = p.disp.Run(ctx) }()
		t.Cleanup(func() { cancel(); <-done })
	}
	return p
}

// localSite is the local test site at serverURL. It behaves like bips.dev
// (same adapter, link rules and listing home page) but has no default
// limits (seed URLs only unless a test sets them).
func localSite(t testing.TB, serverURL string, rate time.Duration) sites.Site {
	t.Helper()
	u, err := url.Parse(serverURL)
	if err != nil {
		t.Fatal(err)
	}
	return sites.Site{
		Name: testSiteName, Scheme: u.Scheme, Host: u.Host,
		Method: sites.FetchHTTP, FetchEnabled: true,
		Extract: bips.Extract, IsListing: bips.IsListing, Links: bips.Links,
		RateInterval: rate,
	}
}

func testLogger() *slog.Logger {
	if testing.Verbose() {
		return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// newHandler builds the worker's task handler with the production
// politeness setup: a shared Redis rate limiter, a robots.txt checker (with
// its own, ungated fetcher) as the page gate, and the site-wide stop unless
// opts.noStop. The stop is nil with opts.noStop.
func newHandler(t testing.TB, st *store.Store, rdb *redis.Client, registry *sites.Registry, opts options,
	logger *slog.Logger) (*worker.Handler, *sitestop.Stops) {
	t.Helper()
	fetcher, stops := newPageFetcher(t, st, rdb, opts, logger)
	return worker.NewHandler(st, registry, fetcher, logger), stops
}

// newPageFetcher is the worker's policy-checked HTTP fetcher (see newHandler).
func newPageFetcher(t testing.TB, st *store.Store, rdb *redis.Client, opts options,
	logger *slog.Logger) (*fetch.Fetcher, *sitestop.Stops) {
	t.Helper()
	fopts := fetch.Options{Timeout: opts.fetchTimeout, MaxBytes: 5 << 20, Contact: "e2e@example.org",
		Limiter: ratelimit.New(rdb, 10*time.Second)}
	var stops *sitestop.Stops
	if opts.noStop {
		// Test sites are not marked Local, so they need a stopper: one that never stops.
		fopts.Stopper = neverStop{}
	} else {
		stops = sitestop.New(st, rdb, logger)
		fopts.Stopper = stops
	}
	if opts.slowFirstAuthorize > 0 {
		fopts.Stopper = &slowFirstAuthorize{Stopper: fopts.Stopper, delay: opts.slowFirstAuthorize}
	}
	robotsFetcher, err := fetch.New(fopts)
	if err != nil {
		t.Fatal(err)
	}
	fopts.Gate = robots.NewChecker(rdb, robotsFetcher, robots.Options{
		UnavailableTTL: opts.robotsUnavailableTTL, Poll: 20 * time.Millisecond})
	fetcher, err := fetch.New(fopts)
	if err != nil {
		t.Fatal(err)
	}
	return fetcher, stops
}

// serverOptions is the production worker server configuration, except for
// the test's retry delays and millisecond polling.
func serverOptions(opts options) worker.ServerOptions {
	return worker.ServerOptions{
		Concurrency:     opts.concurrency,
		Retry:           queue.RetryPolicy{Base: opts.retryBase, Max: opts.retryMax},
		PollInterval:    20 * time.Millisecond,
		ShutdownTimeout: 2 * time.Second,
	}
}

// startWorker starts one Asynq worker server (a stand-in for one worker
// container) running h with the production server configuration, except
// for millisecond retry delays and polling.
func (p *pipeline) startWorker(h asynq.Handler) *asynq.Server {
	p.t.Helper()
	return p.startWorkerOn(h, queue.Name)
}

// startWorkerOn starts a worker server on the given crawl queue: a
// plain-HTTP worker (queue.Name) or a browser worker (queue.BrowserName).
func (p *pipeline) startWorkerOn(h asynq.Handler, queueName string) *asynq.Server {
	p.t.Helper()
	counter := &atomic.Int64{}
	if queueName == queue.BrowserName {
		p.browserProcessed = append(p.browserProcessed, counter)
	} else {
		p.processed = append(p.processed, counter)
	}
	counting := asynq.HandlerFunc(func(ctx context.Context, t *asynq.Task) error {
		counter.Add(1)
		return h.ProcessTask(ctx, t)
	})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	so := serverOptions(p.opts)
	so.Queue = queueName
	srv, _ := worker.NewServer(p.redis, p.handler, so, logger)
	mux := asynq.NewServeMux()
	mux.Handle(queue.TypeCrawlURL, counting)
	if err := srv.Start(mux); err != nil {
		p.t.Fatalf("starting worker server: %v", err)
	}
	p.servers = append(p.servers, srv)
	p.t.Cleanup(srv.Shutdown)
	return srv
}

// slowFirstAuthorize delays the first Authorize call (options.slowFirstAuthorize).
type slowFirstAuthorize struct {
	fetch.Stopper
	delay time.Duration
	once  sync.Once
}

func (s *slowFirstAuthorize) Authorize(ctx context.Context, site sites.Site) error {
	s.once.Do(func() { time.Sleep(s.delay) })
	return s.Stopper.Authorize(ctx, site)
}

// neverStop is a fetch.Stopper that never stops a site (options.noStop).
type neverStop struct{}

func (neverStop) Authorize(context.Context, sites.Site) error { return nil }

func (neverStop) Observe(context.Context, sites.Site, fetch.Ticket, fetch.Response) error {
	return nil
}

func (p *pipeline) runOnce() dispatcher.Stats {
	p.t.Helper()
	stats, err := p.disp.RunOnce(context.Background())
	if err != nil {
		p.t.Fatalf("dispatcher round: %v", err)
	}
	return stats
}

func (p *pipeline) count(query string, args ...any) int {
	p.t.Helper()
	var n int
	if err := p.pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		p.t.Fatalf("count %q: %v", query, err)
	}
	return n
}

func (p *pipeline) crawlURL(id int64) store.CrawlURL {
	p.t.Helper()
	cu, err := p.store.GetCrawlURL(context.Background(), id)
	if err != nil {
		p.t.Fatal(err)
	}
	return cu
}

// ageQueued makes every queued row look stale to the dispatcher.
func (p *pipeline) ageQueued() {
	p.t.Helper()
	if _, err := p.pool.Exec(context.Background(),
		`UPDATE crawl_urls SET enqueued_at = now() - interval '1 day' WHERE state = 'queued'`); err != nil {
		p.t.Fatal(err)
	}
}

func (p *pipeline) taskInfo(id int64) (*asynq.TaskInfo, error) {
	return p.inspector.GetTaskInfo(queue.Name, queue.TaskID(id))
}

func (p *pipeline) waitForCrawl(crawlID int64) store.CrawlSummary {
	p.t.Helper()
	var sum store.CrawlSummary
	waitFor(p.t, 20*time.Second, fmt.Sprintf("crawl %d to finish", crawlID), func() bool {
		var err error
		sum, err = p.store.GetCrawlSummary(context.Background(), crawlID)
		return err == nil && sum.Status == "finished"
	})
	return sum
}

func (p *pipeline) waitForTaskState(id int64, state asynq.TaskState) *asynq.TaskInfo {
	p.t.Helper()
	var info *asynq.TaskInfo
	waitFor(p.t, 10*time.Second, fmt.Sprintf("task %s to be %s", queue.TaskID(id), state), func() bool {
		var err error
		info, err = p.taskInfo(id)
		return err == nil && info.State == state
	})
	return info
}

const (
	// pagedSiteName is a paginated test site: /list/<n>/ listing pages link
	// to the next listing page (pagination, same depth) and to BIP-style
	// item pages (one level deeper).
	pagedSiteName = "paged-test"
	// practiceSiteName is Site A's practice copy (practiceSite).
	practiceSiteName = "bips-practice"
)

// practiceSite is the production bips.dev definition, unchanged except for
// its origin (a local server), the Local flag and enabled fetching: same
// adapter, link rules, listing home page, limits and 1 request/s rate.
func practiceSite(t *testing.T, serverURL string) sites.Site {
	t.Helper()
	u, err := url.Parse(serverURL)
	if err != nil {
		t.Fatal(err)
	}
	s := bips.Site()
	s.Name, s.Scheme, s.Host = practiceSiteName, u.Scheme, u.Host
	s.FetchEnabled, s.Local = true, true
	return s
}

func pagedSite(t *testing.T, serverURL string) sites.Site {
	t.Helper()
	u, err := url.Parse(serverURL)
	if err != nil {
		t.Fatal(err)
	}
	isList := func(pageURL string) bool {
		pu, err := url.Parse(pageURL)
		return err == nil && strings.HasPrefix(pu.Path, "/list/")
	}
	return sites.Site{
		Name: pagedSiteName, Scheme: u.Scheme, Host: u.Host,
		Method: sites.FetchHTTP, FetchEnabled: true, Extract: bips.Extract,
		IsListing: isList, RateInterval: time.Millisecond,
		Links: func(pageURL, baseURL string, body []byte) ([]sites.Link, error) {
			doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
			if err != nil {
				return nil, err
			}
			base, _ := url.Parse(baseURL)
			var out []sites.Link
			for _, l := range links.Extract(doc.Find("body"), base, pageURL) {
				link := sites.Link{URL: l.URL, Text: l.Text, Internal: strings.HasPrefix(l.URL, serverURL+"/")}
				switch {
				case link.Internal && isList(l.URL):
					link.Follow = sites.FollowSameDepth
				case link.Internal:
					link.Follow = sites.Follow
				}
				out = append(out, link)
			}
			return out, nil
		},
	}
}

// listPage is a listing page with a "next" link (unless last) and item links.
func listPage(next string, items ...int) []byte {
	var b strings.Builder
	b.WriteString("<html><body><ul>")
	for _, n := range items {
		fmt.Fprintf(&b, `<li><a href="/%d/">Item %d</a></li>`, n, n)
	}
	b.WriteString("</ul>")
	if next != "" {
		fmt.Fprintf(&b, `<a href="%s">Next page</a>`, next)
	}
	b.WriteString("</body></html>")
	return []byte(b.String())
}

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", timeout, what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
