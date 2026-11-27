//go:build integration

package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ratelimit"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/submit"
)

// checkSpacing fails if two requests reached the server closer together than
// the site's interval, minus the limiter's late tolerance and some jitter.
func checkSpacing(t *testing.T, hits []time.Time, interval time.Duration) {
	t.Helper()
	for k := 1; k < len(hits); k++ {
		if gap := hits[k].Sub(hits[k-1]); gap < interval-ratelimit.LateTolerance-10*time.Millisecond {
			t.Errorf("requests %d and %d arrived %v apart, want at least %v", k-1, k, gap, interval)
		}
	}
}

// TestSiteAPracticeRun rehearses the live Site A crawl on a local server
// with the production bips.dev definition (limits, link rules, 1 request/s)
// and the real robots.txt checker and shared limiter: a full crawl from the
// home page discovers exactly the three BIPs, then an incremental crawl gets
// HTTP 304 for every page and creates no new version.
func TestSiteAPracticeRun(t *testing.T) {
	p := newPipeline(t, options{workers: 2, dispatch: true, practice: true})
	pages, err := bips.DemoPages()
	if err != nil {
		t.Fatal(err)
	}
	etags := map[string]string{}
	for path, body := range pages {
		sum := sha256.Sum256(body)
		etags[path] = `W/"` + hex.EncodeToString(sum[:8]) + `"`
		p.practice.setValidated(path, body, etags[path], "Thu, 26 Nov 2026 13:37:00 GMT")
	}
	p.practice.setPage("/robots.txt", []byte(bips.RecordedRobotsTxt))

	// Full crawl from the seed, with the site's own limits.
	crawlID, _, site, opts, err := submit.Crawl(bgctx, p.store, p.registry, []string{p.practice.url("/")}, submit.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	if site.Name != practiceSiteName || opts != (store.CrawlOptions{Mode: store.ModeFull, MaxPages: 250, MaxDepth: 1}) {
		t.Fatalf("crawl recorded for %s with %+v", site.Name, opts)
	}
	p.waitForCrawl(crawlID)
	want := map[string][2]string{
		"/":     {"0", store.StateDone},
		"/3/":   {"1", store.StateDone},
		"/9/":   {"1", store.StateDone},
		"/173/": {"1", store.StateDone},
	}
	if got := p.crawlURLs(p.practice, crawlID); !reflect.DeepEqual(got, want) {
		t.Fatalf("crawl URLs = %v\nwant %v (the BIPs' own links are depth 2, beyond the limit)", got, want)
	}
	if n := p.count(`SELECT count(*) FROM document_versions`); n != 3 {
		t.Errorf("versions = %d, want 3 (the home page is a listing page)", n)
	}
	if n := p.count(`SELECT count(*) FROM fetches WHERE status_code = 200 AND etag IS NOT NULL`); n != 4 {
		t.Errorf("200 fetches with an ETag = %d, want 4", n)
	}
	if n := p.count(`SELECT count(*) FROM page_links pl JOIN pages pg ON pg.id = pl.source_page_id
		WHERE pg.url = $1`, p.practice.url("/9/")); n == 0 {
		t.Error("BIP 9's links were not recorded")
	}
	if n := p.practice.hitCount("/robots.txt"); n != 1 {
		t.Errorf("robots.txt fetched %d times, want 1", n)
	}
	for path := range want {
		if n := p.practice.hitCount(path); n != 1 {
			t.Errorf("%s fetched %d times, want 1", path, n)
		}
	}
	checkSpacing(t, p.practice.allHits(), bips.RateInterval)

	// Incremental crawl: every page answers 304 to its stored validators.
	incID, _ := p.crawlMode(p.practice, store.ModeIncremental, submit.SiteDefault, submit.SiteDefault, "/")
	p.waitForCrawl(incID)
	if got := p.crawlURLs(p.practice, incID); !reflect.DeepEqual(got, want) {
		t.Fatalf("incremental crawl URLs = %v\nwant %v", got, want)
	}
	if n := p.count(`SELECT count(*) FROM fetches WHERE status_code = 304`); n != 4 {
		t.Errorf("304 fetches = %d, want 4", n)
	}
	if n := p.count(`SELECT count(*) FROM document_versions`); n != 3 {
		t.Errorf("versions = %d after the incremental crawl, want still 3", n)
	}
	for path, etag := range etags {
		if got := lastHeader(t, p.practice, path, "If-None-Match"); got != etag {
			t.Errorf("%s: If-None-Match = %q, want %q", path, got, etag)
		}
	}
	if n := p.practice.hitCount("/robots.txt"); n != 1 {
		t.Errorf("robots.txt fetched %d times, want 1 (cached)", n)
	}
	checkSpacing(t, p.practice.allHits(), bips.RateInterval)
}
