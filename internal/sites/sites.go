// Package sites defines the crawlable sites (D-26). Sites exist only in code:
// no environment variable or flag can add a host or enable fetching.
// Production sites are listed in package sites/production; tests build their
// own sites that point at local httptest servers.
package sites

import (
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/urlnorm"
)

// FetchMethod selects how a site's pages are fetched (T2-3).
type FetchMethod string

// FetchHTTP fetches pages with plain HTTP. A headless-browser method arrives with Site B.
const FetchHTTP FetchMethod = "http"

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
	// FetchEnabled allows network requests to this site. It is false for every
	// real site until robots.txt enforcement, the shared rate limiter, a
	// crawler contact and 429/Retry-After handling exist and live crawling is
	// explicitly authorized (D-27, D-32). Tests enable it for local servers.
	FetchEnabled bool
	// Extract turns a fetched page into a document.
	Extract Extractor
	// IsListing reports pages that only lead to other pages, such as an
	// index or a pagination page. They are stored with their raw response
	// and links but no document version (D-44). nil means no listing pages.
	IsListing func(pageURL string) bool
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
		}
	}
	if s.Method != FetchHTTP {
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
