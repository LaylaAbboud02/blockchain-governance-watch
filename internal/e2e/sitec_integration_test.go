//go:build integration

package e2e

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bitcointalk"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/submit"
)

// forumSiteName is Site C's practice copy (forumSite).
const forumSiteName = "bitcointalk-practice"

// forumServer serves the synthetic forum and counts requests per request
// URI (its pages differ only in the query string).
type forumServer struct {
	*httptest.Server
	mu   sync.Mutex
	hits map[string]int
	uas  map[string]bool
}

func newForumServer(t *testing.T, f bitcointalk.SyntheticForum) *forumServer {
	t.Helper()
	s := &forumServer{hits: map[string]int{}, uas: map[string]bool{}}
	h := f.Handler()
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.hits[r.URL.RequestURI()]++
		s.uas[r.UserAgent()] = true
		s.mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *forumServer) snapshot() (map[string]int, map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hits, uas := map[string]int{}, map[string]bool{}
	for k, v := range s.hits {
		hits[k] = v
	}
	for k := range s.uas {
		uas[k] = true
	}
	return hits, uas
}

// forumSite is the production bitcointalk.org definition, unchanged except
// for its origin (a local server), the Local flag, enabled fetching and a
// fast rate: same adapter, link rules, listing pages and limits. The
// production rate (one request every 2 s) would make 575 requests take
// about 19 minutes; the shared limiter itself is covered by the Site A
// practice run and the politeness tests.
func forumSite(t *testing.T, serverURL string) sites.Site {
	t.Helper()
	u, err := url.Parse(serverURL)
	if err != nil {
		t.Fatal(err)
	}
	s := bitcointalk.Site()
	s.Name, s.Scheme, s.Host = forumSiteName, u.Scheme, u.Host
	s.FetchEnabled, s.Local, s.RateInterval = true, true, time.Millisecond
	return s
}

func (p *pipeline) waitForCrawlWithin(crawlID int64, timeout time.Duration) {
	p.t.Helper()
	waitFor(p.t, timeout, fmt.Sprintf("crawl %d to finish", crawlID), func() bool {
		sum, err := p.store.GetCrawlSummary(context.Background(), crawlID)
		return err == nil && sum.Status == "finished"
	})
}

// realBoardTopics is the size of the real board on 2026-11-29: 355 listing
// pages of 40 topics (saved pages, testdata/README.md).
const realBoardTopics = 355 * 40

// TestSiteCPracticeRun crawls a synthetic board the size of the real one,
// with its page index (a 50-page window and the last page), from the first
// listing page with the production Site C definition, through the real
// robots.txt checker, shared rate limiter, site-wide stop, dispatcher and
// four workers. Following the pagination fills the 600-URL limit with
// listing pages and 500+ distinct topics; every topic is fetched once and
// stored as a valid document, and nothing out of scope is requested.
func TestSiteCPracticeRun(t *testing.T) {
	p := newPipeline(t, options{workers: 4, dispatch: true, forum: realBoardTopics})
	seed := p.forum.URL + "/index.php?board=6.0"

	crawlID, _, site, opts, err := submit.Crawl(bgctx, p.store, p.registry, []string{seed}, submit.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	if site.Name != forumSiteName || opts != (store.CrawlOptions{Mode: store.ModeFull, MaxPages: 600, MaxDepth: 1}) {
		t.Fatalf("crawl recorded for %s with %+v", site.Name, opts)
	}
	p.waitForCrawlWithin(crawlID, 3*time.Minute)

	rows, err := p.pool.Query(bgctx, `SELECT url, depth, state FROM crawl_urls WHERE crawl_id = $1`, crawlID)
	if err != nil {
		t.Fatal(err)
	}
	var boards, topicURLs int
	for rows.Next() {
		var u, state string
		var depth int
		if err := rows.Scan(&u, &depth, &state); err != nil {
			t.Fatal(err)
		}
		path := strings.TrimPrefix(u, p.forum.URL)
		switch {
		case strings.HasPrefix(path, "/index.php?board=6."):
			boards++
			if depth != 0 {
				t.Errorf("%s at depth %d, want 0 (pagination keeps the depth)", path, depth)
			}
		case strings.HasPrefix(path, "/index.php?topic=") && strings.HasSuffix(path, ".0"):
			topicURLs++
			if depth != 1 {
				t.Errorf("%s at depth %d, want 1", path, depth)
			}
		default:
			t.Errorf("out-of-scope crawl URL %s", path)
		}
		if state != store.StateDone {
			t.Errorf("%s is %s, want done", path, state)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	t.Logf("crawl URLs: %d listing pages, %d topics", boards, topicURLs)
	if boards+topicURLs != 600 || topicURLs < 500 {
		t.Fatalf("crawl URLs: %d listing pages and %d topics, want 600 in all with 500+ topics", boards, topicURLs)
	}
	topics := topicURLs

	// One valid document version per topic, none for listing pages.
	if n := p.count(`SELECT count(*) FROM document_versions`); n != topics {
		t.Errorf("versions = %d, want %d", n, topics)
	}
	if n := p.count(`SELECT count(DISTINCT p.url) FROM document_versions v JOIN pages p ON p.id = v.page_id
		WHERE v.fields->>'board' = '6' AND (v.fields->>'posts')::int = 3 AND v.fields->>'author' <> ''
		AND jsonb_array_length(v.blocks) >= 6`); n != topics {
		t.Errorf("%d topic documents with the expected fields and blocks, want %d", n, topics)
	}
	// Only first pages are stored: topics with more pages are marked incomplete.
	if n := p.count(`SELECT count(*) FROM document_versions WHERE fields->>'thread_complete' = 'false'
		AND (fields->>'topic_pages')::int = 2`); n == 0 || n == topics {
		t.Errorf("%d of %d documents marked as incomplete threads, want some (every third synthetic topic)", n, topics)
	}
	if n := p.count(`SELECT count(*) FROM document_versions WHERE blocks::text LIKE '%Signature%'
		OR blocks::text LIKE '%Activity:%' OR blocks::text LIKE '%Advertise%'`); n != 0 {
		t.Errorf("%d documents contain signatures, poster details or advertisements", n)
	}

	// Each page requested exactly once (the seen set deduplicates topics
	// linked several times per listing page); robots.txt once; nothing else.
	hits, uas := p.forum.snapshot()
	if len(hits) != 1+600 {
		t.Errorf("%d distinct request URIs, want %d", len(hits), 1+600)
	}
	for uri, n := range hits {
		if n != 1 {
			t.Errorf("%s requested %d times, want 1", uri, n)
		}
		if uri != "/robots.txt" && !strings.HasPrefix(uri, "/index.php?board=6.") && !strings.HasPrefix(uri, "/index.php?topic=") {
			t.Errorf("out-of-scope request %s", uri)
		}
	}
	if len(uas) != 1 {
		t.Errorf("User-Agents = %v, want the crawler's only", uas)
	}
}

// TestSiteCPageLimit: the same crawl with a 100-page limit stores exactly
// 100 crawl URLs (listing pages and topics together, T2-10).
func TestSiteCPageLimit(t *testing.T) {
	p := newPipeline(t, options{workers: 2, dispatch: true, forum: realBoardTopics})
	crawlID, _, _, _, err := submit.Crawl(bgctx, p.store, p.registry, []string{p.forum.URL + "/index.php?board=6.0"},
		submit.Options{Mode: store.ModeFull, MaxPages: 100, MaxDepth: submit.SiteDefault})
	if err != nil {
		t.Fatal(err)
	}
	p.waitForCrawlWithin(crawlID, time.Minute)
	if n := p.count(`SELECT count(*) FROM crawl_urls WHERE crawl_id = $1`, crawlID); n != 100 {
		t.Fatalf("crawl URLs = %d, want 100", n)
	}
	hits, _ := p.forum.snapshot()
	if len(hits) != 101 { // robots.txt and the 100 crawl URLs
		t.Fatalf("requests = %d, want 101", len(hits))
	}
}
