// Package submit validates and records new crawl runs. It is used by
// crawlctl now and by the API's POST /crawls later.
package submit

import (
	"context"
	"errors"
	"fmt"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

// Bounds of one submission.
const (
	MaxURLs     = 1000
	MaxMaxPages = 100000
	MaxMaxDepth = 20
	// DefaultMaxPages applies when neither the submission nor the site sets a page limit.
	DefaultMaxPages = 100
	// SiteDefault in Options.MaxPages or Options.MaxDepth selects the site's limit.
	SiteDefault = -1
)

// Options are the submitter's choices for a crawl run.
type Options struct {
	Mode     string // "" means full
	MaxPages int    // SiteDefault, or 1..MaxMaxPages
	MaxDepth int    // SiteDefault, or 0..MaxMaxDepth
	// RecheckKnown: an incremental crawl that also requests every page the
	// site already has a document for (D-73). Off unless explicitly asked.
	RecheckKnown bool
}

// Defaults uses the site's limits and a full crawl.
func Defaults() Options {
	return Options{Mode: store.ModeFull, MaxPages: SiteDefault, MaxDepth: SiteDefault}
}

// Resolve returns the crawl options for site and a number of seed URLs.
func (o Options) Resolve(site sites.Site, seeds int) (store.CrawlOptions, error) {
	c := store.CrawlOptions{Mode: o.Mode, MaxPages: o.MaxPages, MaxDepth: o.MaxDepth, RecheckKnown: o.RecheckKnown}
	if c.Mode == "" {
		c.Mode = store.ModeFull
	}
	if c.MaxPages == SiteDefault {
		c.MaxPages = site.Limits.MaxPages
		if c.MaxPages == 0 {
			c.MaxPages = DefaultMaxPages
		}
		c.MaxPages = max(c.MaxPages, seeds)
	}
	if c.MaxDepth == SiteDefault {
		c.MaxDepth = site.Limits.MaxDepth
	}
	if c.MaxPages < 1 || c.MaxPages > MaxMaxPages {
		return store.CrawlOptions{}, fmt.Errorf("max pages %d must be from 1 to %d", c.MaxPages, MaxMaxPages)
	}
	if c.MaxDepth < 0 || c.MaxDepth > MaxMaxDepth {
		return store.CrawlOptions{}, fmt.Errorf("max depth %d must be from 0 to %d", c.MaxDepth, MaxMaxDepth)
	}
	if err := c.Validate(seeds); err != nil {
		return store.CrawlOptions{}, err
	}
	return c, nil
}

// Store is the part of *store.Store submission uses.
type Store interface {
	CreateCrawlWithURLs(ctx context.Context, site string, urls []string, opts store.CrawlOptions) (int64, []int64, error)
	ActiveSiteStop(ctx context.Context, site string) (store.SiteStop, bool, error)
}

// ErrSiteStopped means the site has an active stop: no new crawl is
// accepted until a person resumes it (D-51).
var ErrSiteStopped = errors.New("site is stopped")

// Validate normalizes the URLs and checks that they all belong to one site
// whose fetching is enabled (D-27: submission refuses what the worker would
// refuse). It returns the site name and the normalized URLs in input order.
func Validate(registry *sites.Registry, raw []string) (sites.Site, []string, error) {
	if len(raw) == 0 {
		return sites.Site{}, nil, errors.New("no URLs given")
	}
	if len(raw) > MaxURLs {
		return sites.Site{}, nil, fmt.Errorf("%d URLs given; at most %d per crawl", len(raw), MaxURLs)
	}
	var site sites.Site
	urls := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for i, r := range raw {
		s, norm, err := registry.ForURL(r)
		if err != nil {
			return sites.Site{}, nil, err
		}
		if i == 0 {
			site = s
		} else if s.Name != site.Name {
			return sites.Site{}, nil, fmt.Errorf("%q belongs to site %q, but this crawl is for %q: submit one site per crawl", r, s.Name, site.Name)
		}
		if _, err := s.CheckFetch(norm); err != nil {
			return sites.Site{}, nil, err
		}
		if seen[norm] {
			return sites.Site{}, nil, fmt.Errorf("%q is listed twice (normalized: %s)", r, norm)
		}
		seen[norm] = true
		urls = append(urls, norm)
	}
	return site, urls, nil
}

// Crawl validates the URLs and options and records a crawl run with all its
// seed URLs in one transaction, so the dispatcher never sees a partially
// submitted crawl. It returns the crawl ID, the seed crawl URL IDs and the
// options the crawl was recorded with.
func Crawl(ctx context.Context, st Store, registry *sites.Registry, raw []string, o Options) (int64, []int64, sites.Site, store.CrawlOptions, error) {
	site, urls, err := Validate(registry, raw)
	if err != nil {
		return 0, nil, sites.Site{}, store.CrawlOptions{}, err
	}
	opts, err := o.Resolve(site, len(urls))
	if err != nil {
		return 0, nil, sites.Site{}, store.CrawlOptions{}, err
	}
	stop, stopped, err := st.ActiveSiteStop(ctx, site.Name)
	if err != nil {
		return 0, nil, sites.Site{}, store.CrawlOptions{}, err
	}
	if stopped {
		return 0, nil, sites.Site{}, store.CrawlOptions{}, fmt.Errorf("%w: %q since %s (%s): %s; resume it first",
			ErrSiteStopped, site.Name, stop.StoppedAt.UTC().Format("2006-01-02T15:04:05Z"), stop.Kind, stop.Reason)
	}
	crawlID, ids, err := st.CreateCrawlWithURLs(ctx, site.Name, urls, opts)
	if err != nil {
		return 0, nil, sites.Site{}, store.CrawlOptions{}, fmt.Errorf("recording crawl: %w", err)
	}
	return crawlID, ids, site, opts, nil
}
