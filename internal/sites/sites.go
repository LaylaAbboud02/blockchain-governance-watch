// Package sites defines the crawlable sites (D-26). Sites exist only in code:
// no environment variable or flag can add a host or enable fetching.
// Production sites are listed in package sites/production; tests build their
// own sites that point at local httptest servers.
package sites

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/urlnorm"
)

// FetchMethod selects how a site's pages are fetched (T2-3).
type FetchMethod string

const (
	// FetchHTTP fetches pages with plain HTTP.
	FetchHTTP FetchMethod = "http"
	// FetchBrowser renders pages in a headless browser (T2-2). The browser
	// has no network of its own: the page and every request it makes go
	// through the policy-checked HTTP fetcher (package browser).
	FetchBrowser FetchMethod = "browser"
)

// Extractor turns a fetched page into a cleaned document. pageURL is the
// normalized URL the page was requested with.
type Extractor func(pageURL string, body []byte) (document.Document, error)

// FollowKind says whether a discovered link is crawled (D-42).
type FollowKind int

const (
	// RecordOnly links are stored but not crawled (external links, pages
	// the site adapter does not crawl).
	RecordOnly FollowKind = iota
	// Follow links are crawled one level deeper than the page they are on.
	Follow
	// FollowSameDepth links are crawled at the same depth, for pagination,
	// so following "next page" links does not use up the depth limit.
	FollowSameDepth
)

// Link is a link found on a page, as decided by the site adapter.
type Link struct {
	URL      string // normalized, and in the site's canonical form when internal
	Text     string
	Internal bool // same scheme and host as the page
	Follow   FollowKind
}

// LinkExtractor returns the links of a page and decides which to follow.
// pageURL is the normalized requested URL; baseURL is the URL the page was
// served from after redirects, which relative links resolve against.
type LinkExtractor func(pageURL, baseURL string, body []byte) ([]Link, error)

// Limits bound a crawl run (T2-9, T2-10): the most crawl URLs it may hold,
// seeds included, and the deepest level it follows links to (seeds are 0).
type Limits struct {
	MaxPages int
	MaxDepth int
}

// Errors returned by Site.CheckURL and Site.CheckFetch.
var (
	ErrURLNotAllowed = errors.New("URL does not belong to the site")
	ErrFetchDisabled = errors.New("fetching is disabled for this site")
	// ErrOutOfScope: the URL is on the site's origin but outside the pages
	// the site may request (Site.InScope, D-76).
	ErrOutOfScope = errors.New("URL is outside the site's crawl scope")
	// ErrPilotRefused: a pilot-only site's request was refused by its pilot
	// stage (none configured, URL not authorized, budget used up), D-77.
	ErrPilotRefused = errors.New("refused by the pilot request budget")
)

// Site is one crawlable website.
type Site struct {
	// Name identifies the site, e.g. "bips".
	Name string
	// Scheme is the only allowed URL scheme ("https", or "http" for local test servers).
	Scheme string
	// Host is the only allowed host, in normalized form: lowercase, plus the
	// port when it is not the scheme's default (e.g. "bips.dev", "127.0.0.1:54321").
	Host string
	// Method is how pages are fetched.
	Method FetchMethod
	// RenderWait is the CSS selector of an element that exists only once a
	// page has been rendered. Required for FetchBrowser sites, which are
	// read when it appears; unused for others.
	RenderWait string
	// RenderClick, for browser sites, is the CSS selector of an in-page
	// button that reveals more of the content (for example "Read more"). If
	// the rendered page has it, it is clicked once after RenderWait matched,
	// and the DOM is read once RenderClickWait matches. Pages without it are
	// read as they are. Both or neither are set.
	RenderClick     string
	RenderClickWait string
	// RenderSettle, for browser sites, makes the browser wait after
	// RenderWait (and after RenderClickWait) until no request of the page has
	// been in flight for this long, so content loaded by later requests is in
	// the DOM before it is read. 0 reads the page as soon as the selector
	// matches.
	RenderSettle time.Duration
	// RenderMaxRequests, for browser sites, bounds the requests one page may
	// make besides itself (scripts and data). 0 means
	// DefaultRenderMaxRequests. It also bounds a scope-mode request budget
	// (MaxCrawlRequests).
	RenderMaxRequests int
	// RenderTimeout, for browser sites, is the shortest render bound the
	// site needs (its requests share the rate limit). A browser fetcher with
	// a shorter RENDER_TIMEOUT refuses the site before any network access.
	// 0 means no requirement.
	RenderTimeout time.Duration
	// TLSHandshakeTimeout bounds the TLS handshake of each connection to the
	// site; the whole fetch's bound grows by the time it adds over the
	// fetcher's default (D-82). 0 means the default (10 s). A browser
	// site's RenderTimeout must leave room for one handshake this slow.
	TLSHandshakeTimeout time.Duration
	// FetchEnabled allows network requests to this site. It is false for every
	// real site until live crawling is explicitly authorized (D-27, D-32,
	// D-49). Tests enable it for local servers.
	FetchEnabled bool
	// Local marks a site served by a local test server or the Compose demo
	// fixture server, never a real website. Only local sites may be fetched
	// without a crawler contact; every other site needs CRAWLER_CONTACT, so a
	// site that is not marked fails closed (D-33, D-50). Validate accepts it
	// only for loopback, "localhost", single-label (Docker service) and
	// ".test" hosts.
	Local bool
	// Extract turns a fetched page into a document.
	Extract Extractor
	// IsListing reports pages that only lead to other pages, such as an
	// index or a pagination page. They are stored with their raw response
	// and links but no document version (D-44). nil means no listing pages.
	IsListing func(pageURL string) bool
	// InScope, when set, is the site's page scope (D-76): only URLs it
	// accepts (normalized, on the site's origin) may be requested, checked
	// before any network access for seeds, discovered pages and every
	// redirect target. robots.txt is fetched separately and only at the
	// site's own /robots.txt (CheckRobots). nil means every page of the
	// origin, as for Site A and the local fixture sites.
	InScope func(pageURL string) bool
	// InResourceScope, for browser sites, says which same-origin GET
	// scripts and data requests a rendered page may make (CheckResource).
	// It is separate from InScope, which bounds pages: a page's scripts and
	// data files are not pages and must never be refused by the page
	// scope, nor may a resource rule let a page be crawled. nil means every
	// URL of the origin, as for the local test sites.
	InResourceScope func(resourceURL string) bool
	// CacheableScript, for browser sites, matches the URL paths of scripts
	// the browser fetcher may reuse within one crawl (D-84): content-hashed
	// build files whose name changes with their content. A match only makes
	// a script a candidate: the response's own headers must allow caching,
	// and a reused script must still be fresh and pass every check but the
	// send. It must be anchored (^/ ... $). nil means nothing is reused.
	CacheableScript *regexp.Regexp
	// RequireRobotsTxt makes a valid robots.txt a precondition: HTTP 2xx
	// with a text/plain body that is not HTML. Anything else (a 404, an HTML
	// page served for /robots.txt, another content type) refuses every page
	// of the site; a 401/403 still stops it and a 429/5xx is still
	// temporary. false keeps RFC 9309's default, where a 4xx allows all.
	RequireRobotsTxt bool
	// StopOnFirstServerError (D-81): a single 429 or 5xx response to any
	// request of the site (robots.txt, a page, a script or a data file)
	// stops the site at once, instead of ThrottleThreshold consecutive ones
	// (D-51). For browser sites, whose script and data responses are not
	// stored where the pilot watchdog could see them. 401, 403, 407, 451,
	// 511, challenges and long Retry-After values stop every site at once
	// already.
	StopOnFirstServerError bool
	// PilotOnly (D-77): every request to the site (robots.txt, pages,
	// retries) must be released by an explicitly configured pilot stage in
	// Redis (crawlctl pilot-set): only the stage's URLs, at most its budget,
	// atomically with the shared rate limit; redirects are refused. Without
	// a stage nothing is sent (fail closed). false for every site but the
	// production Site C.
	PilotOnly bool
	// Links extracts a page's links. nil means links are neither stored nor followed.
	Links LinkExtractor
	// Limits apply when a submission gives none. Zero values fall back to
	// the submission defaults.
	Limits Limits
	// RateInterval is the minimum time between two requests to the site's
	// host, shared by all workers (POL-2, D-47). A fetcher with a rate
	// limiter refuses a site without one.
	RateInterval time.Duration
}

// Validate checks that the site definition is complete and consistent.
func (s Site) Validate() error {
	var errs []error
	if s.Name == "" {
		errs = append(errs, errors.New("name is empty"))
	}
	if s.Scheme != "https" && s.Scheme != "http" {
		errs = append(errs, fmt.Errorf("scheme %q must be http or https", s.Scheme))
	}
	if s.Host == "" {
		errs = append(errs, errors.New("host is empty"))
	} else if s.Scheme != "" {
		if !isNormalizedHost(s.Scheme, s.Host) {
			errs = append(errs, fmt.Errorf("host %q is not a normalized host[:port]", s.Host))
		} else if s.Local && !isLocalHost(s.Host) {
			errs = append(errs, fmt.Errorf("host %q is not a local host, so the site cannot be marked local", s.Host))
		}
	}
	switch s.Method {
	case FetchHTTP:
		if s.RenderWait != "" || s.RenderClick != "" || s.RenderClickWait != "" {
			errs = append(errs, errors.New("render selectors set for a plain-HTTP site"))
		}
		if s.RenderSettle != 0 || s.RenderMaxRequests != 0 || s.RenderTimeout != 0 || s.InResourceScope != nil || s.CacheableScript != nil {
			errs = append(errs, errors.New("render settings or a resource scope set for a plain-HTTP site"))
		}
	case FetchBrowser:
		if strings.TrimSpace(s.RenderWait) == "" {
			errs = append(errs, errors.New("browser site needs a render wait selector"))
		}
		if s.RenderSettle < 0 || s.RenderMaxRequests < 0 || s.RenderTimeout < 0 {
			errs = append(errs, errors.New("negative render settle, request limit or timeout"))
		}
		if need := time.Duration(s.renderMaxRequests())*s.RateInterval + s.TLSHandshakeTimeout; s.RenderTimeout > 0 && s.RenderTimeout < need {
			errs = append(errs, fmt.Errorf("render timeout %v is shorter than %d requests at %v plus one TLS handshake of %v",
				s.RenderTimeout, s.renderMaxRequests(), s.RateInterval, s.TLSHandshakeTimeout))
		}
		if (strings.TrimSpace(s.RenderClick) == "") != (strings.TrimSpace(s.RenderClickWait) == "") {
			errs = append(errs, errors.New("render click and render click wait selectors go together"))
		}
		if p := s.CacheableScript; p != nil && (!strings.HasPrefix(p.String(), "^/") || !strings.HasSuffix(p.String(), "$")) {
			errs = append(errs, fmt.Errorf("cacheable script pattern %q must be anchored: ^/...$", p.String()))
		}
	default:
		errs = append(errs, fmt.Errorf("unsupported fetch method %q", s.Method))
	}
	if s.Extract == nil {
		errs = append(errs, errors.New("extractor is missing"))
	}
	if s.IsListing != nil && s.Links == nil {
		errs = append(errs, errors.New("listing pages need a link extractor"))
	}
	if s.Limits.MaxPages < 0 || s.Limits.MaxDepth < 0 {
		errs = append(errs, fmt.Errorf("negative limits %+v", s.Limits))
	}
	if s.RateInterval < 0 {
		errs = append(errs, fmt.Errorf("negative rate interval %v", s.RateInterval))
	}
	if s.TLSHandshakeTimeout < 0 {
		errs = append(errs, fmt.Errorf("negative TLS handshake timeout %v", s.TLSHandshakeTimeout))
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("site %q: %w", s.Name, err)
	}
	return nil
}

// isNormalizedHost reports whether host is exactly the host[:port] that
// urlnorm produces for scheme://host/, with nothing else (path, userinfo) in it.
func isNormalizedHost(scheme, host string) bool {
	origin := scheme + "://" + host + "/"
	norm, err := urlnorm.Normalize(origin)
	if err != nil || norm != origin {
		return false
	}
	u, err := url.Parse(norm)
	return err == nil && u.Host == host && u.Path == "/"
}

// isLocalHost reports whether a normalized host[:port] can only be a local
// server: a loopback IP, "localhost" or a name under it, a single-label name
// (a Docker Compose service such as "fixture-server") or a name under the
// reserved ".test" domain (RFC 2606). Public hosts such as "bips.dev" are not.
func isLocalHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".test") || !strings.Contains(host, ".")
}

// NeedsContact reports whether fetching the site requires a crawler
// contact: it can be fetched and is not a local server (D-50).
func (s Site) NeedsContact() bool { return s.FetchEnabled && !s.Local }

// CheckURL normalizes raw and checks that it uses the site's scheme and host.
// It returns the normalized URL.
func (s Site) CheckURL(raw string) (string, error) {
	norm, err := urlnorm.Normalize(raw)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(norm)
	if err != nil {
		return "", fmt.Errorf("parsing normalized URL %q: %w", norm, err)
	}
	if u.Scheme != s.Scheme || u.Host != s.Host {
		return "", fmt.Errorf("%w: %q is not on %s://%s (site %q)", ErrURLNotAllowed, norm, s.Scheme, s.Host, s.Name)
	}
	return norm, nil
}

// CheckFetch is CheckURL plus the live-fetch gate: it fails with
// ErrFetchDisabled when the site must not be contacted.
func (s Site) CheckFetch(raw string) (string, error) {
	norm, err := s.CheckURL(raw)
	if err != nil {
		return "", err
	}
	if !s.FetchEnabled {
		return "", fmt.Errorf("%w: %q (site %q)", ErrFetchDisabled, norm, s.Name)
	}
	return norm, nil
}

// CheckPage is CheckFetch plus the site's page scope (InScope, D-76): the
// check for every page request, seed and page redirect. It fails with
// ErrOutOfScope for a URL on the origin that the site may not request.
func (s Site) CheckPage(raw string) (string, error) {
	norm, err := s.CheckFetch(raw)
	if err != nil {
		return "", err
	}
	if !s.PageInScope(norm) {
		return "", fmt.Errorf("%w: %q (site %q)", ErrOutOfScope, norm, s.Name)
	}
	return norm, nil
}

// PageInScope reports whether the normalized URL norm, already on the
// site's origin, is inside the site's page scope.
func (s Site) PageInScope(norm string) bool { return s.InScope == nil || s.InScope(norm) }

// CheckResource is CheckFetch plus the site's resource scope
// (InResourceScope): the check for every script and data request a
// rendered page makes, and for their redirects. It never applies the page
// scope. It fails with ErrOutOfScope for a URL on the origin that the site's
// pages may not load.
func (s Site) CheckResource(raw string) (string, error) {
	norm, err := s.CheckFetch(raw)
	if err != nil {
		return "", err
	}
	if s.InResourceScope != nil && !s.InResourceScope(norm) {
		return "", fmt.Errorf("%w: resource %q (site %q)", ErrOutOfScope, norm, s.Name)
	}
	return norm, nil
}

// DefaultRenderMaxRequests is the requests a rendered page may make besides
// itself when the site sets no RenderMaxRequests.
const DefaultRenderMaxRequests = 50

func (s Site) renderMaxRequests() int {
	if s.RenderMaxRequests > 0 {
		return s.RenderMaxRequests
	}
	return DefaultRenderMaxRequests
}

// PageRequests is the most requests one page of the site may cause: 1 for a
// plain-HTTP site, 1 plus its render request limit for a browser site.
func (s Site) PageRequests() int {
	if s.Method == FetchBrowser {
		return 1 + s.renderMaxRequests()
	}
	return 1
}

// MaxCrawlRequests is the largest request budget a full-crawl stage may
// have (D-78): robots.txt plus PageRequests for each of the site's MaxPages.
func (s Site) MaxCrawlRequests() int64 {
	return int64(s.Limits.MaxPages)*int64(s.PageRequests()) + 1
}

// RobotsURL is the site's robots.txt URL.
func (s Site) RobotsURL() string { return s.Scheme + "://" + s.Host + "/robots.txt" }

// CheckRobots is CheckFetch for the robots.txt request and its redirects. A
// site with a page scope may fetch exactly its own /robots.txt, so the
// robots.txt path can never be used to request another page; for other
// sites any URL on the origin is accepted, as before.
func (s Site) CheckRobots(raw string) (string, error) {
	norm, err := s.CheckFetch(raw)
	if err != nil {
		return "", err
	}
	if s.InScope != nil && norm != s.RobotsURL() {
		return "", fmt.Errorf("%w: robots.txt request for %q (site %q)", ErrOutOfScope, norm, s.Name)
	}
	return norm, nil
}

// Registry is a fixed set of sites with distinct names and origins.
type Registry struct {
	sites []Site
}

// NewRegistry validates the sites and returns a registry of them.
func NewRegistry(list ...Site) (*Registry, error) {
	names := make(map[string]bool, len(list))
	origins := make(map[string]bool, len(list))
	for _, s := range list {
		if err := s.Validate(); err != nil {
			return nil, err
		}
		origin := s.Scheme + "://" + s.Host
		if names[s.Name] {
			return nil, fmt.Errorf("duplicate site name %q", s.Name)
		}
		if origins[origin] {
			return nil, fmt.Errorf("duplicate site origin %q", origin)
		}
		names[s.Name], origins[origin] = true, true
	}
	return &Registry{sites: append([]Site(nil), list...)}, nil
}

// ErrContactRequired means a real site can be fetched but no crawler
// contact is configured.
var ErrContactRequired = errors.New("CRAWLER_CONTACT is required to fetch a real site (D-33)")

// RequireContact fails closed when any site that is not local has fetching
// enabled and contact is empty. The worker calls it at startup and logs a
// warning; the fetcher refuses every request to such a site (D-50, D-54).
func (r *Registry) RequireContact(contact string) error {
	if strings.TrimSpace(contact) != "" {
		return nil
	}
	var names []string
	for _, s := range r.sites {
		if s.NeedsContact() {
			names = append(names, fmt.Sprintf("%s (%s://%s)", s.Name, s.Scheme, s.Host))
		}
	}
	if len(names) > 0 {
		return fmt.Errorf("%w: fetching is enabled for %s", ErrContactRequired, strings.Join(names, ", "))
	}
	return nil
}

// Sites returns the registered sites in registration order.
func (r *Registry) Sites() []Site {
	return append([]Site(nil), r.sites...)
}

// Lookup returns the site with the given name.
func (r *Registry) Lookup(name string) (Site, bool) {
	for _, s := range r.sites {
		if s.Name == name {
			return s, true
		}
	}
	return Site{}, false
}

// ForURL returns the site that raw belongs to, and raw's normalized form.
func (r *Registry) ForURL(raw string) (Site, string, error) {
	norm, err := urlnorm.Normalize(raw)
	if err != nil {
		return Site{}, "", err
	}
	for _, s := range r.sites {
		if _, err := s.CheckURL(norm); err == nil {
			return s, norm, nil
		}
	}
	return Site{}, "", fmt.Errorf("%w: no registered site for %q", ErrURLNotAllowed, norm)
}
