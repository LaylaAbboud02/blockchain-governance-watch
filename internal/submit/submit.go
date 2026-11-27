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

// MaxURLs bounds one submission.
const MaxURLs = 1000

// Store is the part of *store.Store submission uses.
type Store interface {
	CreateCrawlWithURLs(ctx context.Context, site string, urls []string, opts store.CrawlOptions) (int64, []int64, error)
}

// Validate normalizes the URLs and checks that they all belong to one site
// whose fetching is enabled (D-27: submission refuses what the worker would
// refuse). It returns the site name and the normalized URLs in input order.
func Validate(registry *sites.Registry, raw []string) (string, []string, error) {
	if len(raw) == 0 {
		return "", nil, errors.New("no URLs given")
	}
	if len(raw) > MaxURLs {
		return "", nil, fmt.Errorf("%d URLs given; at most %d per crawl", len(raw), MaxURLs)
	}
	var site sites.Site
	urls := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for i, r := range raw {
		s, norm, err := registry.ForURL(r)
		if err != nil {
			return "", nil, err
		}
		if i == 0 {
			site = s
		} else if s.Name != site.Name {
			return "", nil, fmt.Errorf("%q belongs to site %q, but this crawl is for %q: submit one site per crawl", r, s.Name, site.Name)
		}
		if _, err := s.CheckFetch(norm); err != nil {
			return "", nil, err
		}
		if seen[norm] {
			return "", nil, fmt.Errorf("%q is listed twice (normalized: %s)", r, norm)
		}
		seen[norm] = true
		urls = append(urls, norm)
	}
	return site.Name, urls, nil
}

// Crawl validates the URLs and records a crawl run with all of them in one
// transaction, so the dispatcher never sees a partially submitted crawl.
func Crawl(ctx context.Context, st Store, registry *sites.Registry, raw []string) (crawlID int64, ids []int64, site string, err error) {
	site, urls, err := Validate(registry, raw)
	if err != nil {
		return 0, nil, "", err
	}
	crawlID, ids, err = st.CreateCrawlWithURLs(ctx, site, urls, store.SeedOnly(len(urls)))
	if err != nil {
		return 0, nil, "", fmt.Errorf("recording crawl: %w", err)
	}
	return crawlID, ids, site, nil
}
