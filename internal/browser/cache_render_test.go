package browser

// Tests of the script cache (D-84) in a real headless Chrome against a local
// server that counts every request it receives: what a later page of the
// same crawl sends, what is never reused, and that a reused script passes
// the stop and robots.txt checks first.

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	pagefetch "github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
)

const (
	libPath = "/_b/lib.Lib0hash.js"
	appPath = "/_b/app.App0hash.js"
)

// hashedSite serves call-like pages /page/N that load two content-hashed
// scripts (Cache-Control scriptCC) and the page's own data file
// /data/N.json, marked immutable for a year, which must never be reused.
func hashedSite(t *testing.T, scriptCC string) (*server, sites.Site) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/page/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!DOCTYPE html><html><head><script src="` + libPath + `"></script><script src="` + appPath + `"></script></head><body></body></html>`))
	})
	script := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/javascript")
			w.Header().Set("Cache-Control", scriptCC)
			_, _ = w.Write([]byte(body))
		}
	}
	mux.HandleFunc(libPath, script(`window.libValue = "and its library";`))
	mux.HandleFunc(appPath, script(`const n = location.pathname.split("/").pop();
fetch("/data/" + n + ".json").then(r => r.json()).then(d => {
  const c = document.createElement("div"); c.id = "content"; c.textContent = d.text + " " + window.libValue; document.body.append(c); });`))
	mux.HandleFunc("/data/", func(w http.ResponseWriter, r *http.Request) {
		n := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/data/"), ".json")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		_, _ = w.Write([]byte(`{"text":"call ` + n + `"}`))
	})
	srv := newServer(t, mux)
	site := browserSite(t, srv.URL)
	site.CacheableScript = regexp.MustCompile(`^/_b/[a-z]+\.[A-Za-z0-9_-]{8}\.js$`)
	if err := site.Validate(); err != nil {
		t.Fatal(err)
	}
	return srv, site
}

func (s *server) count(path string) int {
	n := 0
	for _, p := range s.paths() {
		if p == path {
			n++
		}
	}
	return n
}

func renderPage(t *testing.T, f *Fetcher, site sites.Site, srv *server, page string, crawl int64) (*pagefetch.Result, error) {
	t.Helper()
	return f.FetchWith(context.Background(), site, srv.URL+"/page/"+page, pagefetch.FetchOptions{CrawlID: crawl})
}

func (p *policies) claimCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.claims
}

// TestScriptCacheReusesScriptsWithinACrawl: the second page of a crawl
// sends its HTML and data file but not the two scripts; every request the
// server received was released by the limiter, and cache hits release
// nothing. The page rendered from cached scripts is byte-identical to the
// same page rendered with live ones, and its data file, although marked
// immutable, is fetched every time.
func TestScriptCacheReusesScriptsWithinACrawl(t *testing.T) {
	srv, site := hashedSite(t, "public, max-age=600")
	p := &policies{}
	f := newFetcher(t, p, Options{})

	first, err := renderPage(t, f, site, srv, "1", 7)
	if err != nil {
		t.Fatal(err)
	}
	second, err := renderPage(t, f, site, srv, "2", 7)
	if err != nil {
		t.Fatal(err)
	}
	again, err := renderPage(t, f, site, srv, "1", 7)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(second.Body), "call 2 and its library") {
		t.Fatalf("second page rendered without its content: %s", second.Body)
	}
	if string(again.Body) != string(first.Body) {
		t.Fatalf("page 1 rendered from cached scripts differs:\n%s\nvs live:\n%s", again.Body, first.Body)
	}
	for path, want := range map[string]int{libPath: 1, appPath: 1, "/page/1": 2, "/page/2": 1, "/data/1.json": 2, "/data/2.json": 1} {
		if got := srv.count(path); got != want {
			t.Errorf("%s requested %d times, want %d (all: %v)", path, got, want, srv.paths())
		}
	}
	if got, sent := p.claimCount(), len(srv.paths()); got != sent {
		t.Errorf("%d releases for %d requests received", got, sent)
	}
	for name, c := range map[string]struct {
		res  *pagefetch.Result
		want pagefetch.BrowserStats
	}{
		"first": {first, pagefetch.BrowserStats{Releases: 4, Live: 3, CacheHits: 0, Limit: DefaultMaxRequests,
			Stored: 2, ScriptCacheControl: "public, max-age=600"}},
		"second": {second, pagefetch.BrowserStats{Releases: 2, Live: 1, CacheHits: 2, Limit: DefaultMaxRequests}},
		"again":  {again, pagefetch.BrowserStats{Releases: 2, Live: 1, CacheHits: 2, Limit: DefaultMaxRequests}},
	} {
		if c.res.Browser == nil || *c.res.Browser != c.want {
			t.Errorf("%s page stats = %+v, want %+v", name, c.res.Browser, c.want)
		}
	}
}

// TestScriptCacheHonorsResponseDirectives: scripts whose response forbids
// storing them are fetched for every page.
func TestScriptCacheHonorsResponseDirectives(t *testing.T) {
	for _, cc := range []string{"no-store, max-age=600", "private, max-age=600", "max-age=0", ""} {
		srv, site := hashedSite(t, cc)
		f := newFetcher(t, &policies{}, Options{})
		var last *pagefetch.Result
		for _, page := range []string{"1", "2"} {
			res, err := renderPage(t, f, site, srv, page, 7)
			if err != nil {
				t.Fatal(err)
			}
			last = res
		}
		if got := srv.count(libPath) + srv.count(appPath); got != 4 {
			t.Errorf("Cache-Control %q: scripts requested %d times, want 4", cc, got)
		}
		if b := last.Browser; b == nil || b.Stored != 0 || b.NotStorable != 2 || b.CacheHits != 0 || b.ScriptCacheControl != cc {
			t.Errorf("Cache-Control %q: stats %+v", cc, b)
		}
	}
}

// TestScriptCacheIsPerCrawlAndExpires: a new crawl, an expired max-age and
// a request without a crawl all fetch the scripts again.
func TestScriptCacheIsPerCrawlAndExpires(t *testing.T) {
	srv, site := hashedSite(t, "max-age=600")
	f := newFetcher(t, &policies{}, Options{})
	steps := []struct {
		page  string
		crawl int64
		later time.Duration
		want  int // times each script has been requested after this page
	}{
		{"1", 1, 0, 1},
		{"2", 2, 0, 2},                // another crawl
		{"3", 2, 0, 2},                // same crawl: reused
		{"4", 2, 11 * time.Minute, 3}, // max-age 600 s has passed
		{"5", 0, 0, 4},                // no crawl: never cached
		{"6", 0, 0, 5},
	}
	for _, s := range steps {
		f.cache.mu.Lock()
		f.cache.now = func() time.Time { return time.Now().Add(s.later) }
		f.cache.mu.Unlock()
		if _, err := renderPage(t, f, site, srv, s.page, s.crawl); err != nil {
			t.Fatal(err)
		}
		if got := srv.count(libPath); got != s.want || srv.count(appPath) != s.want {
			t.Fatalf("after page %s (crawl %d): scripts requested %d/%d times, want %d", s.page, s.crawl, got, srv.count(appPath), s.want)
		}
	}
}

// TestCachedScriptPassesTheStopAndRobotsChecks: a cached script is not
// served once the site is stopped or robots.txt disallows it; the render
// fails as a live request would, and nothing more is sent.
func TestCachedScriptPassesTheStopAndRobotsChecks(t *testing.T) {
	t.Run("site stopped", func(t *testing.T) {
		srv, site := hashedSite(t, "max-age=600")
		p := &policies{}
		f := newFetcher(t, p, Options{})
		if _, err := renderPage(t, f, site, srv, "1", 7); err != nil {
			t.Fatal(err)
		}
		p.mu.Lock()
		p.stopFrom = p.authorized + 2 // the page passes, the first cached script does not
		p.mu.Unlock()
		_, err := renderPage(t, f, site, srv, "2", 7)
		fe := fetchErr(t, err)
		if fe.Kind != pagefetch.KindStopped {
			t.Fatalf("error = %v, want site stopped", err)
		}
		// The failed page is accounted for: the page itself was released,
		// nothing was answered from the cache.
		if b := fe.Browser; b == nil || b.Releases != 1 || b.CacheHits != 0 {
			t.Errorf("failed page stats = %+v, want 1 release and no cache hit", b)
		}
		got := srv.paths()
		if len(got) != 5 || got[0] != "/page/1" || got[3] != "/data/1.json" || got[4] != "/page/2" ||
			srv.count(libPath) != 1 || srv.count(appPath) != 1 {
			t.Fatalf("requests = %v; nothing after /page/2 may be sent", got)
		}
	})
	t.Run("robots.txt disallows", func(t *testing.T) {
		srv, site := hashedSite(t, "max-age=600")
		p := &policies{}
		f := newFetcher(t, p, Options{})
		if _, err := renderPage(t, f, site, srv, "1", 7); err != nil {
			t.Fatal(err)
		}
		p.mu.Lock()
		p.disallow = func(u string) bool { return strings.Contains(u, "/_b/") }
		p.mu.Unlock()
		_, err := renderPage(t, f, site, srv, "2", 7)
		fe := fetchErr(t, err)
		if fe.Kind != pagefetch.KindDisallowed {
			t.Fatalf("error = %v, want a robots.txt refusal", err)
		}
		if b := fe.Browser; b == nil || b.Releases != 1 || b.CacheHits != 0 || b.Limit != DefaultMaxRequests {
			t.Errorf("failed page stats = %+v", b)
		}
		if srv.count(libPath) != 1 || srv.count(appPath) != 1 || srv.count("/data/2.json") != 0 {
			t.Fatalf("requests = %v", srv.paths())
		}
	})
}

// TestScriptExpiringDuringTheChecksIsFetchedLive: a cached script that was
// fresh when found but expired while its checks ran (here the clock jumps
// during the stop check) is not served: it is fetched again through every
// network safeguard, and the page still renders.
func TestScriptExpiringDuringTheChecksIsFetchedLive(t *testing.T) {
	srv, site := hashedSite(t, "max-age=600")
	p := &policies{}
	f := newFetcher(t, p, Options{})
	if _, err := renderPage(t, f, site, srv, "1", 7); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	expireAt := p.authorized + 2 // the page's check passes; the first cached script's check moves the clock
	p.onAuthorize = func(n int) {
		if n == expireAt {
			f.cache.mu.Lock()
			f.cache.now = func() time.Time { return time.Now().Add(11 * time.Minute) }
			f.cache.mu.Unlock()
		}
	}
	p.mu.Unlock()
	res, err := renderPage(t, f, site, srv, "2", 7)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res.Body), "call 2 and its library") {
		t.Fatalf("page rendered without its content: %s", res.Body)
	}
	if srv.count(libPath) != 2 || srv.count(appPath) != 2 {
		t.Fatalf("scripts requested %d/%d times, want 2/2 (no expired script served): %v", srv.count(libPath), srv.count(appPath), srv.paths())
	}
	if b := res.Browser; b == nil || b.CacheHits != 0 || b.Live != 3 || b.Releases != 4 {
		t.Errorf("stats = %+v, want no cache hit, 3 live resources, 4 releases", b)
	}
	if got, sent := p.claimCount(), len(srv.paths()); got != sent {
		t.Errorf("%d releases for %d requests received", got, sent)
	}
}
