// Package production lists the sites the services know (D-26). It is the
// only registry the worker and crawlctl use; tests build their own.
package production

import (
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
)

// Demo fixture site (D-38): the Compose "fixture-server" service serves the
// saved, licensed BIP fixtures on the internal Docker network. It is the only
// site with fetching enabled, and only for this exact origin.
const (
	DemoFixtureName   = "bips-fixtures"
	DemoFixtureScheme = "http"
	DemoFixtureHost   = "fixture-server:8080"
	// DemoFixtureRateInterval allows 20 requests per second to the local fixture server.
	DemoFixtureRateInterval = 50 * time.Millisecond
)

// DemoFixtureSite returns the local demo site. It uses the BIPs adapter, so
// its pages are extracted exactly like bips.dev pages.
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
		// Seed URLs only by default: the fixture server serves just three
		// BIPs, so following their links would only produce 404s. Pass
		// -max-depth to crawlctl to see discovery.
		Limits: sites.Limits{MaxPages: bips.DefaultMaxPages, MaxDepth: 0},
		// A local container: fast, but still limited like every site.
		RateInterval: DemoFixtureRateInterval,
	}
}

// Registry returns the production site registry: bips.dev (fetching
// disabled until live crawling is authorized, D-27) and the local demo
// fixture site. Sites B and C are added with their adapters.
func Registry() (*sites.Registry, error) {
	return sites.NewRegistry(bips.Site(), DemoFixtureSite())
}
