// Package production lists the sites the services know (D-26). It is the
// only registry the worker and crawlctl use; tests build their own.
package production

import (
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bitcointalk"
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

// SiteC returns bitcointalk.org board 6 (D-61) with fetching DISABLED. It
// is registered so the services and crawlctl know the site (status,
// stop-site), but the fetcher refuses it before any network access and
// crawlctl submit refuses it. Enabling it is its own reviewed change, after
// the compliance checklist and explicit approval (docs/compliance.md); it
// does not authorize a crawl.
func SiteC() sites.Site {
	return bitcointalk.Site()
}

// Registry returns the production site registry: bips.dev (SiteA),
// bitcointalk.org board 6 (SiteC, disabled) and the local demo fixture site.
// Site B is added with its adapter.
func Registry() (*sites.Registry, error) {
	return sites.NewRegistry(SiteA(), SiteC(), DemoFixtureSite())
}
