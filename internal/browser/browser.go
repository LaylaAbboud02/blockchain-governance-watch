// Package browser is the headless-browser fetcher for sites whose content is
// rendered by JavaScript (sites.FetchBrowser, T2-2). It drives Chrome with
// chromedp.
//
// The browser has no network of its own. Chrome is started with every
// connection sent to a proxy that cannot be resolved and with every host name
// unresolvable, so nothing it tries to send on its own leaves the machine.
// Every request of the page's tab is paused (CDP Fetch domain) and answered
// from Go:
//
//   - the page itself is fetched first with the policy-checked HTTP fetcher
//     (fetch.Fetcher.FetchForBrowser) and handed to the browser from memory;
//   - scripts and data requests (GET only) on the site's own origin are
//     fetched the same way (FetchResourceForBrowser), one request each, so
//     every request passes the same checks as a plain-HTTP fetch: origin and
//     live-fetch gate, the site's resource scope (never its page scope),
//     crawler contact and User-Agent, robots.txt, the shared rate limit (and
//     a pilot-only site's request budget), the site-wide stop, same-site
//     redirects, the timeout and the size limit. A same-origin script or
//     data request outside the resource scope ends the render with an error
//     instead of being dropped, so a page is never stored without a
//     resource it needed;
//   - everything else is failed without a request: other origins, other
//     methods, images, fonts, stylesheets, media, frames, navigations away
//     from the page, and requests beyond the page's request limit.
//
// The rendered DOM is read once Site.RenderWait matches (then, with
// Site.RenderSettle, once no request has been in flight for that long, and
// after the RenderClick buttons were clicked), and checked for a bot
// challenge (Options.Rendered) before it is used: a challenge that
// JavaScript put into the page stops the site like one in a response. A
// page that never becomes ready is checked too, before the render gives up,
// so a challenge that replaced the content is not mistaken for a timeout.
//
// Real sites are refused before any network access unless the Fetcher is
// built with AllowRealSites and a RenderedObserver (D-60); the browser
// worker (cmd/worker) allows them only with BROWSER_REAL_SITES=true, which
// the browser-worker container never sets (D-85).
package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/http"
	neturl "net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	pagefetch "github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/urlnorm"
)

// Defaults for Options.
const (
	DefaultMaxTabs       = 1
	DefaultRenderTimeout = 60 * time.Second
	DefaultMaxRequests   = 50
)

// Options configure a Fetcher. HTTP and MaxBytes are required.
type Options struct {
	// HTTP is the policy-checked fetcher every request goes through.
	HTTP *pagefetch.Fetcher
	// ExecPath is the Chrome or Chromium binary; empty means chromedp's
	// search of the usual install locations.
	ExecPath string
	// MaxTabs bounds the pages rendered at once by this Fetcher (D-8).
	MaxTabs int
	// RenderTimeout bounds one render, from opening the tab to reading the
	// DOM, including the rate-limit waits of the page's own requests. The
	// page itself is fetched before, under the HTTP fetcher's timeout.
	RenderTimeout time.Duration
	// MaxRequests bounds the requests one page may make besides itself,
	// for sites without their own Site.RenderMaxRequests.
	MaxRequests int
	// MaxBytes bounds the rendered HTML.
	MaxBytes int64
	// Rendered checks every rendered page before it is used (sitestop.Stops).
	// Required for real sites; optional for local test sites.
	Rendered RenderedObserver
	// AllowRealSites lets sites that are not Local be rendered, given
	// Rendered. False refuses them before any network access (D-60).
	AllowRealSites bool
}

// RenderedObserver applies the site-wide stop rules to a rendered page
// (implemented by sitestop.Stops). An error that wraps fetch.ErrSiteStopped
// means the page stopped the site.
type RenderedObserver interface {
	ObserveRendered(ctx context.Context, site sites.Site, pageURL string, html []byte) error
}

// observeTimeout bounds checking a rendered page. Like the HTTP fetcher's
// stop reporting, it is detached from the caller's cancellation, so a
// challenge is recorded even during shutdown.
const observeTimeout = 10 * time.Second

// Fetcher renders pages of browser sites. It is safe for concurrent use. It
// starts one Chrome process on first use (and again if it has died); Close
// stops it.
type Fetcher struct {
	http          *pagefetch.Fetcher
	allocOpts     []chromedp.ExecAllocatorOption
	tabs          chan struct{}
	renderTimeout time.Duration
	maxRequests   int
	maxBytes      int64
	rendered      RenderedObserver
	allowReal     bool
	cache         *scriptCache // content-hashed scripts of the current crawl (D-84)

	mu      sync.Mutex
	closed  bool
	browser context.Context // the browser's chromedp context; nil until started
	stop    func()          // stops the browser and waits for it to exit
}

// noNetwork are the Chrome flags that take its network away. Requests the
// Fetch domain answers never reach the network stack; anything else (a
// WebSocket, a popup's or an out-of-process frame's requests, background
// services) goes to a proxy whose name cannot be resolved, loopback included.
var noNetwork = []chromedp.ExecAllocatorOption{
	chromedp.ProxyServer("http://no-network.invalid:9"),
	chromedp.Flag("proxy-bypass-list", "<-loopback>"),
	chromedp.Flag("host-resolver-rules", "MAP * ~NOTFOUND"),
	// Popups open targets this Fetcher does not intercept; block them.
	chromedp.Flag("disable-popup-blocking", false),
}

// New returns a Fetcher. The browser is started on first use.
func New(opts Options) (*Fetcher, error) {
	if opts.HTTP == nil {
		return nil, errors.New("browser: HTTP fetcher is required")
	}
	if opts.MaxBytes <= 0 {
		return nil, errors.New("browser: MaxBytes must be positive")
	}
	if opts.MaxTabs < 0 || opts.RenderTimeout < 0 || opts.MaxRequests < 0 {
		return nil, errors.New("browser: negative option")
	}
	if opts.MaxTabs == 0 {
		opts.MaxTabs = DefaultMaxTabs
	}
	if opts.RenderTimeout == 0 {
		opts.RenderTimeout = DefaultRenderTimeout
	}
	if opts.MaxRequests == 0 {
		opts.MaxRequests = DefaultMaxRequests
	}
	alloc := append(chromedp.DefaultExecAllocatorOptions[:], noNetwork...)
	// The crawler's own User-Agent, also inside the page (COMP-3, COMP-5).
	alloc = append(alloc, chromedp.UserAgent(opts.HTTP.UserAgent()))
	if opts.ExecPath != "" {
		alloc = append(alloc, chromedp.ExecPath(opts.ExecPath))
	}
	return &Fetcher{
		http:          opts.HTTP,
		allocOpts:     alloc,
		tabs:          make(chan struct{}, opts.MaxTabs),
		renderTimeout: opts.RenderTimeout,
		maxRequests:   opts.MaxRequests,
		maxBytes:      opts.MaxBytes,
		rendered:      opts.Rendered,
		allowReal:     opts.AllowRealSites,
		cache:         newScriptCache(),
	}, nil
}

// ErrClosed means the Fetcher was closed.
var ErrClosed = errors.New("browser fetcher closed")

// ErrRealSite means a site that is not local was to be rendered by a Fetcher
// that does not allow real sites, or has no RenderedObserver (D-60).
var ErrRealSite = errors.New("the browser fetcher renders local test sites only")

// ErrRenderTimeoutTooShort means the Fetcher's render timeout is below the
// site's Site.RenderTimeout: the render could not finish its rate-limited
// requests, so nothing is sent.
var ErrRenderTimeoutTooShort = errors.New("render timeout too short for the site")

// browserContext returns the running browser, starting it if needed.
func (f *Fetcher) browserContext() (context.Context, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil, ErrClosed
	}
	if f.browser != nil && f.browser.Err() == nil {
		return f.browser, nil
	}
	if f.stop != nil {
		f.stop() // the browser died; clean up before starting a new one
	}
	// The browser lives as long as this context, independent of any caller.
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), f.allocOpts...)
	bctx, cancelBrowser := chromedp.NewContext(allocCtx)
	f.browser = bctx
	f.stop = func() { cancelBrowser(); cancelAlloc() }
	if err := chromedp.Do(bctx); err != nil { // starts Chrome
		f.stop()
		f.browser, f.stop = nil, nil
		return nil, fmt.Errorf("starting the browser: %w", err)
	}
	return bctx, nil
}

// Close stops the browser and waits for its process to exit. Later fetches
// fail with ErrClosed.
func (f *Fetcher) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	if f.stop != nil {
		f.stop()
	}
	f.browser, f.stop = nil, nil
}

// process returns the running browser process, or nil (for tests).
func (f *Fetcher) process() *os.Process {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.browser == nil {
		return nil
	}
	return chromedp.FromContext(f.browser).Browser.Process()
}

// FetchWith implements fetch.PageFetcher for browser sites. The page is
// fetched with the HTTP fetcher first; any outcome but OK (a 304 to a
// conditional request, 404, 429, ...) is returned as it is, without rendering.
// An OK page is rendered and checked (Options.Rendered); its Result carries
// the rendered HTML as Body and the page as served as InitialBody.
func (f *Fetcher) FetchWith(ctx context.Context, site sites.Site, rawURL string, o pagefetch.FetchOptions) (*pagefetch.Result, error) {
	if site.Method != sites.FetchBrowser {
		return nil, &pagefetch.Error{Kind: pagefetch.KindRefused, URL: rawURL,
			Err: fmt.Errorf("site %q uses fetch method %q, not %q", site.Name, site.Method, sites.FetchBrowser)}
	}
	if !site.Local && (!f.allowReal || f.rendered == nil) {
		// Fail closed: a real site is rendered only by a Fetcher that allows
		// it and checks every rendered page for a challenge (D-60).
		return nil, &pagefetch.Error{Kind: pagefetch.KindRefused, URL: rawURL,
			Err: fmt.Errorf("%w: site %q", ErrRealSite, site.Name)}
	}
	if site.RenderTimeout > f.renderTimeout {
		return nil, &pagefetch.Error{Kind: pagefetch.KindRefused, URL: rawURL,
			Err: fmt.Errorf("%w: %s < %s (site %q); raise RENDER_TIMEOUT", ErrRenderTimeoutTooShort, f.renderTimeout, site.RenderTimeout, site.Name)}
	}
	f.mu.Lock()
	closed := f.closed
	f.mu.Unlock()
	if closed {
		return nil, &pagefetch.Error{Kind: pagefetch.KindRefused, URL: rawURL, Err: ErrClosed}
	}
	// Every request released for this page (the page, robots.txt, its live
	// scripts and data, redirects) is counted for its BrowserStats.
	// The stats travel with the result, or with the error when the page
	// fails, so a failed render is accounted for too (D-84).
	releases := &pagefetch.Releases{}
	ctx = pagefetch.WithReleases(ctx, releases)
	var stats pagefetch.BrowserStats
	withStats := func(err error) error {
		stats.Releases = releases.Count()
		var fe *pagefetch.Error
		if errors.As(err, &fe) {
			fe.Browser = &stats
		}
		return err
	}
	res, err := f.http.FetchForBrowser(ctx, site, rawURL, o)
	if err != nil {
		return nil, withStats(err)
	}
	if res.Outcome != pagefetch.OK {
		stats.Releases = releases.Count()
		res.Browser = &stats
		return res, nil
	}

	select {
	case f.tabs <- struct{}{}:
		defer func() { <-f.tabs }()
	case <-ctx.Done():
		return nil, withStats(&pagefetch.Error{Kind: pagefetch.KindCancelled, Retryable: true, URL: res.RequestedURL, Err: ctx.Err()})
	}
	html, stats, err := f.render(ctx, site, res, o.CrawlID)
	if err != nil {
		return nil, withStats(err)
	}
	if err := f.observe(ctx, site, res, html); err != nil {
		return nil, withStats(err)
	}
	out := *res
	out.InitialBody = res.Body
	out.Body = html
	stats.Releases = releases.Count()
	out.Browser = &stats
	return &out, nil
}

// observe checks a rendered page with the site-wide stop rules. A stop is a
// KindStopped error, and a failure to check a KindPolicy error: the page is
// not used either way (fail closed).
func (f *Fetcher) observe(parent context.Context, site sites.Site, page *pagefetch.Result, html []byte) error {
	if f.rendered == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), observeTimeout)
	defer cancel()
	err := f.rendered.ObserveRendered(ctx, site, page.FinalURL, html)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, pagefetch.ErrSiteStopped):
		return &pagefetch.Error{Kind: pagefetch.KindStopped, Retryable: true, URL: page.RequestedURL, Err: err}
	default:
		return &pagefetch.Error{Kind: pagefetch.KindPolicy, Retryable: true, URL: page.RequestedURL,
			Err: fmt.Errorf("checking the rendered page for a bot challenge: %w", err)}
	}
}

// Render errors.
var (
	errRenderTimeout = errors.New("page not rendered in time")
	errNotReady      = errors.New("page not ready in time")
	errRenderTooBig  = errors.New("rendered page too large")
	errNavigatedAway = errors.New("page left its URL while rendering")
)

// unreadyCheckReserve is the part of the render timeout kept for checking a
// page that never became ready (at most a quarter of the timeout).
const unreadyCheckReserve = 10 * time.Second

// readyReserve is how long before the render's deadline readiness must end,
// so a page that is not ready is still open to be checked for a challenge.
func (f *Fetcher) readyReserve() time.Duration {
	return min(unreadyCheckReserve, f.renderTimeout/4)
}

// render opens the page in a new tab of its own browser context (no
// cookies, storage or cache shared with other pages), answers its requests
// and returns the rendered HTML. Every request of the tab has finished, and
// the tab is closed, when it returns.
func (f *Fetcher) render(ctx context.Context, site sites.Site, page *pagefetch.Result, crawlID int64) ([]byte, pagefetch.BrowserStats, error) {
	html, h, err := f.renderPage(ctx, site, page, crawlID)
	var stats pagefetch.BrowserStats
	if h != nil {
		h.mu.Lock()
		stats = pagefetch.BrowserStats{Live: h.requests - h.hits, CacheHits: h.hits, Limit: h.maxRequests,
			Stored: h.stored, NotStorable: h.notStorable, ScriptCacheControl: h.scriptCC}
		h.mu.Unlock()
	}
	return html, stats, err
}

func (f *Fetcher) renderPage(ctx context.Context, site sites.Site, page *pagefetch.Result, crawlID int64) ([]byte, *handler, error) {
	bctx, err := f.browserContext()
	if err != nil {
		return nil, nil, &pagefetch.Error{Kind: pagefetch.KindNetwork, Retryable: !errors.Is(err, ErrClosed),
			URL: page.RequestedURL, Err: err}
	}
	tab, closeTab := chromedp.NewContext(bctx, chromedp.WithNewBrowserContext())

	// rctx ends the render: the caller's cancellation, the render timeout or
	// a request that must stop the page (abort). Ending it closes the tab,
	// which ends every chromedp action below.
	rctx, abort := context.WithCancelCause(ctx)
	rctx, cancelTimeout := context.WithTimeoutCause(rctx, f.renderTimeout, errRenderTimeout)
	stopTab := context.AfterFunc(rctx, closeTab)
	h := &handler{f: f, site: site, page: page, ctx: rctx, abort: abort, tab: tab,
		maxRequests: f.maxRequests, last: time.Now(), crawlID: crawlID}
	if site.RenderMaxRequests > 0 {
		h.maxRequests = site.RenderMaxRequests
	}
	defer func() {
		// End the page's requests, close the tab and its browser context,
		// then wait until no request of the page is being answered.
		abort(nil)
		cancelTimeout()
		stopTab()
		closeTab()
		h.wg.Wait()
	}()

	paused := chromedp.Events(tab, fetch.RequestPaused) // subscribe before enabling
	if _, err := chromedp.Call(tab, fetch.Enable, fetch.EnableParams{
		Patterns: []*fetch.RequestPattern{{URLPattern: "*"}},
	}); err != nil {
		return nil, h, h.failure(err)
	}
	h.wg.Add(1)
	go h.serve(paused)

	// Readiness ends readyReserve before the render's own deadline (the render
	// timeout or an earlier caller deadline), however long opening the tab
	// took: a page that is not ready by then is still open and is checked for
	// a challenge before the render deadline closes it.
	renderDeadline, _ := rctx.Deadline()
	readyCtx, cancelReady := context.WithDeadlineCause(tab, renderDeadline.Add(-f.readyReserve()), errNotReady)
	err = h.ready(readyCtx)
	cancelReady()
	if err != nil {
		if context.Cause(rctx) == nil && errors.Is(context.Cause(readyCtx), errNotReady) {
			return nil, h, h.unready(err)
		}
		return nil, h, h.failure(err)
	}
	html, err := chromedp.Run(tab, chromedp.OuterHTML(chromedp.CSS("html")))
	if err != nil {
		return nil, h, h.failure(err)
	}
	// A page that navigated away is not the page: its navigation was blocked,
	// and Chrome shows its own error page instead, which the render wait
	// selector may well match.
	location, err := chromedp.Run(tab, chromedp.Location())
	if err != nil {
		return nil, h, h.failure(err)
	}
	if loc, err := urlnorm.Normalize(location); err != nil || loc != page.FinalURL {
		return nil, h, &pagefetch.Error{Kind: pagefetch.KindRefused, URL: page.RequestedURL,
			Err: fmt.Errorf("%w: the page navigated to %q", errNavigatedAway, location)}
	}
	if err := context.Cause(rctx); err != nil {
		return nil, h, h.failure(err) // a request stopped the page meanwhile
	}
	if int64(len(html)) > f.maxBytes {
		return nil, h, &pagefetch.Error{Kind: pagefetch.KindTooLarge, URL: page.RequestedURL,
			Err: fmt.Errorf("%w: %d bytes exceed %d", errRenderTooBig, len(html), f.maxBytes)}
	}
	return []byte("<!DOCTYPE html>\n" + html), h, nil
}

// ready navigates to the page and waits until it can be read: RenderWait
// matches, the page's requests have settled (RenderSettle), and the
// RenderClick buttons, if any, were clicked and RenderClickWait matches
// (settling again after the clicks).
func (h *handler) ready(ctx context.Context) error {
	if err := chromedp.Do(ctx,
		chromedp.Navigate(h.page.FinalURL),
		chromedp.WaitReady(chromedp.CSS(h.site.RenderWait)),
	); err != nil {
		return err
	}
	if err := h.settle(ctx); err != nil {
		return err
	}
	clicked, err := expand(ctx, h.site)
	if err != nil || !clicked {
		return err
	}
	return h.settle(ctx)
}

// unready handles a page that did not become ready in time: its current DOM
// is checked with the site-wide stop rules first, so a bot challenge shown
// instead of the content stops the site (D-51) rather than passing for a
// slow page. Otherwise the render times out as before.
func (h *handler) unready(waitErr error) error {
	html, err := chromedp.Run(h.tab, chromedp.OuterHTML(chromedp.CSS("html")))
	if err == nil {
		if err := h.f.observe(h.ctx, h.site, h.page, []byte("<!DOCTYPE html>\n"+html)); err != nil {
			return err
		}
	}
	return &pagefetch.Error{Kind: pagefetch.KindTimeout, Retryable: true, URL: h.page.RequestedURL,
		Err: fmt.Errorf("%w (render timeout %s less a %s reserve for the challenge check; waiting for %q, then settling and expanding): %v",
			errNotReady, h.f.renderTimeout, h.f.readyReserve(), h.site.RenderWait, waitErr)}
}

// expand clicks every RenderClick button of the rendered page, if it has
// any, and waits for RenderClickWait. Each click runs the page's own handler
// (element.click()); any request it causes is answered like the others,
// and a navigation it causes is caught by the location check.
func expand(ctx context.Context, site sites.Site) (bool, error) {
	if site.RenderClick == "" {
		return false, nil
	}
	sel, err := json.Marshal(site.RenderClick)
	if err != nil {
		return false, err
	}
	clicked, err := chromedp.Run(ctx, chromedp.Evaluate[int](
		`(() => { const bs = document.querySelectorAll(`+string(sel)+`); bs.forEach(b => b.click()); return bs.length; })()`))
	if err != nil || clicked == 0 {
		return false, err
	}
	return true, chromedp.Do(ctx, chromedp.WaitReady(chromedp.CSS(site.RenderClickWait)))
}

// settlePoll is how often settle checks the page's requests.
const settlePoll = 25 * time.Millisecond

// settle waits until no request of the page has been in flight for
// Site.RenderSettle (no wait when it is 0).
func (h *handler) settle(ctx context.Context) error {
	quiet := h.site.RenderSettle
	if quiet <= 0 {
		return nil
	}
	ticker := time.NewTicker(settlePoll)
	defer ticker.Stop()
	for {
		h.mu.Lock()
		idle := h.inflight == 0 && time.Since(h.last) >= quiet
		h.mu.Unlock()
		if idle {
			return nil
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-ticker.C:
		}
	}
}

// handler answers the paused requests of one tab.
type handler struct {
	f     *Fetcher
	site  sites.Site
	page  *pagefetch.Result
	ctx   context.Context // the render; ends every request fetch
	abort context.CancelCauseFunc
	tab   context.Context

	maxRequests int   // requests the page may make besides itself
	crawlID     int64 // scopes the script cache; 0: no cache (D-84)

	wg       sync.WaitGroup
	mu       sync.Mutex
	served   bool // the page itself was given to the browser
	requests int  // requests answered for the page: live and from the cache
	hits     int  // of which answered from the script cache (D-84)
	// live responses to cacheable scripts: stored or not, and the first
	// one's Cache-Control (D-84)
	stored, notStorable int
	scriptCC            string
	inflight            int       // paused requests not yet answered
	last                time.Time // when a request was last paused or answered
}

// serve answers each paused request in its own goroutine, until the tab closes.
func (h *handler) serve(paused iter.Seq2[fetch.EventRequestPaused, error]) {
	defer h.wg.Done()
	for ev, err := range paused {
		if err != nil {
			return
		}
		h.wg.Add(1)
		h.activity(1)
		go func() {
			defer h.wg.Done()
			defer h.activity(-1)
			h.answer(ev)
		}()
	}
}

// fetchedTypes are the resource types fetched for a page: its scripts and
// their data requests. Everything else is blocked (images, fonts,
// stylesheets, media, frames, beacons, ...): content is read from the DOM.
var fetchedTypes = map[network.ResourceType]bool{
	network.ResourceTypeScript: true,
	network.ResourceTypeXHR:    true,
	network.ResourceTypeFetch:  true,
}

// answer decides one paused request. Requests other than the page are fetched
// only when they are GET requests of a fetched type, on the site's origin,
// within the page's request limit; the checks of the HTTP fetcher apply to
// each one, with the site's resource scope instead of its page scope. A
// request on the origin that the resource scope refuses ends the render.
func (h *handler) answer(ev fetch.EventRequestPaused) {
	url, err := urlnorm.Normalize(ev.Request.URL)
	if err != nil {
		h.block(ev)
		return
	}
	if ev.ResourceType == network.ResourceTypeDocument && url == h.page.FinalURL && h.takePage() {
		h.fulfill(ev, h.page.StatusCode, h.page.ContentType, h.page.Body)
		return
	}
	if ev.Request.Method != http.MethodGet || !fetchedTypes[ev.ResourceType] {
		h.block(ev)
		return
	}
	if _, err := h.site.CheckURL(url); err != nil {
		h.block(ev) // another origin: never requested
		return
	}
	if !h.takeRequest() {
		h.block(ev)
		return
	}
	// A cache hit counts toward the page's request limit like a live
	// request; it sends nothing, but only after every check of a live
	// request that sends nothing (D-84).
	cacheable := h.cacheable(ev, url)
	if cacheable {
		if e, ok := h.f.cache.get(h.crawlID, url); ok {
			if _, err := h.f.http.AuthorizeCached(h.ctx, h.site, url); err != nil {
				h.abort(err)
				h.block(ev)
				return
			}
			// The checks may have taken a while (a robots.txt refresh): an
			// entry that expired meanwhile is fetched live, through every
			// network safeguard, instead.
			if h.f.cache.fresh(e) {
				h.hit()
				h.fulfill(ev, http.StatusOK, e.contentType, e.body)
				return
			}
		}
	}
	accept := "*/*"
	if v, ok := ev.Request.Headers["Accept"].(string); ok && v != "" {
		accept = v
	}
	res, err := h.f.http.FetchResourceForBrowser(h.ctx, h.site, url, pagefetch.FetchOptions{Accept: accept})
	if err != nil {
		// The page cannot be rendered as the site serves it, or a policy
		// says stop: end the render with this error (h.failure).
		h.abort(err)
		h.block(ev)
		return
	}
	if cacheable {
		e, ok := storable(res)
		if ok {
			h.f.cache.put(h.crawlID, e)
		}
		h.recordStore(ok, res)
	}
	h.fulfill(ev, res.StatusCode, res.ContentType, res.Body)
}

// cacheable reports whether a request may be answered from, and stored in,
// the script cache (D-84): a crawl is known, the site declares its
// cacheable scripts, the request is a script whose path (no query) matches,
// and it carries no cache directives of its own.
func (h *handler) cacheable(ev fetch.EventRequestPaused, url string) bool {
	if h.crawlID == 0 || h.site.CacheableScript == nil || ev.ResourceType != network.ResourceTypeScript ||
		requestBypassesCache(ev.Request.Headers) {
		return false
	}
	u, err := neturl.Parse(url)
	if err != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return h.site.CacheableScript.MatchString(u.EscapedPath())
}

func (h *handler) recordStore(stored bool, res *pagefetch.Result) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if stored {
		h.stored++
	} else {
		h.notStorable++
	}
	if h.stored+h.notStorable == 1 && res.Header != nil {
		h.scriptCC = strings.Join(res.Header.Values("Cache-Control"), ", ")
	}
}

func (h *handler) hit() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hits++
}

// activity records a paused request (+1) or its answer (-1), for settle.
func (h *handler) activity(delta int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.inflight += delta
	h.last = time.Now()
}

func (h *handler) takePage() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.served {
		return false
	}
	h.served = true
	return true
}

func (h *handler) takeRequest() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.requests >= h.maxRequests {
		return false
	}
	h.requests++
	return true
}

func (h *handler) fulfill(ev fetch.EventRequestPaused, status int, contentType string, body []byte) {
	var headers []*fetch.HeaderEntry
	if contentType != "" {
		headers = append(headers, &fetch.HeaderEntry{Name: "Content-Type", Value: contentType})
	}
	// An error here means the tab is closing; the render reports why.
	_, _ = chromedp.Call(h.tab, fetch.FulfillRequest, fetch.FulfillRequestParams{
		RequestID: ev.RequestID, ResponseCode: int64(status), ResponseHeaders: headers, Body: body,
	})
}

func (h *handler) block(ev fetch.EventRequestPaused) {
	_, _ = chromedp.Call(h.tab, fetch.FailRequest, fetch.FailRequestParams{
		RequestID: ev.RequestID, ErrorReason: network.ErrorReasonBlockedByClient,
	})
}

// failure turns the reason a render ended into a fetch error. A request that
// stopped the page wins over the chromedp error it caused.
func (h *handler) failure(err error) error {
	cause := context.Cause(h.ctx)
	url := h.page.RequestedURL
	var fe *pagefetch.Error
	switch {
	case errors.As(cause, &fe):
		// From a request of the page: stopped site, robots.txt Disallow,
		// a refused redirect, a timeout, ... (kept as the fetcher classified it).
		return fe
	case errors.Is(cause, errRenderTimeout):
		return &pagefetch.Error{Kind: pagefetch.KindTimeout, Retryable: true, URL: url,
			Err: fmt.Errorf("%w (%s; waiting for %q): %v", errRenderTimeout, h.f.renderTimeout, h.site.RenderWait, err)}
	case cause != nil:
		return &pagefetch.Error{Kind: pagefetch.KindCancelled, Retryable: true, URL: url, Err: cause}
	}
	return &pagefetch.Error{Kind: pagefetch.KindNetwork, Retryable: true, URL: url,
		Err: fmt.Errorf("rendering in the browser: %w", err)}
}
