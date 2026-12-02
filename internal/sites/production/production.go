// Package production lists the sites the services know (D-26). It is the
// only registry the worker and crawlctl use; tests build their own.
package production

import (
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bitcointalk"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/forkcast"
)

// Demo fixture site (D-38): the Compose "fixture-server" service serves a
// synthetic home page and the saved, licensed BIP fixtures on the internal
// Docker network. It is the only local site, and only for this exact origin.
const (
	DemoFixtureName   = "bips-fixtures"
	DemoFixtureScheme = "http"
	DemoFixtureHost   = "fixture-server:8080"
	// DemoFixtureSeedURL is the practice run's seed, the counterpart of
	// bips.SeedURL: the home page, from which the three BIPs are discovered.
	DemoFixtureSeedURL = DemoFixtureScheme + "://" + DemoFixtureHost + "/"
	// DemoFixtureRateInterval allows 20 requests per second to the local fixture server.
	DemoFixtureRateInterval = 50 * time.Millisecond
)

// DemoFixtureSite returns the local demo site: a practice copy of Site A. It
// uses the BIPs adapter, link rules, listing home page and crawl limits, so a
// crawl from DemoFixtureSeedURL behaves like a crawl from bips.SeedURL; only
// the origin, the Local flag and the faster rate differ.
func DemoFixtureSite() sites.Site {
	return sites.Site{
		Name:         DemoFixtureName,
		Scheme:       DemoFixtureScheme,
		Host:         DemoFixtureHost,
		Method:       sites.FetchHTTP,
		FetchEnabled: true,
		// A local container: may be fetched without CRAWLER_CONTACT (D-50).
		Local:     true,
		Extract:   bips.Extract,
		IsListing: bips.IsListing,
		Links:     bips.Links,
		// Site A's limits: from the home page (depth 0) to the BIPs it
		// links to (depth 1). The BIPs' own links are depth 2 and not
		// crawled. Seeding a BIP page directly needs -max-depth 0, since
		// the fixture server does not serve the BIPs it links to.
		Limits: sites.Limits{MaxPages: bips.DefaultMaxPages, MaxDepth: bips.DefaultMaxDepth},
		// A local container: fast, but still limited like every site.
		RateInterval: DemoFixtureRateInterval,
	}
}

// Local benchmark site (D-72): the Compose "bench-server" service (profile
// "bench") serves internal/benchsite's synthetic pages on the internal
// Docker network. Local, and only for this exact origin.
const (
	BenchName   = "bench-fixtures"
	BenchScheme = "http"
	BenchHost   = "bench-server:8080"
	// BenchSeedURL is the benchmark crawl's seed: the home page listing
	// every synthetic page.
	BenchSeedURL = BenchScheme + "://" + BenchHost + "/"
	// BenchRateInterval allows 200 requests per second, shared by all
	// workers: permissive enough not to cap the 1/2/4-worker benchmark,
	// but the shared limiter still applies to every request (D-72).
	BenchRateInterval = 5 * time.Millisecond
	// BenchMaxPages covers the home page and the 600 default pages.
	BenchMaxPages = 1000
)

// BenchSite returns the local benchmark site: Site A's adapter, link rules
// and depth over the synthetic benchmark pages. Only the origin, the Local
// flag, the page limit and the permissive rate differ from Site A.
func BenchSite() sites.Site {
	return sites.Site{
		Name:         BenchName,
		Scheme:       BenchScheme,
		Host:         BenchHost,
		Method:       sites.FetchHTTP,
		FetchEnabled: true,
		Local:        true,
		Extract:      bips.Extract,
		IsListing:    bips.IsListing,
		Links:        bips.Links,
		Limits:       sites.Limits{MaxPages: BenchMaxPages, MaxDepth: bips.DefaultMaxDepth},
		RateInterval: BenchRateInterval,
	}
}

// Local synthetic Forkcast site (D-85): the Compose "forkcast-fixture"
// service (profile "demo") serves forkcast.SyntheticArchive, invented calls
// with no real transcript, on the internal Docker network, so the browser
// worker container can be exercised without any request to forkcast.org.
// Local, and only for this exact origin.
const (
	ForkcastFixtureName   = "forkcast-fixtures"
	ForkcastFixtureScheme = "http"
	ForkcastFixtureHost   = "forkcast-fixture:8080"
	// ForkcastFixtureSeedURL is the practice crawl's seed: the calls listing.
	ForkcastFixtureSeedURL = ForkcastFixtureScheme + "://" + ForkcastFixtureHost + forkcast.ListPath
	// ForkcastFixtureRateInterval allows 20 requests per second to the local server.
	ForkcastFixtureRateInterval = 50 * time.Millisecond
	// ForkcastFixtureRenderTimeout fits under the Compose default
	// RENDER_TIMEOUT (60s), which Site B's own bound (D-80) does not.
	ForkcastFixtureRenderTimeout = 30 * time.Second
	// ForkcastFixtureTLSHandshakeTimeout scales Site B's handshake allowance
	// (D-82) down like the rate, as the e2e practice copy does; the local
	// server is plain HTTP, so it only enters the render-bound check.
	ForkcastFixtureTLSHandshakeTimeout = 5 * time.Second
)

// ForkcastFixtureSite returns the local practice copy of Site B: the
// production definition (SiteB) with every safeguard kept (browser method,
// pilot-only budget, valid robots.txt required, page and resource scopes,
// per-page request limit, stop on the first 429/5xx, limits). Only the
// origin, the Local flag, the faster rate, and a render bound and handshake
// allowance to match, differ.
func ForkcastFixtureSite() sites.Site {
	s := SiteB()
	s.Name, s.Scheme, s.Host = ForkcastFixtureName, ForkcastFixtureScheme, ForkcastFixtureHost
	s.Local = true
	s.RateInterval = ForkcastFixtureRateInterval
	s.RenderTimeout = ForkcastFixtureRenderTimeout
	s.TLSHandshakeTimeout = ForkcastFixtureTLSHandshakeTimeout
	return s
}

// SiteA returns bips.dev with fetching enabled (Checkpoint E2, D-49, D-54).
// Only this production registry enables it: bips.Site() stays disabled, so
// tests that use that definition can never reach bips.dev. Every request
// still needs CRAWLER_CONTACT and the site-wide stop, and goes through
// robots.txt and the shared 1 request/s limit; a live crawl is only started
// after explicit authorization (docs/compliance.md).
func SiteA() sites.Site {
	s := bips.Site()
	s.FetchEnabled = true
	return s
}

// SiteC returns bitcointalk.org board 6 (D-61) with fetching enabled
// (D-75, enablement authorized by the user on 2026-11-30 after the senior
// compliance review; docs/compliance.md). Only this production registry
// enables it: bitcointalk.Site() stays disabled, so tests built on it can
// never reach bitcointalk.org. Scope, limits and politeness are unchanged:
// board 6 listing pages and the first page of each topic, 600 pages, depth
// 1, one request every 2 s shared by all workers, robots.txt before every
// request, CRAWLER_CONTACT required, and the site-wide stop. Enabling is not
// a crawl authorization: every live crawl, the pilot included, needs its
// own explicit authorization.
func SiteC() sites.Site {
	s := bitcointalk.Site()
	s.FetchEnabled = true
	// Pilot-only (D-77): every request needs an explicitly configured pilot
	// stage (crawlctl pilot-set) with its URLs and request budget, released
	// atomically by the shared limiter; redirects are refused. Lifting it
	// for a full crawl is a separate, reviewed change.
	s.PilotOnly = true
	return s
}

// SiteB returns Forkcast's AllCoreDevs calls (D-79), rendered in the
// headless browser, with fetching enabled and pilot-only (D-77, D-78):
// every request, robots.txt, pages, scripts and data files alike, must be
// released by an explicitly configured scope-mode stage (crawlctl pilot-set
// -scope) within its budget, so nothing is sent without an authorization.
// Unchanged from forkcast.Site(): a valid plain-text robots.txt is required
// at runtime, only the listing and ACD call pages are pages, only /_astro/
// scripts and ACD call artifacts are resources, one request every 2 s
// shared by all workers, CRAWLER_CONTACT and the site-wide stop. forkcast.Site()
// stays disabled, so tests built on it can never reach forkcast.org.
// GovTool (the former Site B) stays unregistered (D-60).
func SiteB() sites.Site {
	s := forkcast.Site()
	s.FetchEnabled = true
	s.PilotOnly = true
	return s
}

// Registry returns the production site registry: bips.dev (SiteA),
// Forkcast (SiteB), bitcointalk.org board 6 (SiteC), the local demo fixture
// site, the local benchmark site and the local synthetic Forkcast site.
func Registry() (*sites.Registry, error) {
	return sites.NewRegistry(SiteA(), SiteB(), SiteC(), DemoFixtureSite(), BenchSite(), ForkcastFixtureSite())
}
