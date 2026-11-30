//go:build integration

package e2e

import (
	"context"
	"net/http"
	"reflect"
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/submit"
)

// removePage makes the server answer 404 for path.
func (f *fixtureServer) removePage(path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.pages, path)
	delete(f.validators, path)
}

// crawlOpts submits a crawl with explicit submission options.
func (p *pipeline) crawlOpts(f *fixtureServer, o submit.Options, paths ...string) int64 {
	p.t.Helper()
	urls := make([]string, len(paths))
	for i, path := range paths {
		urls[i] = f.url(path)
	}
	crawlID, _, _, _, err := submit.Crawl(context.Background(), p.store, p.registry, urls, o)
	if err != nil {
		p.t.Fatalf("submitting crawl: %v", err)
	}
	return crawlID
}

// TestRemovedPageLifecycle (T4-10, D-73) runs the real worker pipeline:
//
//  1. /2/ leaves its listing and answers 404; /3/ answers 503 for a while.
//  2. A targeted incremental crawl from /1/ stays targeted: it never
//     requests /2/, so nothing is marked removed; /3/'s 503s are no removal.
//  3. An incremental crawl that explicitly re-checks known pages requests
//     /2/, gets the 404 and marks it removed; its history stays.
//  4. /2/ comes back (linked again, same content and validators): a
//     targeted crawl reaches it, requests it unconditionally because it is
//     removed, and restores it without a new version.
func TestRemovedPageLifecycle(t *testing.T) {
	p := newPipeline(t, options{workers: 2, dispatch: true, noStop: true, maxRetry: 1})
	ctx := context.Background()
	original := bipPage(2, "original")
	p.fixtures.setPage("/1/", bipPage(1, `<a href="/2">BIP 2</a> <a href="/3">BIP 3</a>`))
	p.fixtures.setValidated("/2/", original, `"two"`, "")
	p.fixtures.setPage("/3/", bipPage(3, "stable"))
	incremental := func(recheck bool) submit.Options {
		return submit.Options{Mode: store.ModeIncremental, MaxPages: 10, MaxDepth: 1, RecheckKnown: recheck}
	}
	pageID := func(path string) int64 {
		return int64(p.count(`SELECT id FROM pages WHERE url = $1`, p.fixtures.url(path)))
	}
	removed := func(path string) bool {
		d, err := p.store.GetDocument(ctx, pageID(path), 0)
		if err != nil {
			t.Fatal(err)
		}
		return d.RemovedAt != nil
	}

	p.waitForCrawl(p.crawlOpts(p.fixtures, submit.Options{Mode: store.ModeFull, MaxPages: 10, MaxDepth: 1}, "/1/"))
	if n := p.count(`SELECT count(*) FROM document_versions`); n != 3 {
		t.Fatalf("versions after the first crawl = %d, want 3", n)
	}

	// 1.
	p.fixtures.setPage("/1/", bipPage(1, `<a href="/3">BIP 3</a>`))
	p.fixtures.removePage("/2/")
	p.fixtures.setScript("/3/", reply{status: http.StatusServiceUnavailable}, reply{status: http.StatusServiceUnavailable})
	hits2 := p.fixtures.hitCount("/2/")

	// 2.
	targeted := p.crawlOpts(p.fixtures, incremental(false), "/1/")
	p.waitForCrawl(targeted)
	if got := p.states(p.fixtures, targeted); !reflect.DeepEqual(got, map[string]string{"/1/": "done", "/3/": "failed"}) {
		t.Fatalf("targeted incremental crawl = %v, want only /1/ and its link /3/", got)
	}
	if n := p.fixtures.hitCount("/2/"); n != hits2 {
		t.Errorf("a targeted crawl requested /2/ %d time(s)", n-hits2)
	}
	if removed("/2/") || removed("/3/") {
		t.Fatal("a targeted crawl marked a page removed without a 404 for it")
	}

	// 3.
	recheck := p.crawlOpts(p.fixtures, incremental(true), "/1/")
	p.waitForCrawl(recheck)
	if got := p.states(p.fixtures, recheck); got["/2/"] != "failed" || len(got) != 3 {
		t.Fatalf("re-check crawl = %v, want /1/, /3/ and the known /2/", got)
	}
	doc2, err := p.store.GetDocument(ctx, pageID("/2/"), 0)
	if err != nil || doc2.RemovedAt == nil || doc2.RemovedFetchID == nil {
		t.Fatalf("/2/ after the re-check = %+v, %v; want removed", doc2, err)
	}
	if n := p.count(`SELECT status_code FROM fetches WHERE id = $1`, *doc2.RemovedFetchID); n != http.StatusNotFound {
		t.Errorf("removal evidence status = %d, want 404", n)
	}
	if removed("/3/") {
		t.Error("/3/ marked removed after 503s")
	}
	for path, want := range map[string]int{"/1/": 2, "/2/": 1, "/3/": 1} { // /1/ changed its links
		if n := p.count(`SELECT count(*) FROM document_versions WHERE page_id = $1`, pageID(path)); n != want {
			t.Errorf("%s versions = %d, want %d (nothing deleted)", path, n, want)
		}
	}

	// 4.
	p.fixtures.setPage("/1/", bipPage(1, `<a href="/2">BIP 2</a> <a href="/3">BIP 3</a>`))
	p.fixtures.setValidated("/2/", original, `"two"`, "")
	p.waitForCrawl(p.crawlOpts(p.fixtures, incremental(false), "/1/"))
	if h := lastHeader(t, p.fixtures, "/2/", "If-None-Match"); h != "" {
		t.Errorf("removed page re-checked with If-None-Match %q; want an unconditional request", h)
	}
	doc2, err = p.store.GetDocument(ctx, pageID("/2/"), 0)
	if err != nil || doc2.RemovedAt != nil || doc2.Version != 1 {
		t.Fatalf("/2/ after it came back = %+v, %v; want version 1, not removed", doc2, err)
	}
	if n := p.count(`SELECT count(*) FROM fetches WHERE page_id = $1`, pageID("/2/")); n != 3 {
		t.Errorf("/2/ fetches = %d, want 3 (200, 404, 200)", n)
	}
}

// TestRedirectToNotFoundIsNotARemoval (D-73): a page that now redirects
// (same site) to a URL answering 404 did not answer 404 for its own URL,
// so it is not marked removed; a direct 404 afterwards is.
func TestRedirectToNotFoundIsNotARemoval(t *testing.T) {
	p := newPipeline(t, options{workers: 1, dispatch: true, noStop: true})
	ctx := context.Background()
	p.fixtures.setPage("/5/", bipPage(5, "present"))
	seedOnly := submit.Options{Mode: store.ModeIncremental, MaxPages: 1, MaxDepth: 0}
	p.waitForCrawl(p.crawlOpts(p.fixtures, seedOnly, "/5/"))
	id := int64(p.count(`SELECT id FROM pages WHERE url = $1`, p.fixtures.url("/5/")))

	p.fixtures.setRedirect("/5/", "/99/") // /99/ does not exist: 404
	c := p.crawlOpts(p.fixtures, seedOnly, "/5/")
	p.waitForCrawl(c)
	if got := p.states(p.fixtures, c); got["/5/"] != "failed" {
		t.Fatalf("redirected crawl = %v, want /5/ failed", got)
	}
	if p.fixtures.hitCount("/99/") == 0 {
		t.Fatal("the redirect was not followed")
	}
	if d, err := p.store.GetDocument(ctx, id, 0); err != nil || d.RemovedAt != nil {
		t.Fatalf("/5/ after a redirect to a 404 = %+v, %v; want not removed", d, err)
	}

	p.fixtures.mu.Lock()
	delete(p.fixtures.redirects, "/5/")
	p.fixtures.mu.Unlock()
	p.fixtures.removePage("/5/")
	p.waitForCrawl(p.crawlOpts(p.fixtures, seedOnly, "/5/"))
	if d, _ := p.store.GetDocument(ctx, id, 0); d.RemovedAt == nil {
		t.Error("a direct 404 did not mark /5/ removed")
	}
}
