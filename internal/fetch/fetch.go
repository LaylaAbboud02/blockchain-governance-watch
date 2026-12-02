// Package fetch is the generic HTTP fetcher shared by all plain-HTTP sites
// (T2-1), and the only network path of the headless browser fetcher
// (package browser), which sends the page and every request its scripts make
// through FetchForBrowser. It enforces the site's origin before every request and redirect
// (D-26) and the live-fetch gate (D-27), bounds time and response size, sends
// the crawler's User-Agent (COMP-3) and classifies each result as OK,
// retryable or permanent.
//
// Before the first request and before every redirect it also asks the
// optional Gate (robots.txt, D-45) and Limiter (shared per-host rate limit,
// D-47), and immediately before sending each request (robots.txt and
// redirects included) the optional Stopper (site-wide stop, D-51); every
// response is reported back to the Stopper, which may stop the site. It
// sends conditional requests when asked (FetchWith, D-48) but never
// retries; retries belong to the worker and the queue.
package fetch

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/urlnorm"
)

// Product and RepositoryURL identify the crawler in its User-Agent.
const (
	// ProductToken is the crawler's name, matched against robots.txt user-agent lines.
	ProductToken  = "BlockchainGovernanceWatch"
	Product       = ProductToken + "/0.1"
	RepositoryURL = "https://github.com/LaylaAbboud02/blockchain-governance-watch"
)

// UserAgent returns the crawler's descriptive User-Agent. contact (from
// CRAWLER_CONTACT) is optional for local sites only; a Fetcher refuses
// every other site without it (D-33, D-50).
func UserAgent(contact string) string {
	if contact == "" {
		return fmt.Sprintf("%s (+%s)", Product, RepositoryURL)
	}
	return fmt.Sprintf("%s (+%s; %s)", Product, RepositoryURL, contact)
}

// Connection-level limits. Options.Timeout bounds the whole fetch on top of these.
const (
	dialTimeout           = 10 * time.Second
	tlsHandshakeTimeout   = 10 * time.Second
	responseHeaderTimeout = 15 * time.Second
	DefaultMaxRedirects   = 5
)

// Options configure a Fetcher. Timeout and MaxBytes are required.
type Options struct {
	Timeout  time.Duration // whole fetch, including the body
	MaxBytes int64         // largest accepted body, after decompression
	// Contact is CRAWLER_CONTACT. It is put in the User-Agent (UserAgent),
	// and without it only local sites (Site.Local) are fetched: every
	// other site is refused before any network access (D-33, D-50).
	Contact      string
	MaxRedirects int // 0 means DefaultMaxRedirects

	// Gate, if set, decides whether a page URL may be fetched (robots.txt).
	// It is asked for the requested URL and every redirect target; robots.txt
	// itself (FetchRobots) is never gated.
	Gate Gate
	// Limiter, if set, spaces requests per host. Every request, including
	// robots.txt and each redirect, waits for a slot. With a limiter, a site
	// without a rate (Site.RateInterval) is refused.
	Limiter Limiter
	// Stopper, if set, is asked immediately before every request (after the
	// rate-limit wait) and told about every response (D-51). Without it,
	// only local sites (Site.Local) are fetched: a real site is never
	// contacted without the site-wide stop.
	Stopper Stopper
}

// Gate decides whether a URL may be fetched. It returns nil, ErrDisallowed
// (a permanent refusal), an *UnavailableError (try again later), or another
// error (also retried later; nothing is fetched).
type Gate interface {
	Allow(ctx context.Context, site sites.Site, rawURL string) error
}

// Limiter spaces requests per host across all workers (D-47). Its errors
// are retryable; one with a RetryAfter() method says when to retry.
type Limiter interface {
	// Wait reserves a request slot for the host and waits for it.
	Wait(ctx context.Context, host string, interval time.Duration) error
	// Claim releases the request; it is called last, after the site-stop
	// check. It waits until at least interval has passed since the previous
	// request to the host was released, so a delay after the slot cannot
	// bring two releases closer together (R-10), and returns the request's
	// release number: assigned atomically with the release, it increases in
	// the order requests to the host are released. After every wait it calls
	// recheck (the site-stop check) and returns its error, so a request is
	// never released on a stale check. Connection set-up after the release
	// is not covered: arrival spacing at the server is not guaranteed when a
	// connection is slow to open.
	Claim(ctx context.Context, host string, interval time.Duration, recheck func(context.Context) error) (int64, error)
}

// PilotLimiter releases the requests of a pilot-only site (D-77): like
// Claim, and in the same atomic step it requires the site's pilot stage,
// the URL to be authorized by it and a remaining budget, which the release
// uses up. Refusals wrap sites.ErrPilotRefused; nothing is sent then.
type PilotLimiter interface {
	ClaimPilot(ctx context.Context, host string, interval time.Duration, url string, recheck func(context.Context) error) (int64, error)
}

// Stopper is the site-wide stop shared by all workers (D-51).
type Stopper interface {
	// Authorize checks the stop before a request is released: after the
	// rate-limit slot, and again after every wait for the release (so the
	// last check always comes right before it). It has no side effects. It
	// returns an error wrapping ErrSiteStopped if the site is stopped, or
	// another error if that cannot be checked; nothing is sent then.
	Authorize(ctx context.Context, site sites.Site) error
	// Observe reports the response to the request t released. It returns
	// an error wrapping ErrSiteStopped if the response stopped the site (or
	// it already was), or another error if the stop rules could not be
	// applied; the response is not used then.
	Observe(ctx context.Context, site sites.Site, t Ticket, r Response) error
}

// Ticket identifies a released request. Seq is its release number from the
// Limiter, which increases in the order requests to the host are released,
// so responses arriving out of order can be put back in the order the
// requests were sent (D-51). Without a Limiter (tests only), the Fetcher
// numbers its own requests.
type Ticket struct{ Seq int64 }

// Response is what a Stopper is told about a completed request.
type Response struct {
	URL        string
	StatusCode int
	Header     http.Header
	// Body is nil when it was not read (Content-Length over the limit),
	// and may be incomplete when it was too large or could not be read.
	Body       []byte
	RetryAfter time.Duration
}

// ErrSiteStopped means the site has an active stop: nothing more is sent to
// it until a person resumes it (D-51).
var ErrSiteStopped = errors.New("site stopped")

// ErrNoStopper means a real site was to be fetched without the site-wide stop.
var ErrNoStopper = errors.New("no site-wide stop configured")

// stopperTimeout bounds reporting a response to the Stopper. It is detached
// from the caller's cancellation: a stop is recorded even during shutdown.
const stopperTimeout = 10 * time.Second

// ErrDisallowed means robots.txt disallows the URL for this crawler.
var ErrDisallowed = errors.New("disallowed by robots.txt")

// ErrRobotsInvalid means the site requires a valid robots.txt
// (Site.RequireRobotsTxt) and its /robots.txt is not one: nothing is fetched
// (D-60, D-79).
var ErrRobotsInvalid = errors.New("no valid robots.txt")

// UnavailableError means the site's robots.txt could not be obtained (429,
// 5xx, network error). No page is fetched until it can; After is when to
// try again (D-45).
type UnavailableError struct {
	Err   error
	After time.Duration
}

func (e *UnavailableError) Error() string {
	return fmt.Sprintf("robots.txt unavailable: %v", e.Err)
}

func (e *UnavailableError) Unwrap() error { return e.Err }

// RetryAfter is when to try again.
func (e *UnavailableError) RetryAfter() time.Duration { return e.After }

// retryAfterer is implemented by errors that say when to retry.
type retryAfterer interface{ RetryAfter() time.Duration }

// Fetcher fetches pages over HTTP. It is safe for concurrent use.
type Fetcher struct {
	gate      Gate
	limiter   Limiter
	stopper   Stopper
	transport http.RoundTripper
	// pilotTransport serves pilot-only sites (D-77): see newPilotTransport.
	pilotTransport *http.Transport
	// tlsSessions lets pilot connections resume a TLS session (D-82).
	tlsSessions tls.ClientSessionCache
	// slowTLS holds the transports of sites with their own TLS handshake
	// timeout (Site.TLSHandshakeTimeout, D-82), created on first use.
	slowTLSMu    sync.Mutex
	slowTLS      map[transportKey]*http.Transport
	timeout      time.Duration
	maxBytes     int64
	contact      string
	userAgent    string
	maxRedirects int
	// seq numbers requests when there is no limiter (tests only).
	seq atomic.Int64
}

// newPilotTransport returns the transport for pilot-only sites (D-77): a
// fresh HTTP/1.1 connection for every request, keep-alives and HTTP/2
// disabled. Go's transport retries an idempotent request by itself only on
// a reused connection; with no connection reuse that never happens, so each
// request released by the pilot budget is sent at most once.
//
// Each fresh connection may resume an earlier TLS session from sessions
// (D-82): a shorter handshake, no certificate exchange. Resumption is a TLS
// feature of the new connection, not connection reuse, so it does not
// enable the transport's retry; Go's client never sends TLS 1.3 early
// data, so no request is replayed either.
func newPilotTransport(sessions tls.ClientSessionCache) *http.Transport {
	return &http.Transport{
		TLSClientConfig:       &tls.Config{ClientSessionCache: sessions},
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: dialTimeout}).DialContext,
		TLSHandshakeTimeout:   tlsHandshakeTimeout,
		ResponseHeaderTimeout: responseHeaderTimeout,
		DisableKeepAlives:     true,
		ForceAttemptHTTP2:     false,
		// A non-nil, empty map disables HTTP/2 (no "h2" in ALPN).
		TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{},
	}
}

// pilotTLSSessions is how many TLS sessions the pilot transports keep.
const pilotTLSSessions = 64

// transportKey names a transport with its own TLS handshake timeout.
type transportKey struct {
	pilot     bool
	handshake time.Duration
}

// transportFor returns the transport for a site's requests: the pilot
// transport for pilot-only sites, the shared one for every other site. A
// site with its own TLS handshake timeout gets a copy of that transport
// with the timeout changed and nothing else (D-82).
func (f *Fetcher) transportFor(site sites.Site) http.RoundTripper {
	d := site.TLSHandshakeTimeout
	if d == 0 || d == tlsHandshakeTimeout {
		if site.PilotOnly {
			return f.pilotTransport
		}
		return f.transport
	}
	key := transportKey{pilot: site.PilotOnly, handshake: d}
	f.slowTLSMu.Lock()
	defer f.slowTLSMu.Unlock()
	if t, ok := f.slowTLS[key]; ok {
		return t
	}
	var t *http.Transport
	if site.PilotOnly {
		t = newPilotTransport(f.tlsSessions)
	} else if shared, ok := f.transport.(*http.Transport); ok {
		t = shared.Clone()
	} else {
		return f.transport // a test transport: it has no handshake timeout to change
	}
	t.TLSHandshakeTimeout = d
	if f.slowTLS == nil {
		f.slowTLS = map[transportKey]*http.Transport{}
	}
	f.slowTLS[key] = t
	return t
}

// fetchTimeout bounds one whole fetch of the site: Options.Timeout, plus the
// extra handshake time the site allows over the default (D-82), so a slow
// handshake does not use up the time for the response.
func (f *Fetcher) fetchTimeout(site sites.Site) time.Duration {
	return f.timeout + max(0, site.TLSHandshakeTimeout-tlsHandshakeTimeout)
}

// New returns a Fetcher with its own HTTP transport.
func New(opts Options) (*Fetcher, error) {
	if opts.Timeout <= 0 {
		return nil, errors.New("fetch: Timeout must be positive")
	}
	if opts.MaxBytes <= 0 {
		return nil, errors.New("fetch: MaxBytes must be positive")
	}
	if opts.MaxRedirects < 0 {
		return nil, errors.New("fetch: MaxRedirects must not be negative")
	}
	if opts.MaxRedirects == 0 {
		opts.MaxRedirects = DefaultMaxRedirects
	}

	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: dialTimeout}).DialContext,
		TLSHandshakeTimeout:   tlsHandshakeTimeout,
		ResponseHeaderTimeout: responseHeaderTimeout,
		ForceAttemptHTTP2:     true,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       90 * time.Second,
	}
	sessions := tls.NewLRUClientSessionCache(pilotTLSSessions)
	return &Fetcher{
		gate:           opts.Gate,
		limiter:        opts.Limiter,
		stopper:        opts.Stopper,
		transport:      transport,
		pilotTransport: newPilotTransport(sessions),
		tlsSessions:    sessions,
		timeout:        opts.Timeout,
		maxBytes:       opts.MaxBytes,
		contact:        strings.TrimSpace(opts.Contact),
		userAgent:      UserAgent(strings.TrimSpace(opts.Contact)),
		maxRedirects:   opts.MaxRedirects,
	}, nil
}

// Outcome classifies a completed HTTP exchange.
type Outcome string

const (
	// OK: an HTML page to extract.
	OK Outcome = "ok"
	// Retryable: a temporary failure (408, 429, and 5xx except 501, 505, 511); try again later.
	Retryable Outcome = "retryable"
	// Permanent: retrying will not help (404, 410, 403, other 4xx, non-HTML, ...).
	Permanent Outcome = "permanent"
	// NotModified: HTTP 304. Meaningful only for a conditional request
	// (Result.Conditional); the worker decides what to do otherwise (D-48).
	NotModified Outcome = "not_modified"
)

// Conditional holds the validators of a previously stored representation,
// sent as If-None-Match and If-Modified-Since (DED-3, D-48).
type Conditional struct {
	ETag         string
	LastModified string
}

// IsSet reports whether there is at least one validator to send.
func (c Conditional) IsSet() bool { return c.ETag != "" || c.LastModified != "" }

// FetchOptions adjust one request.
type FetchOptions struct {
	// Conditional makes the request conditional when set.
	Conditional Conditional
	// NoCache asks intermediaries for a fresh response (Cache-Control and
	// Pragma no-cache). Used to recover from an unexpected 304.
	NoCache bool
	// Accept replaces the default Accept header (HTML). The browser fetcher
	// sets it for the scripts and data requests of a page.
	Accept string
	// CrawlID is the crawl the request belongs to. The browser fetcher
	// keeps its script cache for one crawl at a time (D-84); 0 means no
	// cache. The HTTP fetcher ignores it.
	CrawlID int64
}

// Result is a completed HTTP exchange: a response arrived and its body was
// read within the limits. It is returned for every status code, so permanent
// outcomes such as 404 can still be stored as raw fetches (D-23).
type Result struct {
	// RequestedURL is the normalized URL that was requested; it stays the
	// page identity for now (D-35).
	RequestedURL string
	// FinalURL is the normalized URL of the last response, after same-site
	// redirects. It equals RequestedURL when there was no redirect.
	FinalURL   string
	StatusCode int
	FetchedAt  time.Time
	// RequestedAt is when the request that produced the final response was
	// sent; with FetchedAt (when its body had been read) it bounds the
	// response's age (RFC 9111 4.2.3, D-84).
	RequestedAt time.Time
	// Header is the final response's header, for decisions that need more
	// than the fields above (Cache-Control, Date, Age, Vary, Set-Cookie).
	Header       http.Header
	ContentType  string
	ETag         string
	LastModified string
	Body         []byte
	// InitialBody is set for browser sites only: the page as the site
	// served it, before rendering. Body is then the rendered DOM, which the
	// site adapter extracts from (D-63).
	InitialBody []byte

	Outcome Outcome
	// Reason explains a Retryable, Permanent or NotModified outcome.
	Reason string
	// Conditional reports whether validators were sent with the request.
	Conditional bool
	// RetryAfter is the server's Retry-After delay, when it sent a valid one.
	// Honoring it is the retry policy's job (Milestone 4; required before live crawling, D-36).
	RetryAfter time.Duration
	// Browser is set for a page rendered by the browser fetcher: how its
	// requests were answered (D-84).
	Browser *BrowserStats
}

// BrowserStats accounts for one rendered page (D-84). Releases counts the
// network requests released by the limiter while the page was fetched and
// rendered: the page, its live scripts and data files, a robots.txt
// refresh and same-site redirects, including releases whose connection then
// failed. Cache hits send nothing and release nothing. Live and CacheHits
// together are the page's resource requests, bounded by Limit.
type BrowserStats struct {
	Releases  int64
	Live      int
	CacheHits int
	Limit     int
	// Stored and NotStorable count the page's live responses to cacheable
	// scripts that were and were not stored; ScriptCacheControl is the
	// Cache-Control of the first of them, as evidence of what the site
	// sends.
	Stored             int
	NotStorable        int
	ScriptCacheControl string
}

// Releases counts the requests a fetcher releases under one context
// (WithReleases). It is safe for concurrent use.
type Releases struct{ n atomic.Int64 }

// Count returns the number of releases counted so far.
func (r *Releases) Count() int64 { return r.n.Load() }

type releasesKey struct{}

// WithReleases returns a context under which every request released by a
// Fetcher (robots.txt and redirects included) is counted in r.
func WithReleases(ctx context.Context, r *Releases) context.Context {
	return context.WithValue(ctx, releasesKey{}, r)
}

func countRelease(ctx context.Context) {
	if r, ok := ctx.Value(releasesKey{}).(*Releases); ok {
		r.n.Add(1)
	}
}

// Kind classifies a fetch that did not produce a Result.
type Kind string

const (
	KindRefused   Kind = "refused"   // site or redirect check failed; no request or no further request was sent
	KindTooLarge  Kind = "too_large" // body exceeds MaxBytes
	KindTimeout   Kind = "timeout"
	KindNetwork   Kind = "network"  // connection refused/reset, DNS failure, ...
	KindTLS       Kind = "tls"      // certificate or handshake failure
	KindCancelled Kind = "canceled" // the caller's context was canceled

	KindDisallowed    Kind = "disallowed"         // robots.txt disallows the URL; nothing was sent
	KindUnavailable   Kind = "robots_unavailable" // robots.txt could not be obtained; retried later
	KindRateLimited   Kind = "rate_limited"       // no request slot within the limiter's max wait; retried later
	KindPolicy        Kind = "policy_error"       // robots.txt, the rate limit or the site stop could not be checked; retried later
	KindStopped       Kind = "site_stopped"       // the site is stopped (D-51); nothing more is sent until it is resumed
	KindRobotsInvalid Kind = "robots_invalid"     // the site requires a valid robots.txt and has none; nothing was sent
)

// Errors that Error wraps, for errors.Is.
var (
	ErrRedirectNotAllowed = errors.New("redirect not allowed")
	ErrTooManyRedirects   = errors.New("too many redirects")
	ErrTooLarge           = errors.New("response body too large")
)

// Error is a fetch that produced no Result.
type Error struct {
	Kind      Kind
	Retryable bool
	URL       string
	Err       error
	// RetryAfter, when set, is the earliest time to retry (robots.txt
	// unavailable, rate limit busy).
	RetryAfter time.Duration
	// Browser, set by the browser fetcher, accounts for the failed page's
	// requests up to the failure (D-84).
	Browser *BrowserStats
}

func (e *Error) Error() string {
	return fmt.Sprintf("fetch %s: %s: %v", e.URL, e.Kind, e.Err)
}

func (e *Error) Unwrap() error { return e.Err }

// IsRetryable reports whether err is a fetch error worth retrying.
func IsRetryable(err error) bool {
	var fe *Error
	return errors.As(err, &fe) && fe.Retryable
}

// Fetch requests rawURL from site. It returns a Result for every completed
// HTTP exchange, or an *Error when the fetch was refused or failed before a
// complete response was read.
func (f *Fetcher) Fetch(ctx context.Context, site sites.Site, rawURL string) (*Result, error) {
	return f.FetchWith(ctx, site, rawURL, FetchOptions{})
}

// FetchWith is Fetch with request options: conditional validators, or
// no-cache for a recovery request. robots.txt and the rate limit apply as
// for every request.
func (f *Fetcher) FetchWith(ctx context.Context, site sites.Site, rawURL string, o FetchOptions) (*Result, error) {
	return f.fetch(ctx, site, rawURL, o, sites.FetchHTTP, site.CheckPage)
}

// FetchForBrowser is FetchWith for a site fetched with the headless browser
// (sites.FetchBrowser). The browser fetcher sends the page itself and every
// request the browser makes through it, so each one passes the same checks as
// a plain-HTTP fetch: origin and live-fetch gate, crawler contact, robots.txt,
// the shared rate limit, the site-wide stop, same-site redirects, the timeout
// and the size limit. A Result is returned for every content type, so the
// browser can be given scripts and data as well as HTML.
func (f *Fetcher) FetchForBrowser(ctx context.Context, site sites.Site, rawURL string, o FetchOptions) (*Result, error) {
	return f.fetch(ctx, site, rawURL, o, sites.FetchBrowser, site.CheckPage)
}

// FetchResourceForBrowser is FetchForBrowser for a script or data request
// of a rendered page: the URL and its redirects are checked against the
// site's resource scope (Site.CheckResource) instead of its page scope, so
// the page scope never refuses a resource the page needs, and a resource
// rule never lets a page be crawled. Every other check is the same.
func (f *Fetcher) FetchResourceForBrowser(ctx context.Context, site sites.Site, rawURL string, o FetchOptions) (*Result, error) {
	return f.fetch(ctx, site, rawURL, o, sites.FetchBrowser, site.CheckResource)
}

// UserAgent is the User-Agent this fetcher sends (D-33).
func (f *Fetcher) UserAgent() string { return f.userAgent }

func (f *Fetcher) fetch(ctx context.Context, site sites.Site, rawURL string, o FetchOptions, method sites.FetchMethod,
	check func(string) (string, error)) (*Result, error) {
	requested, err := f.checkSite(site, rawURL, check, method)
	if err != nil {
		return nil, err
	}
	// robots.txt, the rate limit and the site stop are checked before the
	// fetch timeout starts: waiting for a request slot is not part of the fetch.
	ticket, err := f.policies(ctx, site, requested, true)
	if err != nil {
		return nil, policyError(requested, err)
	}

	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, f.fetchTimeout(site))
	defer cancel()
	extra := http.Header{}
	if o.Conditional.ETag != "" {
		extra.Set("If-None-Match", o.Conditional.ETag)
	}
	if o.Conditional.LastModified != "" {
		extra.Set("If-Modified-Since", o.Conditional.LastModified)
	}
	if o.NoCache {
		extra.Set("Cache-Control", "no-cache")
		extra.Set("Pragma", "no-cache")
	}
	accept := "text/html,application/xhtml+xml"
	if o.Accept != "" {
		accept = o.Accept
	}
	requestedAt := time.Now().UTC()
	resp, ticket, err := f.send(ctx, site, requested, true, check, ticket, accept, extra)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	final, finalErr := urlnorm.Normalize(resp.Request.URL.String())
	observed := final
	if finalErr != nil {
		observed = requested
	}
	var retryAfter time.Duration
	if outcome, _ := classifyStatus(resp.StatusCode, resp.Header.Get("Content-Type")); outcome == Retryable {
		retryAfter = parseRetryAfter(resp.Header.Get("Retry-After"), time.Now().UTC())
	}
	body, bodyErr := f.readBody(ctx, resp, observed)
	// Every response is reported to the stop rules exactly once, before any
	// error about its URL or body: an oversized or unreadable 403, 429/5xx
	// or challenge still stops the site (D-51). body may be incomplete then.
	if err := f.observe(parent, site, ticket, observed, resp, body, retryAfter); err != nil {
		return nil, err
	}
	if finalErr != nil {
		return nil, &Error{Kind: KindRefused, URL: requested, Err: fmt.Errorf("final URL: %w", finalErr)}
	}
	if bodyErr != nil {
		return nil, bodyErr
	}

	r := &Result{
		RequestedURL: requested,
		FinalURL:     final,
		StatusCode:   resp.StatusCode,
		FetchedAt:    time.Now().UTC(),
		RequestedAt:  requestedAt,
		Header:       resp.Header.Clone(),
		ContentType:  resp.Header.Get("Content-Type"),
		ETag:         resp.Header.Get("ETag"),
		LastModified: resp.Header.Get("Last-Modified"),
		Body:         body,
		Conditional:  o.Conditional.IsSet(),
	}
	r.Outcome, r.Reason = classifyStatus(resp.StatusCode, r.ContentType)
	if r.Outcome == Retryable {
		r.RetryAfter = retryAfter
	}
	return r, nil
}

// readBody reads a page body within MaxBytes. On an error it returns what
// was read (at most MaxBytes), so the stop rules can still see it.
func (f *Fetcher) readBody(ctx context.Context, resp *http.Response, url string) ([]byte, error) {
	if resp.ContentLength > f.maxBytes {
		return nil, &Error{Kind: KindTooLarge, URL: url,
			Err: fmt.Errorf("%w: Content-Length %d exceeds %d bytes", ErrTooLarge, resp.ContentLength, f.maxBytes)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, f.maxBytes+1))
	if int64(len(body)) > f.maxBytes {
		return body[:f.maxBytes], &Error{Kind: KindTooLarge, URL: url, Err: fmt.Errorf("%w: body exceeds %d bytes", ErrTooLarge, f.maxBytes)}
	}
	if err != nil {
		return body, classifyTransportError(ctx, url, err)
	}
	return body, nil
}

// MaxRobotsBytes is how much of a robots.txt file is read (RFC 9309 requires
// parsing at least 500 KiB); the rest is ignored, not an error.
const MaxRobotsBytes = 500 << 10

// RobotsResult is a completed robots.txt request.
type RobotsResult struct {
	URL         string // normalized robots.txt URL that was requested
	StatusCode  int
	ContentType string
	Body        []byte // at most MaxRobotsBytes
	RetryAfter  time.Duration
}

// FetchRobots fetches the site's /robots.txt. It returns a result for every
// completed HTTP exchange, whatever the status and content type, and an
// *Error otherwise. robots.txt is not gated, but it is rate-limited and its
// redirects must stay on the site (D-46). It is a plain HTTP request for
// every site, browser sites included.
func (f *Fetcher) FetchRobots(ctx context.Context, site sites.Site) (*RobotsResult, error) {
	requested, err := f.checkSite(site, site.RobotsURL(), site.CheckRobots, sites.FetchHTTP, sites.FetchBrowser)
	if err != nil {
		return nil, err
	}
	ticket, err := f.policies(ctx, site, requested, false)
	if err != nil {
		return nil, policyError(requested, err)
	}

	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, f.fetchTimeout(site))
	defer cancel()
	resp, ticket, err := f.send(ctx, site, requested, false, site.CheckRobots, ticket, "text/plain, */*;q=0.5", nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, MaxRobotsBytes))
	r := &RobotsResult{URL: requested, StatusCode: resp.StatusCode, ContentType: resp.Header.Get("Content-Type"), Body: body}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		r.RetryAfter = parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
	}
	// Reported exactly once, even if the body could not be read: a 401 or
	// 403 here stops the site instead of allowing everything (D-53).
	if err := f.observe(parent, site, ticket, requested, resp, body, r.RetryAfter); err != nil {
		return nil, err
	}
	if readErr != nil {
		return nil, classifyTransportError(ctx, requested, readErr)
	}
	return r, nil
}

// checkSite checks the fetch method (one of methods), the URL with check
// (origin, live-fetch gate and, for pages, the site's page scope, D-76), and
// the crawler contact, before any network access.
func (f *Fetcher) checkSite(site sites.Site, rawURL string, check func(string) (string, error), methods ...sites.FetchMethod) (string, error) {
	if !slices.Contains(methods, site.Method) {
		return "", &Error{Kind: KindRefused, URL: rawURL,
			Err: fmt.Errorf("site %q uses fetch method %q, not %q", site.Name, site.Method, methods[0])}
	}
	norm, err := check(rawURL)
	if err != nil {
		return "", &Error{Kind: KindRefused, URL: rawURL, Err: err}
	}
	if !site.Local && f.contact == "" {
		// Fail closed: a real site is never contacted without a contact
		// in the User-Agent (D-33, D-50).
		return "", &Error{Kind: KindRefused, URL: rawURL, Err: fmt.Errorf("%w: site %q", sites.ErrContactRequired, site.Name)}
	}
	if !site.Local && f.stopper == nil {
		// Fail closed: a real site is never contacted without the site-wide stop (D-51).
		return "", &Error{Kind: KindRefused, URL: rawURL, Err: fmt.Errorf("%w: site %q", ErrNoStopper, site.Name)}
	}
	if f.limiter != nil && site.RateInterval <= 0 {
		return "", &Error{Kind: KindRefused, URL: rawURL, Err: fmt.Errorf("site %q has no rate limit", site.Name)}
	}
	return norm, nil
}

// policies asks the gate (when gated), waits for a request slot, checks the
// site stop (D-51) and finally releases the request (Limiter.Claim), so it
// leaves at least an interval after the previous one to the host however
// long the steps after the slot took (R-10); connection set-up still
// follows. If the release has to wait, the stop is checked again after each
// wait, so the request is never sent on a stale check, and its ticket is
// numbered at the release itself, in release order. Nothing is sent if any
// step fails.
func (f *Fetcher) policies(ctx context.Context, site sites.Site, target string, gated bool) (Ticket, error) {
	if gated && f.gate != nil {
		if err := f.gate.Allow(ctx, site, target); err != nil {
			return Ticket{}, err
		}
	}
	if f.limiter != nil {
		if err := f.limiter.Wait(ctx, site.Host, site.RateInterval); err != nil {
			return Ticket{}, err
		}
	}
	var recheck func(context.Context) error
	if f.stopper != nil {
		if err := f.stopper.Authorize(ctx, site); err != nil {
			return Ticket{}, err
		}
		recheck = func(ctx context.Context) error { return f.stopper.Authorize(ctx, site) }
	}
	if site.PilotOnly {
		// Fail closed: a pilot-only site is released only by its pilot stage (D-77).
		pl, ok := f.limiter.(PilotLimiter)
		if !ok {
			return Ticket{}, fmt.Errorf("%w: site %q is pilot-only and this fetcher has no pilot-capable limiter", sites.ErrPilotRefused, site.Name)
		}
		seq, err := pl.ClaimPilot(ctx, site.Host, site.RateInterval, target, recheck)
		if err != nil {
			return Ticket{}, err
		}
		countRelease(ctx)
		return Ticket{Seq: seq}, nil
	}
	if f.limiter == nil {
		countRelease(ctx)
		return Ticket{Seq: f.seq.Add(1)}, nil
	}
	seq, err := f.limiter.Claim(ctx, site.Host, site.RateInterval, recheck)
	if err != nil {
		return Ticket{}, err
	}
	countRelease(ctx)
	return Ticket{Seq: seq}, nil
}

// AuthorizeCached runs the checks of a resource request of a browser page
// (FetchResourceForBrowser) that do not send anything: the fetch method,
// the origin and live-fetch gate, the site's resource scope, the crawler
// contact, robots.txt and the site-wide stop. The browser fetcher calls it
// before answering a request from its script cache (D-84): a cached answer
// is refused exactly where a live request would be, with the same error
// kinds. It returns the normalized URL. Nothing is released or claimed (a
// cached answer sends nothing), but robots.txt may be fetched, as for a
// live request, if its cached result has expired. Fails closed when the
// gate or the stop cannot be checked.
func (f *Fetcher) AuthorizeCached(ctx context.Context, site sites.Site, rawURL string) (string, error) {
	requested, err := f.checkSite(site, rawURL, site.CheckResource, sites.FetchBrowser)
	if err != nil {
		return "", err
	}
	if f.gate != nil {
		if err := f.gate.Allow(ctx, site, requested); err != nil {
			return "", policyError(requested, err)
		}
	}
	if f.stopper != nil {
		if err := f.stopper.Authorize(ctx, site); err != nil {
			return "", policyError(requested, err)
		}
	}
	if site.PilotOnly {
		if _, ok := f.limiter.(PilotLimiter); !ok {
			return "", policyError(requested, fmt.Errorf("%w: site %q is pilot-only and this fetcher has no pilot-capable limiter", sites.ErrPilotRefused, site.Name))
		}
	}
	return requested, nil
}

// observe reports a response to the Stopper. A stop becomes a KindStopped
// error, and a failure to apply the stop rules a KindPolicy error: the
// response is not used either way (fail closed).
func (f *Fetcher) observe(parent context.Context, site sites.Site, t Ticket, url string, resp *http.Response, body []byte, retryAfter time.Duration) error {
	if f.stopper == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), stopperTimeout)
	defer cancel()
	err := f.stopper.Observe(ctx, site, t, Response{
		URL: url, StatusCode: resp.StatusCode, Header: resp.Header, Body: body, RetryAfter: retryAfter})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrSiteStopped):
		return &Error{Kind: KindStopped, Retryable: true, URL: url, Err: err}
	default:
		return &Error{Kind: KindPolicy, Retryable: true, URL: url, Err: fmt.Errorf("applying the site stop rules: %w", err)}
	}
}

// send performs a GET to an already checked and authorized URL. Every
// redirect target must pass check (the same check as the first request: the
// page scope, the resource scope or robots.txt only) and the same policies.
// It returns the ticket of the request that produced the final response.
func (f *Fetcher) send(ctx context.Context, site sites.Site, target string, gated bool, check func(string) (string, error),
	ticket Ticket, accept string, extra http.Header) (*http.Response, Ticket, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, ticket, &Error{Kind: KindRefused, URL: target, Err: err}
	}
	f.setHeaders(req, accept)
	for k, v := range extra {
		req.Header[k] = v
	}

	// A per-call client shares the transport but checks redirects against this site.
	client := &http.Client{
		Transport: f.transportFor(site),
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if len(via) > f.maxRedirects {
				return fmt.Errorf("%w (more than %d)", ErrTooManyRedirects, f.maxRedirects)
			}
			if site.PilotOnly {
				// No redirect is followed during a pilot (D-77): only the
				// stage's explicit URLs may be requested.
				return fmt.Errorf("%w: redirects are refused for pilot-only site %q (to %s)", ErrRedirectNotAllowed, site.Name, next.URL)
			}
			// A page's redirect must stay in the page scope, a resource's in
			// the resource scope, and robots.txt's may only reach robots.txt
			// on a scoped site (D-76). Checked before the target is requested.
			norm, err := check(next.URL.String())
			if err != nil {
				return fmt.Errorf("%w: %w", ErrRedirectNotAllowed, err)
			}
			t, err := f.policies(next.Context(), site, norm, gated)
			if err != nil {
				return err
			}
			ticket = t // redirects run one after another
			f.setHeaders(next, accept)
			for k, v := range extra { // same site: keep validators and no-cache
				next.Header[k] = v
			}
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, ticket, classifyTransportError(ctx, target, err)
	}
	return resp, ticket, nil
}

func (f *Fetcher) setHeaders(req *http.Request, accept string) {
	req.Header.Set("User-Agent", f.userAgent)
	req.Header.Set("Accept", accept)
}

// policyError classifies a gate or limiter error, or returns nil if err is
// not one. Nothing was sent for the URL it refers to.
func policyErrorKind(url string, err error) *Error {
	var unavailable *UnavailableError
	var ra retryAfterer
	switch {
	case errors.Is(err, ErrSiteStopped):
		return &Error{Kind: KindStopped, Retryable: true, URL: url, Err: err}
	case errors.Is(err, ErrDisallowed):
		return &Error{Kind: KindDisallowed, URL: url, Err: err}
	case errors.Is(err, ErrRobotsInvalid):
		// Not permission to crawl; not retried (D-60, D-79).
		return &Error{Kind: KindRobotsInvalid, URL: url, Err: err}
	case errors.Is(err, sites.ErrPilotRefused):
		// Nothing was sent; not retried (D-77).
		return &Error{Kind: KindRefused, URL: url, Err: err}
	case errors.As(err, &unavailable):
		return &Error{Kind: KindUnavailable, Retryable: true, URL: url, Err: err, RetryAfter: unavailable.After}
	case errors.As(err, &ra):
		return &Error{Kind: KindRateLimited, Retryable: true, URL: url, Err: err, RetryAfter: ra.RetryAfter()}
	}
	return nil
}

func policyError(url string, err error) *Error {
	if e := policyErrorKind(url, err); e != nil {
		return e
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &Error{Kind: KindCancelled, Retryable: true, URL: url, Err: err}
	}
	// For example Redis is unreachable: robots.txt, the rate limit or the
	// site stop cannot be checked, so nothing is fetched and the URL is retried.
	return &Error{Kind: KindPolicy, Retryable: true, URL: url, Err: err}
}

// classifyStatus maps a status code and content type to an outcome (POL-3 lists 429 and 503).
func classifyStatus(status int, contentType string) (Outcome, string) {
	switch status {
	case http.StatusNotModified:
		return NotModified, "HTTP 304"
	case http.StatusOK:
		if !isHTML(contentType) {
			return Permanent, fmt.Sprintf("unsupported content type %q", contentType)
		}
		return OK, ""
	case http.StatusRequestTimeout, http.StatusTooManyRequests:
		return Retryable, fmt.Sprintf("HTTP %d", status)
	case http.StatusForbidden:
		// May be a bot challenge: never retried or worked around (COMP-5).
		return Permanent, "HTTP 403 (forbidden; possibly a bot challenge, not retried)"
	case http.StatusNotImplemented, http.StatusHTTPVersionNotSupported:
		// The server cannot serve this request at all; retrying will not help.
		return Permanent, fmt.Sprintf("HTTP %d", status)
	case http.StatusNetworkAuthenticationRequired:
		// A login wall (e.g. a captive portal); never crawled behind (COMP-4).
		return Permanent, "HTTP 511 (network authentication required, not retried)"
	}
	if status >= 500 && status <= 599 {
		// Server errors are temporary by default, including non-standard
		// proxy and CDN codes such as Cloudflare's 520-527.
		return Retryable, fmt.Sprintf("HTTP %d", status)
	}
	// 404, 410, other 4xx, 1xx/2xx other than 200, and 3xx responses
	// without a usable Location (304 is handled in Milestone 3).
	return Permanent, fmt.Sprintf("HTTP %d", status)
}

func isHTML(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && (mediaType == "text/html" || mediaType == "application/xhtml+xml")
}

// maxDuration is the longest time.Duration (about 292 years).
const maxDuration = time.Duration(math.MaxInt64)

// parseRetryAfter reads a Retry-After value in seconds or as an HTTP date.
// It returns 0 when the header is absent, invalid or not in the future. Long
// values are never shortened or dropped: one too large for a time.Duration
// is returned as maxDuration, and the retry policy decides what to do (D-39).
func parseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if isDigits(v) {
		secs, err := strconv.ParseUint(v, 10, 64)
		if err != nil || secs > uint64(maxDuration/time.Second) {
			return maxDuration // more digits than fit: as long as possible, never shorter
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now) // saturates at maxDuration
	}
	return 0
}

// isDigits reports whether s is the delay-seconds form of Retry-After (1*DIGIT).
func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// classifyTransportError turns a failure without a complete response into an *Error.
func classifyTransportError(ctx context.Context, url string, err error) *Error {
	if pe := policyErrorKind(url, err); pe != nil {
		return pe // a redirect target was disallowed, or had to wait too long
	}
	e := &Error{URL: url, Err: err}
	var dnsErr *net.DNSError
	var certErr *tls.CertificateVerificationError
	var unknownAuth x509.UnknownAuthorityError
	var hostnameErr x509.HostnameError
	var netErr net.Error
	switch {
	case errors.Is(err, ErrRedirectNotAllowed), errors.Is(err, ErrTooManyRedirects):
		e.Kind = KindRefused
	case errors.Is(err, context.Canceled) && ctx.Err() == context.Canceled:
		// The worker is shutting down; the job runs again later.
		e.Kind, e.Retryable = KindCancelled, true
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		e.Kind, e.Retryable = KindTimeout, true
	case errors.As(err, &certErr), errors.As(err, &unknownAuth), errors.As(err, &hostnameErr):
		e.Kind = KindTLS
	case errors.As(err, &dnsErr):
		e.Kind, e.Retryable = KindNetwork, !dnsErr.IsNotFound
	default:
		// Connection refused or reset, unexpected EOF, ...: transient as far as we can tell.
		e.Kind, e.Retryable = KindNetwork, true
	}
	return e
}
