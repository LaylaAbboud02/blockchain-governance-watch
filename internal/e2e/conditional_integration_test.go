//go:build integration

package e2e

import (
	"context"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hibiken/asynq"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ratelimit"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/submit"
)

// crawlMode submits a crawl with an explicit mode and limits.
func (p *pipeline) crawlMode(f *fixtureServer, mode string, maxPages, maxDepth int, paths ...string) (int64, []int64) {
	p.t.Helper()
	urls := make([]string, len(paths))
	for i, path := range paths {
		urls[i] = f.url(path)
	}
	crawlID, ids, _, _, err := submit.Crawl(context.Background(), p.store, p.registry, urls,
		submit.Options{Mode: mode, MaxPages: maxPages, MaxDepth: maxDepth})
	if err != nil {
		p.t.Fatalf("submitting crawl: %v", err)
	}
	return crawlID, ids
}

// paths returns the crawl's URLs as sorted paths on f, each with its state.
func (p *pipeline) states(f *fixtureServer, crawlID int64) map[string]string {
	p.t.Helper()
	out := map[string]string{}
	for path, v := range p.crawlURLs(f, crawlID) {
		out[path] = v[1]
	}
	return out
}

func lastHeader(t *testing.T, f *fixtureServer, path, name string) string {
	t.Helper()
	hs := f.requestHeaders(path)
	if len(hs) == 0 {
		t.Fatalf("%s was never requested", path)
	}
	return hs[len(hs)-1].Get(name)
}

const lm1 = "Thu, 26 Nov 2026 05:46:21 GMT"

// TestIncrementalRecrawlGets304AndKeepsDiscovering: an incremental crawl
// sends each page's validators (from an earlier crawl run), a 304 stores the
// fetch without a version, and discovery continues from the stored links.
func TestIncrementalRecrawlGets304AndKeepsDiscovering(t *testing.T) {
	p := newPipeline(t, options{workers: 2, dispatch: true})
	p.fixtures.setValidated("/1/", bipPage(1, `see <a href="/2">BIP 2</a>`), `"a1"`, lm1)
	p.fixtures.setValidated("/2/", bipPage(2, "two"), `"b1"`, "")

	first, _ := p.crawlMode(p.fixtures, store.ModeFull, 10, 1, "/1/")
	p.waitForCrawl(first)
	if v := p.count(`SELECT count(*) FROM document_versions`); v != 2 {
		t.Fatalf("after the full crawl: %d versions, want 2", v)
	}
	if h := lastHeader(t, p.fixtures, "/1/", "If-None-Match"); h != "" {
		t.Errorf("full crawl sent If-None-Match %q", h)
	}

	second, _ := p.crawlMode(p.fixtures, store.ModeIncremental, 10, 1, "/1/")
	p.waitForCrawl(second)
	if got := p.states(p.fixtures, second); !reflect.DeepEqual(got, map[string]string{"/1/": "done", "/2/": "done"}) {
		t.Errorf("incremental crawl URLs = %v, want /1/ and its discovered child /2/ done", got)
	}
	if h := lastHeader(t, p.fixtures, "/1/", "If-None-Match"); h != `"a1"` {
		t.Errorf("/1/ If-None-Match = %q, want \"a1\"", h)
	}
	if h := lastHeader(t, p.fixtures, "/1/", "If-Modified-Since"); h != lm1 {
		t.Errorf("/1/ If-Modified-Since = %q", h)
	}
	if h := lastHeader(t, p.fixtures, "/2/", "If-None-Match"); h != `"b1"` {
		t.Errorf("/2/ If-None-Match = %q", h)
	}
	if v := p.count(`SELECT count(*) FROM document_versions`); v != 2 {
		t.Errorf("versions = %d, want 2 (304 creates none)", v)
	}
	if n := p.count(`SELECT count(*) FROM fetches f JOIN crawl_urls cu ON cu.id = f.crawl_url_id
		WHERE cu.crawl_id = $1 AND f.status_code = 304 AND f.body = '' AND f.etag IS NOT NULL`, second); n != 2 {
		t.Errorf("304 fetches in the incremental crawl = %d, want 2 with metadata", n)
	}
}

// TestNotModifiedUsesTheLatestLinkSet: after a page changed its links, a
// later 304 discovers only the current links, not every link ever seen.
func TestNotModifiedUsesTheLatestLinkSet(t *testing.T) {
	p := newPipeline(t, options{workers: 2, dispatch: true})
	p.fixtures.setValidated("/1/", bipPage(1, `<a href="/2">BIP 2</a>`), `"v1"`, "")
	for _, n := range []int{2, 3} {
		p.fixtures.setPage("/"+strconv.Itoa(n)+"/", bipPage(n, "x"))
	}

	c1, _ := p.crawlMode(p.fixtures, store.ModeFull, 10, 1, "/1/")
	p.waitForCrawl(c1)
	p.fixtures.setValidated("/1/", bipPage(1, `<a href="/3">BIP 3</a>`), `"v2"`, "")
	c2, _ := p.crawlMode(p.fixtures, store.ModeIncremental, 10, 1, "/1/")
	p.waitForCrawl(c2) // 200: changed, new version, links now /3/
	c3, _ := p.crawlMode(p.fixtures, store.ModeIncremental, 10, 1, "/1/")
	p.waitForCrawl(c3) // 304

	if h := lastHeader(t, p.fixtures, "/1/", "If-None-Match"); h != `"v2"` {
		t.Errorf("third crawl If-None-Match = %q, want the latest validator \"v2\"", h)
	}
	got := p.states(p.fixtures, c3)
	if !reflect.DeepEqual(got, map[string]string{"/1/": "done", "/3/": "done"}) {
		t.Errorf("crawl after the 304 = %v, want /1/ and only its current link /3/", got)
	}
	if n := p.count(`SELECT max(version) FROM document_versions dv JOIN pages pg ON pg.id = dv.page_id WHERE pg.url = $1`, p.fixtures.url("/1/")); n != 2 {
		t.Errorf("/1/ latest version = %d, want 2", n)
	}
}

// TestListingPage304: a listing page answered with 304 completes without a
// version and still leads to its items; items validated by Last-Modified only.
func TestListingPage304(t *testing.T) {
	p := newPipeline(t, options{workers: 2, dispatch: true})
	p.fixtures.setValidated("/", listPage("", 1, 2), `"home-1"`, "")
	p.fixtures.setValidated("/1/", bipPage(1, "one"), "", lm1)
	p.fixtures.setValidated("/2/", bipPage(2, "two"), "", lm1)

	// No stored representation yet: an incremental crawl fetches unconditionally.
	c1, _ := p.crawlMode(p.fixtures, store.ModeIncremental, 10, 1, "/")
	p.waitForCrawl(c1)
	if h := lastHeader(t, p.fixtures, "/", "If-None-Match"); h != "" {
		t.Errorf("first crawl sent If-None-Match %q without a stored representation", h)
	}

	c2, _ := p.crawlMode(p.fixtures, store.ModeIncremental, 10, 1, "/")
	p.waitForCrawl(c2)
	if got := p.states(p.fixtures, c2); !reflect.DeepEqual(got, map[string]string{"/": "done", "/1/": "done", "/2/": "done"}) {
		t.Errorf("second crawl = %v", got)
	}
	if h := lastHeader(t, p.fixtures, "/", "If-None-Match"); h != `"home-1"` {
		t.Errorf("listing If-None-Match = %q", h)
	}
	if h := lastHeader(t, p.fixtures, "/1/", "If-Modified-Since"); h != lm1 {
		t.Errorf("item If-Modified-Since = %q", h)
	}
	if n := p.count(`SELECT count(*) FROM fetches f JOIN crawl_urls cu ON cu.id = f.crawl_url_id WHERE cu.crawl_id = $1 AND f.status_code = 304`, c2); n != 3 {
		t.Errorf("304 fetches = %d, want 3", n)
	}
	if v := p.count(`SELECT count(*) FROM document_versions`); v != 2 {
		t.Errorf("versions = %d, want 2 (items only; the listing has none)", v)
	}
}

// TestUnexpected304IsRecovered: a 304 to an unconditional request is never
// marked done; one unconditional no-cache request follows, rate-limited.
func TestUnexpected304IsRecovered(t *testing.T) {
	const interval = 150 * time.Millisecond
	p := newPipeline(t, options{workers: 1, dispatch: true, rate: interval})
	p.fixtures.setPage("/7/", bipPage(7, "seven"))
	p.fixtures.setScript("/7/", reply{status: 304})

	crawlID, ids := p.crawlMode(p.fixtures, store.ModeFull, 10, 0, "/7/")
	p.waitForCrawl(crawlID)
	if cu := p.crawlURL(ids[0]); cu.State != store.StateDone {
		t.Fatalf("row = %+v, want done after recovery", cu)
	}
	hits, hs := p.fixtures.hitTimes("/7/"), p.fixtures.requestHeaders("/7/")
	if len(hits) != 2 {
		t.Fatalf("/7/ requested %d times, want 2", len(hits))
	}
	if hs[1].Get("Cache-Control") != "no-cache" || hs[1].Get("If-None-Match") != "" {
		t.Errorf("recovery request headers = %v", hs[1])
	}
	// The recovery request waited for its own rate-limit slot.
	if gap := hits[1].Sub(hits[0]); gap < interval-ratelimit.LateTolerance-10*time.Millisecond {
		t.Errorf("recovery request came %v after the 304, want at least the %v interval", gap, interval)
	}
	if v := p.count(`SELECT count(*) FROM document_versions`); v != 1 {
		t.Errorf("versions = %d, want 1", v)
	}
}

func TestRepeated304WithoutRepresentationFails(t *testing.T) {
	p := newPipeline(t, options{workers: 1, maxRetry: 3, dispatch: true})
	p.fixtures.setPage("/8/", bipPage(8, "eight"))
	p.fixtures.setScript("/8/", reply{status: 304}, reply{status: 304})

	crawlID, ids := p.crawlMode(p.fixtures, store.ModeFull, 10, 0, "/8/")
	p.waitForCrawl(crawlID)
	cu := p.crawlURL(ids[0])
	if cu.State != store.StateFailed || !strings.Contains(cu.LastError, "HTTP 304 without a usable stored version") {
		t.Errorf("row = %+v", cu)
	}
	if n := p.fixtures.hitCount("/8/"); n != 2 {
		t.Errorf("/8/ requested %d times, want 2 (one recovery, no retries)", n)
	}
	if info := p.waitForTaskState(ids[0], asynq.TaskStateArchived); info.Retried != 0 {
		t.Errorf("retried %d times", info.Retried)
	}
}

// TestContentHashWithoutValidators: for a site without ETag/Last-Modified,
// incremental crawls fetch unconditionally and the content hash decides.
func TestContentHashWithoutValidators(t *testing.T) {
	p := newPipeline(t, options{workers: 1, dispatch: true})
	p.fixtures.setPage("/1/", bipPage(1, "one"))
	for i, body := range []string{"one", "one", "one, revised"} {
		p.fixtures.setPage("/1/", bipPage(1, body))
		mode := store.ModeIncremental
		if i == 0 {
			mode = store.ModeFull
		}
		c, _ := p.crawlMode(p.fixtures, mode, 10, 0, "/1/")
		p.waitForCrawl(c)
	}
	for _, h := range p.fixtures.requestHeaders("/1/") {
		if h.Get("If-None-Match") != "" || h.Get("If-Modified-Since") != "" {
			t.Errorf("validators sent to a site without any: %v", h)
		}
	}
	if v := p.count(`SELECT max(version) FROM document_versions`); v != 2 {
		t.Errorf("latest version = %d, want 2 (unchanged crawl added none, the revision added one)", v)
	}
	if n := p.count(`SELECT count(*) FROM fetches WHERE status_code = 200`); n != 3 {
		t.Errorf("fetches = %d, want 3", n)
	}
}

func TestFullCrawlNeverSendsValidators(t *testing.T) {
	p := newPipeline(t, options{workers: 1, dispatch: true})
	p.fixtures.setValidated("/1/", bipPage(1, "one"), `"e"`, lm1)
	for range 2 {
		c, _ := p.crawlMode(p.fixtures, store.ModeFull, 10, 0, "/1/")
		p.waitForCrawl(c)
	}
	var sent []string
	for _, h := range p.fixtures.requestHeaders("/1/") {
		sent = append(sent, h.Get("If-None-Match")+h.Get("If-Modified-Since"))
	}
	if !slices.Equal(sent, []string{"", ""}) {
		t.Errorf("validators sent by full crawls: %q", sent)
	}
	if n := p.count(`SELECT count(*) FROM fetches WHERE status_code = 304`); n != 0 {
		t.Errorf("304 fetches = %d, want 0", n)
	}
}
