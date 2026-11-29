package fetch

import (
	"context"
	"fmt"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
)

// PageFetcher fetches a page of a site. *Fetcher implements it for plain-HTTP
// sites and the browser fetcher (package browser) for headless-browser sites.
type PageFetcher interface {
	FetchWith(ctx context.Context, site sites.Site, rawURL string, o FetchOptions) (*Result, error)
}

// Methods sends each fetch to the fetcher of the site's fetch method (T2-3),
// so only sites configured for the browser are rendered in it (T2-4). A
// site whose method has no fetcher is refused before any network access.
type Methods map[sites.FetchMethod]PageFetcher

// FetchWith implements PageFetcher.
func (m Methods) FetchWith(ctx context.Context, site sites.Site, rawURL string, o FetchOptions) (*Result, error) {
	f, ok := m[site.Method]
	if !ok || f == nil {
		return nil, &Error{Kind: KindRefused, URL: rawURL,
			Err: fmt.Errorf("no fetcher configured for fetch method %q (site %q)", site.Method, site.Name)}
	}
	return f.FetchWith(ctx, site, rawURL, o)
}
