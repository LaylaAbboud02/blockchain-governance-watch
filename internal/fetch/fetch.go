// Package fetch is the generic HTTP fetcher shared by all plain-HTTP sites
// (T2-1). It enforces the site's origin before every request and redirect
// (D-26) and the live-fetch gate (D-27), bounds time and response size, sends
// the crawler's User-Agent (COMP-3) and classifies each result as OK,
// retryable or permanent.
//
// It does not check robots.txt, rate-limit, send conditional requests or
// retry; those belong to the worker in later milestones.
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
	"strconv"
	"strings"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/urlnorm"
)

// Product and RepositoryURL identify the crawler in its User-Agent.
const (
	Product       = "BlockchainGovernanceWatch/0.1"
	RepositoryURL = "https://github.com/LaylaAbboud02/blockchain-governance-watch"
)

// UserAgent returns the crawler's descriptive User-Agent. contact (from
// CRAWLER_CONTACT) is optional for local testing and required before live
// crawling (D-33).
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

// Options configure a Fetcher. Timeout, MaxBytes and UserAgent are required.
type Options struct {
	Timeout      time.Duration // whole fetch, including the body
	MaxBytes     int64         // largest accepted body, after decompression
	UserAgent    string
	MaxRedirects int // 0 means DefaultMaxRedirects
}

// Fetcher fetches pages over HTTP. It is safe for concurrent use.
type Fetcher struct {
	transport    http.RoundTripper
	timeout      time.Duration
	maxBytes     int64
	userAgent    string
	maxRedirects int
}

// New returns a Fetcher with its own HTTP transport.
func New(opts Options) (*Fetcher, error) {
	if opts.Timeout <= 0 {
		return nil, errors.New("fetch: Timeout must be positive")
	}
	if opts.MaxBytes <= 0 {
		return nil, errors.New("fetch: MaxBytes must be positive")
	}
	if strings.TrimSpace(opts.UserAgent) == "" {
		return nil, errors.New("fetch: UserAgent is required")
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
	return &Fetcher{
		transport:    transport,
		timeout:      opts.Timeout,
		maxBytes:     opts.MaxBytes,
		userAgent:    opts.UserAgent,
		maxRedirects: opts.MaxRedirects,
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
)

// Result is a completed HTTP exchange: a response arrived and its body was
// read within the limits. It is returned for every status code, so permanent
// outcomes such as 404 can still be stored as raw fetches (D-23).
type Result struct {
	// RequestedURL is the normalized URL that was requested; it stays the
	// page identity for now (D-35).
	RequestedURL string
	// FinalURL is the normalized URL of the last response, after same-site
	// redirects. It equals RequestedURL when there was no redirect.
	FinalURL     string
	StatusCode   int
	FetchedAt    time.Time
	ContentType  string
	ETag         string
	LastModified string
	Body         []byte

	Outcome Outcome
	// Reason explains a Retryable or Permanent outcome.
	Reason string
	// RetryAfter is the server's Retry-After delay, when it sent a valid one.
	// Honoring it is the retry policy's job (Milestone 4; required before live crawling, D-36).
	RetryAfter time.Duration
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
	if site.Method != sites.FetchHTTP {
		return nil, &Error{Kind: KindRefused, URL: rawURL, Err: fmt.Errorf("site %q does not use plain HTTP", site.Name)}
	}
	requested, err := site.CheckFetch(rawURL)
	if err != nil {
		return nil, &Error{Kind: KindRefused, URL: rawURL, Err: err}
	}

	ctx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requested, nil)
	if err != nil {
		return nil, &Error{Kind: KindRefused, URL: requested, Err: err}
	}
	f.setHeaders(req)

	// A per-call client shares the transport but checks redirects against this site.
	client := &http.Client{
		Transport: f.transport,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if len(via) > f.maxRedirects {
				return fmt.Errorf("%w (more than %d)", ErrTooManyRedirects, f.maxRedirects)
			}
			if _, err := site.CheckFetch(next.URL.String()); err != nil {
				return fmt.Errorf("%w: %v", ErrRedirectNotAllowed, err)
			}
			f.setHeaders(next)
			return nil
		},
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, classifyTransportError(ctx, requested, err)
	}
	defer func() { _ = resp.Body.Close() }()

	final, err := urlnorm.Normalize(resp.Request.URL.String())
	if err != nil {
		return nil, &Error{Kind: KindRefused, URL: requested, Err: fmt.Errorf("final URL: %w", err)}
	}

	if resp.ContentLength > f.maxBytes {
		return nil, &Error{Kind: KindTooLarge, URL: final,
			Err: fmt.Errorf("%w: Content-Length %d exceeds %d bytes", ErrTooLarge, resp.ContentLength, f.maxBytes)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, f.maxBytes+1))
	if err != nil {
		return nil, classifyTransportError(ctx, final, err)
	}
	if int64(len(body)) > f.maxBytes {
		return nil, &Error{Kind: KindTooLarge, URL: final, Err: fmt.Errorf("%w: body exceeds %d bytes", ErrTooLarge, f.maxBytes)}
	}

	r := &Result{
		RequestedURL: requested,
		FinalURL:     final,
		StatusCode:   resp.StatusCode,
		FetchedAt:    time.Now().UTC(),
		ContentType:  resp.Header.Get("Content-Type"),
		ETag:         resp.Header.Get("ETag"),
		LastModified: resp.Header.Get("Last-Modified"),
		Body:         body,
	}
	r.Outcome, r.Reason = classifyStatus(resp.StatusCode, r.ContentType)
	if r.Outcome == Retryable {
		r.RetryAfter = parseRetryAfter(resp.Header.Get("Retry-After"), r.FetchedAt)
	}
	return r, nil
}

func (f *Fetcher) setHeaders(req *http.Request) {
	req.Header.Set("User-Agent", f.userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
}

// classifyStatus maps a status code and content type to an outcome (POL-3 lists 429 and 503).
func classifyStatus(status int, contentType string) (Outcome, string) {
	switch status {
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
