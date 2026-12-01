//go:build integration

package e2e

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ratelimit"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/forkcast"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/production"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/submit"
)

// forkcastSiteName is Site B's practice copy (forkcastSite).
const forkcastSiteName = "forkcast-practice"

// forkcastSite is the production Site B definition (production.SiteB:
// pilot-only, valid robots.txt required, page and resource scopes, render
// selectors, settle, request limit, limits), unchanged except for its origin
// (a local server), the Local flag, a fast rate and a render bound to match.
func forkcastSite(t *testing.T, serverURL string) sites.Site {
	t.Helper()
	u, err := url.Parse(serverURL)
	if err != nil {
		t.Fatal(err)
	}
	s := production.SiteB()
	s.Name, s.Scheme, s.Host = forkcastSiteName, u.Scheme, u.Host
	s.Local, s.RateInterval, s.RenderTimeout = true, time.Millisecond, 10*time.Second
	// Scaled down like the rate; still not the default, so the site's own
	// transport (D-82) is the one used.
	s.TLSHandshakeTimeout = 2 * time.Second
	if !s.PilotOnly || !s.RequireRobotsTxt || !s.FetchEnabled {
		t.Fatal("the practice copy must keep Site B's safeguards")
	}
	return s
}

// setStage sets the practice site's scope-mode stage (D-78), as crawlctl
// pilot-set -scope does: without it nothing is sent.
func (p *pipeline) setStage(budget int64) {
	p.t.Helper()
	u, _ := url.Parse(p.calls.URL)
	if err := ratelimit.New(p.rdb, 0).SetPilotScope(context.Background(), u.Host, budget, "e2e stage"); err != nil {
		p.t.Fatal(err)
	}
}

func (p *pipeline) stageReleased() int64 {
	p.t.Helper()
	u, _ := url.Parse(p.calls.URL)
	st, ok, err := ratelimit.New(p.rdb, 0).Pilot(context.Background(), u.Host)
	if err != nil || !ok {
		p.t.Fatalf("pilot stage: %v %v", ok, err)
	}
	return st.Released
}

func totalHits(hits map[string]int) int64 {
	var n int64
	for _, v := range hits {
		n += int64(v)
	}
	return n
}

// TestSiteBPracticeRun crawls a synthetic Forkcast (130 past ACD calls, the
// newer half with a summary that arrives after the transcript) with the
// production Site B definition through the dispatcher, the browser queue
// and a browser worker, with the robots.txt checker (a valid plain-text
// file required), the shared limiter, the site-wide stop and a scope-mode
// stage whose budget is the site's maximum: the listing and the first 120
// calls it leads to are rendered; 120 valid call documents (at least 110 are
// required) keep the AI-generated summary apart from the transcript; no
// chat, no out-of-scope request; every request (robots.txt, pages, scripts,
// data files) was released by the stage. SYNTHETIC documents only: this
// says nothing about the real site.
func TestSiteBPracticeRun(t *testing.T) {
	archive := &forkcast.SyntheticArchive{Calls: 130, SummaryDelay: 100 * time.Millisecond}
	p := newPipeline(t, options{workers: 1, dispatch: true, forkcast: archive})
	site, _ := p.registry.Lookup(forkcastSiteName)
	p.setStage(site.MaxCrawlRequests())
	seed := p.calls.URL + forkcast.ListPath

	crawlID, _, s, opts, err := submit.Crawl(bgctx, p.store, p.registry, []string{seed}, submit.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != forkcastSiteName || opts != (store.CrawlOptions{Mode: store.ModeFull, MaxPages: 121, MaxDepth: 1}) {
		t.Fatalf("crawl recorded for %s with %+v", s.Name, opts)
	}
	start := time.Now()
	p.waitForCrawlWithin(crawlID, 8*time.Minute)
	t.Logf("crawl of the listing and 120 calls took %s", time.Since(start).Round(time.Millisecond))

	if n := p.count(`SELECT count(*) FROM crawl_urls WHERE crawl_id = $1 AND state = 'done'`, crawlID); n != 121 {
		t.Errorf("%d crawl URLs done, want 121", n)
	}
	if n := p.count(`SELECT count(*) FROM crawl_urls WHERE crawl_id = $1 AND state <> 'done'`, crawlID); n != 0 {
		t.Errorf("%d crawl URLs not done", n)
	}
	docs := p.count(`SELECT count(*) FROM document_versions`)
	if docs != 120 || docs < 110 {
		t.Errorf("versions = %d, want 120 (at least 110)", docs)
	}
	// The newest 120 of 130 calls: the newer 65 have a summary and key decisions.
	if n := p.count(`SELECT count(*) FROM document_versions WHERE (fields->>'transcript_lines')::int = 30
		AND (fields->>'transcript_turns')::int = 15 AND fields->>'series' IN ('acde', 'acdc', 'acdt')
		AND fields->>'call_date' ~ '^2026-' AND fields->>'agenda_url' LIKE 'https://%'
		AND fields->>'transcript_provenance' <> ''`); n != 120 {
		t.Errorf("%d documents with the full transcript and call fields, want 120", n)
	}
	if n := p.count(`SELECT count(*) FROM document_versions WHERE fields->>'summary' = 'true' AND fields->>'key_decisions' = 'true'
		AND fields->>'editorial_provenance' LIKE 'AI-generated%'
		AND blocks::text LIKE '%Summary (AI-generated by Forkcast)%' AND blocks::text LIKE '%Synthetic summary of%'
		AND blocks::text LIKE '%Key Decisions (AI-generated by Forkcast)%'`); n != 65 {
		t.Errorf("%d documents with the summary and key decisions marked AI-generated, want 65", n)
	}
	if n := p.count(`SELECT count(*) FROM document_versions WHERE fields->>'summary' = 'false' AND fields ? 'editorial_provenance'`); n != 0 {
		t.Errorf("%d transcript-only documents claim editorial content", n)
	}
	if n := p.count(`SELECT count(*) FROM document_versions WHERE blocks::text LIKE '%chat message%'
		OR blocks::text LIKE '%Copy link%' OR blocks::text LIKE '%renders page content%'`); n != 0 {
		t.Errorf("%d documents contain the chat log or page chrome", n)
	}

	// The browser was needed: no call fetch holds its content in the HTML as served.
	if n := p.count(`SELECT count(*) FROM fetches f JOIN pages pg ON pg.id = f.page_id
		WHERE pg.url LIKE '%/calls/acd%'
		AND position('Synthetic transcript' in convert_from(f.initial_body, 'UTF8')) = 0
		AND position('data-timestamp' in convert_from(f.initial_body, 'UTF8')) = 0
		AND position('Synthetic transcript' in convert_from(f.body, 'UTF8')) > 0`); n != 120 {
		t.Errorf("%d call fetches with the content only in the rendered DOM, want 120", n)
	}

	// Requests: robots.txt once; each page once; per page its two scripts
	// and its call's data files; nothing outside the scopes.
	hits, uas := p.calls.snapshot()
	for uri, n := range hits {
		u := p.calls.URL + uri
		switch {
		case uri == "/robots.txt", forkcast.InScope(u):
			if n != 1 {
				t.Errorf("%s requested %d times, want 1", uri, n)
			}
		case strings.HasPrefix(uri, "/_astro/"):
			if n != 121 || !forkcast.InResourceScope(u) {
				t.Errorf("%s requested %d times, want once per page (121)", uri, n)
			}
		case forkcast.InResourceScope(u):
			if n != 1 {
				t.Errorf("%s requested %d times, want 1", uri, n)
			}
		default:
			t.Errorf("out-of-scope request %s (%d)", uri, n)
		}
	}
	for _, path := range []string{"/calls/acde/400/", "/calls/acdc/401/", "/calls/acdt/402/", "/calls/aa/050/", forkcast.SyntheticCallPath(120)} {
		if hits[path] != 0 {
			t.Errorf("%s (today, upcoming, breakout or beyond the limit) was requested", path)
		}
	}
	// 1 robots.txt + 121 pages x 2 scripts + 121 pages + 120 x 3 files + 65 x 2 summary files.
	want := int64(1 + 121*3 + 120*3 + 65*2)
	if got := totalHits(hits); got != want {
		t.Errorf("%d requests, want %d", got, want)
	}
	if released := p.stageReleased(); released != totalHits(hits) {
		t.Errorf("stage released %d requests, the server received %d: every request must be counted", released, totalHits(hits))
	}
	if len(uas) != 1 {
		t.Errorf("User-Agents = %v, want the crawler's only", uas)
	}
}

// TestSiteBBudgetBoundsEveryBrowserRequest (D-77, D-78, D-80): the stage's
// hard budget counts robots.txt, pages, scripts and data files alike; once
// it is used up nothing more reaches the site, the crawl ends without
// retries, and the server never receives more than the budget.
func TestSiteBBudgetBoundsEveryBrowserRequest(t *testing.T) {
	archive := &forkcast.SyntheticArchive{Calls: 20}
	p := newPipeline(t, options{workers: 1, dispatch: true, forkcast: archive})
	const budget = 20 // robots.txt, the listing (3) and about two calls
	p.setStage(budget)
	crawlID, _, _, _, err := submit.Crawl(bgctx, p.store, p.registry, []string{p.calls.URL + forkcast.ListPath}, submit.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	p.waitForCrawlWithin(crawlID, 3*time.Minute)
	hits, _ := p.calls.snapshot()
	if got, released := totalHits(hits), p.stageReleased(); got > budget || released != budget || got != released {
		t.Errorf("server received %d requests, stage released %d; want exactly the budget %d", got, released, budget)
	}
	if n := p.count(`SELECT count(*) FROM crawl_urls WHERE crawl_id = $1 AND state = 'failed' AND last_error LIKE '%pilot request budget exhausted%'`, crawlID); n == 0 {
		t.Error("no crawl URL failed on the exhausted budget")
	}
	if n := p.count(`SELECT count(*) FROM crawl_urls WHERE crawl_id = $1 AND state IN ('pending', 'queued')`, crawlID); n != 0 {
		t.Errorf("%d crawl URLs left waiting", n)
	}
}

// TestSiteBRequiresAValidRobotsTxt (D-60, D-79): a robots.txt answered with
// an HTML page, as gov.tools does, is not permission: the seed fails without
// any page request, and only /robots.txt reaches the server.
func TestSiteBRequiresAValidRobotsTxt(t *testing.T) {
	archive := &forkcast.SyntheticArchive{Calls: 5, RobotsHTML: true}
	p := newPipeline(t, options{workers: 1, dispatch: true, forkcast: archive})
	p.setStage(100)
	crawlID, _, _, _, err := submit.Crawl(bgctx, p.store, p.registry, []string{p.calls.URL + forkcast.ListPath}, submit.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	p.waitForCrawlWithin(crawlID, time.Minute)
	if n := p.count(`SELECT count(*) FROM crawl_urls WHERE crawl_id = $1 AND state = 'failed' AND last_error LIKE '%no valid robots.txt%'`, crawlID); n != 1 {
		t.Errorf("%d crawl URLs failed for the invalid robots.txt, want the seed", n)
	}
	hits, _ := p.calls.snapshot()
	if len(hits) != 1 || hits["/robots.txt"] != 1 {
		t.Errorf("server requests = %v, want /robots.txt once and nothing else", hits)
	}
}

// TestSiteBStopsOnTheFirstSeriousResponse (D-81): a serious HTTP response
// to ANY Site B request, robots.txt, a page script or a call's data file,
// stops the site at once and ends the render; nothing more is sent, the
// crawl URL is parked (not failed, not retried) and no document is stored.
// Script and data responses are not stored, so the crawler, not the
// watchdog, must act on them.
func TestSiteBStopsOnTheFirstSeriousResponse(t *testing.T) {
	call := forkcast.SyntheticCallPath(0)
	for name, tt := range map[string]struct {
		path string
		code int
		seed string
	}{
		"robots.txt 503": {"/robots.txt", 503, forkcast.ListPath},
		"script 500":     {"/_astro/app.js", 500, forkcast.ListPath},
		"data file 429":  {"/artifacts/acdt/2026-11-28_300/transcript_corrected.vtt", 429, call},
		"data file 403":  {"/artifacts/acdt/2026-11-28_300/config.json", 403, call},
		"call index 502": {"/_astro/calls.js", 502, call},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPipeline(t, options{workers: 1, dispatch: true,
				forkcast: &forkcast.SyntheticArchive{Calls: 3}, forkcastFail: map[string]int{tt.path: tt.code}})
			p.setStage(500)
			if _, _, _, _, err := submit.Crawl(bgctx, p.store, p.registry, []string{p.calls.URL + tt.seed},
				submit.Options{MaxPages: 1}); err != nil {
				t.Fatal(err)
			}
			var stop struct {
				url  string
				code int
			}
			waitFor(t, time.Minute, "the site stop", func() bool {
				s, ok, err := p.store.ActiveSiteStop(context.Background(), forkcastSiteName)
				stop.url, stop.code = s.URL, s.StatusCode
				return err == nil && ok
			})
			if stop.url != p.calls.URL+tt.path || stop.code != tt.code {
				t.Errorf("stop for %s (%d), want %s (%d)", stop.url, stop.code, tt.path, tt.code)
			}
			before := totalHits(must(p.calls.snapshot))
			time.Sleep(2 * time.Second)
			hits, _ := p.calls.snapshot()
			if after := totalHits(hits); after != before {
				t.Errorf("%d request(s) sent after the stop", after-before)
			}
			if hits[tt.path] != 1 {
				t.Errorf("%s requested %d times, want once", tt.path, hits[tt.path])
			}
			waitFor(t, 30*time.Second, "the crawl URL to be parked", func() bool {
				return p.count(`SELECT count(*) FROM crawl_urls WHERE state = 'pending'`) == 1
			})
			if n := p.count(`SELECT count(*) FROM crawl_urls WHERE state IN ('failed', 'done')`); n != 0 {
				t.Errorf("%d crawl URLs failed or done; a stop parks them", n)
			}
			if n := p.count(`SELECT count(*) FROM document_versions`); n != 0 {
				t.Errorf("%d documents stored from an aborted render", n)
			}
		})
	}
}

func must(f func() (map[string]int, map[string]bool)) map[string]int {
	hits, _ := f()
	return hits
}
