//go:build integration

package e2e

import (
	"context"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ratelimit"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/submit"
)

// newHits returns the request URIs the forum received since before, with
// their counts.
func (s *forumServer) newHits(before map[string]int) map[string]int {
	now, _ := s.snapshot()
	out := map[string]int{}
	for uri, n := range now {
		if d := n - before[uri]; d > 0 {
			out[uri] = d
		}
	}
	return out
}

// pilotStage replaces the host's pilot stage with budget and urls (D-77),
// as crawlctl pilot-clear and pilot-set do.
func (p *pipeline) pilotStage(serverURL string, budget int64, urls ...string) *ratelimit.Limiter {
	p.t.Helper()
	u, err := url.Parse(serverURL)
	if err != nil {
		p.t.Fatal(err)
	}
	l := ratelimit.New(p.rdb, 0)
	if err := l.ClearPilot(context.Background(), u.Host); err != nil {
		p.t.Fatal(err)
	}
	if err := l.SetPilot(context.Background(), u.Host, budget, "test stage", append([]string{serverURL + "/robots.txt"}, urls...)); err != nil {
		p.t.Fatal(err)
	}
	return l
}

func (p *pipeline) released(l *ratelimit.Limiter, serverURL string) int64 {
	p.t.Helper()
	u, _ := url.Parse(serverURL)
	st, ok, err := l.Pilot(context.Background(), u.Host)
	if err != nil || !ok {
		p.t.Fatalf("pilot stage: %v, %v", ok, err)
	}
	return st.Released
}

// TestSiteCPilotSettingsFetchOnlyTheSeeds is the regression test of the
// 2026-11-30 pilot incident (crawl 33, docs/compliance.md), with the hard
// pilot safeguard (D-77). On the paginated synthetic forum, with Site C's
// definition made pilot-only:
//
//   - Stage A (budget 2: robots.txt and the first listing page; max depth 0,
//     max pages 1) requests exactly those two URLs;
//   - Stage B (budget 13: robots.txt and 12 seeds, the second listing page
//     and 11 topic first pages from Stage A's stored links; max depth 0,
//     max pages 12) requests exactly the 12 seeds (robots.txt is cached);
//   - the incident's command (max depth 0 alone, which follows pagination at
//     the same depth) under a Stage A pilot stage: the crawl adds listing
//     pages, but the server receives only the authorized seed; every other
//     URL is refused before any request.
func TestSiteCPilotSettingsFetchOnlyTheSeeds(t *testing.T) {
	p := newPipeline(t, options{workers: 1, dispatch: true, forum: realBoardTopics, pilot: true})
	board0 := p.forum.URL + "/index.php?board=6.0"
	crawlURLs := func(id int64) int { return p.count(`SELECT count(*) FROM crawl_urls WHERE crawl_id = $1`, id) }

	// Without a pilot stage nothing is sent at all (fail closed).
	before, _ := p.forum.snapshot()
	none, _, _, _, err := submit.Crawl(bgctx, p.store, p.registry, []string{board0},
		submit.Options{Mode: store.ModeFull, MaxPages: 1, MaxDepth: 0})
	if err != nil {
		t.Fatal(err)
	}
	p.waitForCrawlWithin(none, time.Minute)
	if got := p.forum.newHits(before); len(got) != 0 {
		t.Fatalf("without a pilot stage the forum received %v", got)
	}

	// Stage A.
	l := p.pilotStage(p.forum.URL, 2, board0)
	before, _ = p.forum.snapshot()
	a, _, _, _, err := submit.Crawl(bgctx, p.store, p.registry, []string{board0},
		submit.Options{Mode: store.ModeFull, MaxPages: 1, MaxDepth: 0})
	if err != nil {
		t.Fatal(err)
	}
	p.waitForCrawlWithin(a, time.Minute)
	if n := crawlURLs(a); n != 1 {
		t.Fatalf("Stage A has %d crawl URLs, want 1", n)
	}
	if got := p.forum.newHits(before); !reflect.DeepEqual(got, map[string]int{"/robots.txt": 1, "/index.php?board=6.0": 1}) {
		t.Fatalf("Stage A requests = %v, want robots.txt and the first listing page once each", got)
	}
	if n := p.released(l, p.forum.URL); n != 2 {
		t.Errorf("Stage A released %d requests, want 2", n)
	}
	if n := p.count(`SELECT count(DISTINCT l.target_url) FROM page_links l JOIN pages pg ON pg.id = l.source_page_id
		WHERE pg.url = $1 AND l.follow = 1`, board0); n != 40 {
		t.Fatalf("first listing page has %d distinct followed topics, want 40", n)
	}

	// Stage B: 11 distinct topics from Stage A's stored links, plus page 2.
	rows, err := p.pool.Query(bgctx, `SELECT DISTINCT l.target_url FROM page_links l JOIN pages pg ON pg.id = l.source_page_id
		WHERE pg.url = $1 AND l.follow = 1 ORDER BY 1 LIMIT 11`, board0)
	if err != nil {
		t.Fatal(err)
	}
	seeds := []string{p.forum.URL + "/index.php?board=6.40"}
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			t.Fatal(err)
		}
		seeds = append(seeds, u)
	}
	if len(seeds) != 12 {
		t.Fatalf("%d Stage B seeds, want 12", len(seeds))
	}
	l = p.pilotStage(p.forum.URL, 13, seeds...)
	before, _ = p.forum.snapshot()
	b, _, _, _, err := submit.Crawl(bgctx, p.store, p.registry, seeds,
		submit.Options{Mode: store.ModeFull, MaxPages: 12, MaxDepth: 0})
	if err != nil {
		t.Fatal(err)
	}
	p.waitForCrawlWithin(b, time.Minute)
	if n := crawlURLs(b); n != 12 {
		t.Fatalf("Stage B has %d crawl URLs, want 12", n)
	}
	want := map[string]int{}
	for _, s := range seeds {
		want[s[len(p.forum.URL):]] = 1
	}
	if got := p.forum.newHits(before); !reflect.DeepEqual(got, want) {
		t.Fatalf("Stage B requests = %v, want exactly the 12 seeds once each", got)
	}
	if n := p.released(l, p.forum.URL); n != 12 {
		t.Errorf("Stage B released %d requests, want 12 (robots.txt cached)", n)
	}
	if n := p.count(`SELECT count(*) FROM document_versions dv JOIN fetches f ON f.id = dv.fetch_id
		JOIN crawl_urls c ON c.id = f.crawl_url_id WHERE c.crawl_id = $1`, b); n != 11 {
		t.Errorf("Stage B stored %d documents, want 11 (the topics)", n)
	}

	// The incident's command under a Stage A pilot stage.
	l = p.pilotStage(p.forum.URL, 2, board0)
	before, _ = p.forum.snapshot()
	old, _, _, _, err := submit.Crawl(bgctx, p.store, p.registry, []string{board0},
		submit.Options{Mode: store.ModeFull, MaxPages: submit.SiteDefault, MaxDepth: 0})
	if err != nil {
		t.Fatal(err)
	}
	p.waitForCrawlWithin(old, 2*time.Minute)
	if n := crawlURLs(old); n <= 1 {
		t.Errorf("the incident's command created %d crawl URL(s); expected it to add pagination", n)
	}
	if got := p.forum.newHits(before); !reflect.DeepEqual(got, map[string]int{"/index.php?board=6.0": 1}) {
		t.Errorf("under the pilot stage the forum received %v; want only the authorized seed", got)
	}
	if n := p.released(l, p.forum.URL); n != 1 {
		t.Errorf("released %d, want 1", n)
	}
}

// TestPilotCountsRetriesAndRefusesRedirects (D-77): with the default test
// site pilot-only, a retry uses budget like any request and is refused once
// the budget is spent, and a redirect is never followed, so its target
// receives nothing.
func TestPilotCountsRetriesAndRefusesRedirects(t *testing.T) {
	p := newPipeline(t, options{workers: 1, dispatch: true, noStop: true, maxRetry: 2, pilot: true})
	p.fixtures.setPage("/1/", bipPage(1, "one"))
	p.fixtures.setScript("/1/", reply{status: http.StatusServiceUnavailable}) // first attempt: 503
	p.fixtures.setRedirect("/2/", "/3/")
	p.fixtures.setPage("/3/", bipPage(3, "three"))

	// Budget 2: robots.txt and one request. The 503 uses the second; the
	// retry is refused, so /1/ is requested once and fails.
	l := p.pilotStage(p.fixtures.URL, 2, p.fixtures.url("/1/"))
	c, _ := p.crawlMode(p.fixtures, store.ModeFull, 1, 0, "/1/")
	p.waitForCrawl(c)
	if n := p.fixtures.hitCount("/1/"); n != 1 {
		t.Errorf("/1/ requested %d times, want 1 (the retry is over budget)", n)
	}
	if got := p.states(p.fixtures, c); got["/1/"] != "failed" {
		t.Errorf("crawl = %v, want /1/ failed", got)
	}
	if n := p.released(l, p.fixtures.URL); n != 2 {
		t.Errorf("released %d, want 2", n)
	}

	// A redirect is refused: /2/ is requested once, /3/ never.
	p.pilotStage(p.fixtures.URL, 5, p.fixtures.url("/2/"), p.fixtures.url("/3/"))
	c, _ = p.crawlMode(p.fixtures, store.ModeFull, 1, 0, "/2/")
	p.waitForCrawl(c)
	if p.fixtures.hitCount("/2/") != 1 || p.fixtures.hitCount("/3/") != 0 {
		t.Errorf("redirect: /2/ %d request(s), /3/ %d; want 1 and 0", p.fixtures.hitCount("/2/"), p.fixtures.hitCount("/3/"))
	}
	if got := p.states(p.fixtures, c); got["/2/"] != "failed" {
		t.Errorf("crawl = %v, want /2/ failed", got)
	}
}

// TestSiteCFullCrawlUnderScopeStage (D-78): the full-crawl settings (600
// URLs, depth 1, one worker, no retries) with a scope-mode stage of 601
// requests run the whole board 6 pagination on the synthetic forum: 600
// crawl URLs done, at least 500 distinct topics and 100 documents, exactly
// 601 requests (robots.txt and 600 pages), each once, all in scope. A
// smaller budget stops the crawl at exactly that many requests.
func TestSiteCFullCrawlUnderScopeStage(t *testing.T) {
	run := func(t *testing.T, budget int64) (*pipeline, int64, *ratelimit.Limiter) {
		p := newPipeline(t, options{workers: 1, dispatch: true, forum: realBoardTopics, pilot: true})
		u, _ := url.Parse(p.forum.URL)
		l := ratelimit.New(p.rdb, 0)
		if err := l.SetPilotScope(context.Background(), u.Host, budget, "full crawl"); err != nil {
			t.Fatal(err)
		}
		id, _, _, opts, err := submit.Crawl(bgctx, p.store, p.registry, []string{p.forum.URL + "/index.php?board=6.0"},
			submit.Options{Mode: store.ModeFull, MaxPages: 600, MaxDepth: 1})
		if err != nil {
			t.Fatal(err)
		}
		if opts != (store.CrawlOptions{Mode: store.ModeFull, MaxPages: 600, MaxDepth: 1}) {
			t.Fatalf("crawl options %+v", opts)
		}
		p.waitForCrawlWithin(id, 4*time.Minute)
		return p, id, l
	}

	t.Run("budget 601", func(t *testing.T) {
		p, id, l := run(t, 601)
		if n := p.count(`SELECT count(*) FROM crawl_urls WHERE crawl_id = $1 AND state = 'done'`, id); n != 600 {
			t.Errorf("%d of 600 crawl URLs done", n)
		}
		topics := p.count(`SELECT count(DISTINCT url) FROM crawl_urls WHERE crawl_id = $1 AND url LIKE '%?topic=%'`, id)
		docs := p.count(`SELECT count(*) FROM document_versions dv JOIN fetches f ON f.id = dv.fetch_id
			JOIN crawl_urls c ON c.id = f.crawl_url_id WHERE c.crawl_id = $1`, id)
		if topics < 500 || docs < 100 {
			t.Errorf("%d distinct topics, %d documents; want at least 500 and 100", topics, docs)
		}
		if n := p.released(l, p.forum.URL); n != 601 {
			t.Errorf("released %d, want 601", n)
		}
		hits, _ := p.forum.snapshot()
		total := 0
		for uri, n := range hits {
			total += n
			if n != 1 {
				t.Errorf("%s requested %d times", uri, n)
			}
			if uri != "/robots.txt" && !strings.HasPrefix(uri, "/index.php?board=6.") && !strings.HasPrefix(uri, "/index.php?topic=") {
				t.Errorf("out-of-scope request %s", uri)
			}
		}
		if total != 601 {
			t.Errorf("the forum received %d requests, want 601", total)
		}
		t.Logf("600 crawl URLs, %d distinct topics, %d documents, 601 requests", topics, docs)
	})

	t.Run("budget 51 stops the crawl", func(t *testing.T) {
		p, id, l := run(t, 51)
		hits, _ := p.forum.snapshot()
		total := 0
		for _, n := range hits {
			total += n
		}
		if total != 51 || p.released(l, p.forum.URL) != 51 {
			t.Errorf("the forum received %d requests, %d released; want exactly 51", total, p.released(l, p.forum.URL))
		}
		if n := p.count(`SELECT count(*) FROM crawl_urls WHERE crawl_id = $1 AND state = 'failed' AND last_error LIKE '%pilot request budget exhausted%'`, id); n == 0 {
			t.Error("no crawl URL was refused by the exhausted budget")
		}
	})
}
