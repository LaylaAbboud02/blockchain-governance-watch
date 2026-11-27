//go:build integration

package e2e

import (
	"context"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/queue"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/submit"
)

// crawl submits seed paths on a fixture server's site with explicit limits.
func (p *pipeline) crawl(f *fixtureServer, maxPages, maxDepth int, paths ...string) (int64, []int64) {
	p.t.Helper()
	urls := make([]string, len(paths))
	for i, path := range paths {
		urls[i] = f.url(path)
	}
	crawlID, ids, _, _, err := submit.Crawl(context.Background(), p.store, p.registry, urls,
		submit.Options{MaxPages: maxPages, MaxDepth: maxDepth})
	if err != nil {
		p.t.Fatalf("submitting crawl: %v", err)
	}
	return crawlID, ids
}

// crawlURLs returns the crawl's URLs (as paths on f) with their depth and state.
func (p *pipeline) crawlURLs(f *fixtureServer, crawlID int64) map[string][2]string {
	p.t.Helper()
	rows, err := p.pool.Query(context.Background(),
		`SELECT url, depth, state FROM crawl_urls WHERE crawl_id = $1`, crawlID)
	if err != nil {
		p.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string][2]string{}
	for rows.Next() {
		var u, state string
		var depth int
		if err := rows.Scan(&u, &depth, &state); err != nil {
			p.t.Fatal(err)
		}
		out[u[len(f.URL):]] = [2]string{strconv.Itoa(depth), state}
	}
	return out
}

// assertAllTerminal checks that a finished crawl has no pending or queued URL.
func (p *pipeline) assertAllTerminal(crawlID int64) {
	p.t.Helper()
	if n := p.count(`SELECT count(*) FROM crawl_urls WHERE crawl_id = $1 AND state IN ('pending', 'queued')`, crawlID); n != 0 {
		p.t.Errorf("finished crawl %d still has %d pending or queued URLs", crawlID, n)
	}
}

func TestDiscoveryFollowsLinksWithinLimits(t *testing.T) {
	p := newPipeline(t, options{workers: 3, dispatch: true})
	p.fixtures.setPage("/", []byte(`<html><body><nav><a href="/">Home</a> <a href="/about">About</a></nav><ul>
<li><a href="/1">BIP 1</a></li><li><a href="/2/">BIP 2</a></li><li><a href="/003">BIP 3</a></li>
<li><a href="/2">BIP 2 again</a></li><li><a href="/404/">Missing BIP</a></li>
<li><a href="#top">Top</a></li><li><a href="https://example.org/elsewhere">Elsewhere</a></li></ul></body></html>`))
	p.fixtures.setPage("/1/", bipPage(1, `links to <a href="/2">BIP 2</a> and <a href="/5">BIP 5</a>`))
	p.fixtures.setPage("/2/", bipPage(2, "two"))
	p.fixtures.setPage("/3/", bipPage(3, "three"))
	p.fixtures.setPage("/5/", bipPage(5, "five: one level too deep"))

	crawlID, _ := p.crawl(p.fixtures, 50, 1, "/")
	p.waitForCrawl(crawlID)
	p.assertAllTerminal(crawlID)

	got := p.crawlURLs(p.fixtures, crawlID)
	want := map[string][2]string{
		"/":     {"0", "done"},   // listing page
		"/1/":   {"1", "done"},   // "/1" in canonical form
		"/2/":   {"1", "done"},   // linked three times, crawled once
		"/3/":   {"1", "done"},   // "/003" in canonical form
		"/404/": {"1", "failed"}, // dead link
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("crawl URLs =\n%v\nwant\n%v", got, want)
	}
	for path, hits := range map[string]int{"/": 1, "/1/": 1, "/2/": 1, "/3/": 1, "/404/": 1, "/5/": 0, "/about": 0} {
		if n := p.fixtures.hitCount(path); n != hits {
			t.Errorf("%s fetched %d times, want %d", path, n, hits)
		}
	}
	if n := p.count(`SELECT count(*) FROM document_versions`); n != 3 {
		t.Errorf("versions = %d, want 3 (the listing page has none)", n)
	}
	// Every link is stored, internal and external, including ones not crawled.
	var home int64
	if err := p.pool.QueryRow(bgctx, `SELECT id FROM pages WHERE url = $1`, p.fixtures.url("/")).Scan(&home); err != nil {
		t.Fatal(err)
	}
	if n := p.count(`SELECT count(*) FROM page_links WHERE source_page_id = $1`, home); n != 7 {
		t.Errorf("home page links = %d, want 7 (about, 1, 2, 3, 2 again, 404, elsewhere)", n)
	}
	if n := p.count(`SELECT count(*) FROM page_links WHERE source_page_id = $1 AND NOT internal AND target_url = 'https://example.org/elsewhere'`, home); n != 1 {
		t.Errorf("external link not recorded")
	}
	if n := p.count(`SELECT count(*) FROM page_links WHERE target_url = $1`, p.fixtures.url("/5/")); n != 1 {
		t.Errorf("link to the too-deep page not recorded")
	}
}

// TestDiscoveryFromARealBIPFixture crawls the saved BIP 9 page and the BIPs
// it links to (served as generated pages).
func TestDiscoveryFromARealBIPFixture(t *testing.T) {
	p := newPipeline(t, options{workers: 2, dispatch: true})
	pages, err := bips.Fixtures()
	if err != nil {
		t.Fatal(err)
	}
	p.fixtures.setPage("/9/", pages["/9/"])
	linked := []int{16, 34, 65, 66, 68, 112, 113, 141}
	for _, n := range linked {
		p.fixtures.setPage("/"+strconv.Itoa(n)+"/", bipPage(n, "linked from BIP 9"))
	}

	crawlID, _ := p.crawl(p.fixtures, 100, 1, "/9/")
	p.waitForCrawl(crawlID)
	got := p.crawlURLs(p.fixtures, crawlID)
	var paths []string
	for path, v := range got {
		if v[1] != "done" {
			t.Errorf("%s: %v", path, v)
		}
		paths = append(paths, path)
	}
	slices.Sort(paths)
	want := []string{"/9/"}
	for _, n := range linked {
		want = append(want, "/"+strconv.Itoa(n)+"/")
	}
	slices.Sort(want)
	if !reflect.DeepEqual(paths, want) {
		t.Errorf("crawled %v\nwant    %v", paths, want)
	}
	if n := p.count(`SELECT count(*) FROM document_versions`); n != len(want) {
		t.Errorf("versions = %d, want %d", n, len(want))
	}
}

func TestPageLimitHoldsAcrossWorkers(t *testing.T) {
	p := newPipeline(t, options{workers: 4, dispatch: true})
	var home []int
	for n := 1; n <= 30; n++ {
		home = append(home, n)
		p.fixtures.setPage("/"+strconv.Itoa(n)+"/", bipPage(n, "x"))
	}
	p.fixtures.setPage("/", listPage("", home...))

	crawlID, _ := p.crawl(p.fixtures, 10, 1, "/")
	sum := p.waitForCrawl(crawlID)
	p.assertAllTerminal(crawlID)
	if n := p.count(`SELECT count(*) FROM crawl_urls WHERE crawl_id = $1`, crawlID); n != 10 {
		t.Errorf("crawl URLs = %d, want max_pages 10", n)
	}
	if sum.States[store.StateDone] != 10 {
		t.Errorf("states = %v", sum.States)
	}
	fetched := 0
	for n := 1; n <= 30; n++ {
		fetched += p.fixtures.hitCount("/" + strconv.Itoa(n) + "/")
	}
	if fetched != 9 {
		t.Errorf("fetched %d BIP pages, want 9 (10 pages minus the seed)", fetched)
	}
}

func TestPaginationIsFollowedAtTheSameDepth(t *testing.T) {
	p := newPipeline(t, options{workers: 2, dispatch: true, paged: true})
	item := 1
	for page := 1; page <= 5; page++ {
		next := ""
		if page < 5 {
			next = "/list/" + strconv.Itoa(page+1) + "/"
		}
		items := []int{item, item + 1, item + 2}
		for _, n := range items {
			p.paged.setPage("/"+strconv.Itoa(n)+"/", bipPage(n, "item"))
		}
		item += 3
		p.paged.setPage("/list/"+strconv.Itoa(page)+"/", listPage(next, items...))
	}

	// Depth 1 is enough for all 5 listing pages and their 15 items.
	crawlID, _ := p.crawl(p.paged, 100, 1, "/list/1/")
	p.waitForCrawl(crawlID)
	got := p.crawlURLs(p.paged, crawlID)
	if len(got) != 20 {
		t.Fatalf("crawled %d URLs, want 20: %v", len(got), got)
	}
	for path, v := range got {
		wantDepth := "1"
		if len(path) > 5 && path[:6] == "/list/" {
			wantDepth = "0"
		}
		if v != [2]string{wantDepth, "done"} {
			t.Errorf("%s: depth/state %v, want %s done", path, v, wantDepth)
		}
	}
	if n := p.count(`SELECT count(*) FROM document_versions`); n != 15 {
		t.Errorf("versions = %d, want 15 items", n)
	}
}

func TestDuplicateListingRunAddsNothing(t *testing.T) {
	p := newPipeline(t, options{})
	p.fixtures.setPage("/", listPage("", 1, 2, 3))
	_, ids := p.crawl(p.fixtures, 10, 1, "/")
	p.claim() // a task acts only on a queued row (D-52)
	task, _ := queue.NewTask(ids[0])
	for range 3 {
		if err := p.handler.ProcessTask(bgctx, task); err != nil {
			t.Fatal(err)
		}
	}
	if n := p.count(`SELECT count(*) FROM crawl_urls`); n != 4 {
		t.Errorf("crawl URLs = %d, want 4", n)
	}
	if n := p.count(`SELECT count(*) FROM page_links`); n != 3 {
		t.Errorf("page_links = %d, want 3", n)
	}
	if n := p.count(`SELECT count(*) FROM fetches`); n != 1 {
		t.Errorf("fetches = %d, want 1", n)
	}
	if h := p.fixtures.hitCount("/"); h != 1 {
		t.Errorf("listing fetched %d times, want 1", h)
	}
}
