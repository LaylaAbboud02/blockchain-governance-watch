package forkcast

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/browser"
	pagefetch "github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/robots"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
)

func TestSiteDefinition(t *testing.T) {
	s := Site()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if s.FetchEnabled || s.Local || s.PilotOnly {
		t.Errorf("Site() must be disabled and not local (the production registry enables it pilot-only): %+v", s)
	}
	if s.Method != sites.FetchBrowser || !s.RequireRobotsTxt || s.InScope == nil || s.InResourceScope == nil {
		t.Errorf("Site B must be a browser site with a robots.txt requirement, a page scope and a resource scope")
	}
	if s.RateInterval != 2*time.Second || s.RenderMaxRequests != 40 || s.Limits != (sites.Limits{MaxPages: 121, MaxDepth: 1}) {
		t.Errorf("rate %v, render requests %d, limits %+v", s.RateInterval, s.RenderMaxRequests, s.Limits)
	}
	if got := s.MaxCrawlRequests(); got != 121*41+1 {
		t.Errorf("MaxCrawlRequests = %d", got)
	}
	if _, err := s.CheckPage(SeedURL); err == nil {
		t.Error("the disabled definition must refuse its seed")
	}
}

func TestClassifyAndScopes(t *testing.T) {
	const o = "https://forkcast.org"
	for raw, want := range map[string]struct {
		kind      Kind
		canonical string
		inScope   bool
	}{
		o + "/calls/":                {ListPage, o + "/calls/", true},
		o + "/calls":                 {ListPage, o + "/calls/", false}, // not canonical
		o + "/calls/acde/249/":       {CallPage, o + "/calls/acde/249/", true},
		o + "/calls/acdc/193/":       {CallPage, o + "/calls/acdc/193/", true},
		o + "/calls/acdt/040/":       {CallPage, o + "/calls/acdt/040/", true},
		o + "/calls/acdt/040":        {CallPage, o + "/calls/acdt/040/", false},
		o + "/calls/aa/003/":         {Other, "", false},
		o + "/calls/acde/":           {Other, "", false},
		o + "/calls/acde/249/x/":     {Other, "", false},
		o + "/calls/acde/12345/":     {Other, "", false},
		o + "/calls/acde/249/?tab=1": {Other, "", false},
		o + "/eips/7702/":            {Other, "", false},
		o + "/decisions/":            {Other, "", false},
		o + "/":                      {Other, "", false},
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		kind, canonical := Classify(o, u)
		if kind != want.kind || canonical != want.canonical {
			t.Errorf("Classify(%s) = %v %q, want %v %q", raw, kind, canonical, want.kind, want.canonical)
		}
		if got := InScope(raw); got != want.inScope {
			t.Errorf("InScope(%s) = %v, want %v", raw, got, want.inScope)
		}
		if InResourceScope(raw) {
			t.Errorf("InResourceScope(%s): a page is never a resource", raw)
		}
	}
	for raw, want := range map[string]bool{
		o + "/_astro/CallPage.vjQ_0P3N.js":                                     true,
		o + "/_astro/SiteNav.astro_astro_type_script_index_0_lang.B29unQJU.js": true,
		o + "/artifacts/acde/2026-04-09_234/tldr.json":                         true,
		o + "/artifacts/acdt/2026-11-24_105/transcript_corrected.vtt":          true,
		o + "/artifacts/acdc/2026-11-20_192/chat.txt":                          true,
		o + "/artifacts/acde/2026-04-09_234/key_decisions.json":                true,
		o + "/artifacts/aa/2026-09-01_003/tldr.json":                           false, // breakout: out of scope
		o + "/artifacts/acde/plan/open_action_items.json":                      false,
		o + "/_astro/Layout.DyPCkaJO.css":                                      false,
		o + "/_astro/x.js?v=1":                                                 false,
		o + "/api/calls.json":                                                  false,
		o + "/search-corpus.json":                                              false,
		o + "/search-light.json":                                               false,
		o + "/calls/acde/249/":                                                 false,
	} {
		if got := InResourceScope(raw); got != want {
			t.Errorf("InResourceScope(%s) = %v, want %v", raw, got, want)
		}
	}
}

// TestRobotsAllowsTheScope: the robots.txt the feasibility probe recorded on
// 2026-12-01 (testdata/robots.txt) allows every page and resource in scope
// for this crawler; its Disallow lines apply to Googlebot and Bingbot only.
func TestRobotsAllowsTheScope(t *testing.T) {
	rules := robots.Parse(fixture(t, "robots.txt"))
	for _, path := range []string{"/robots.txt", "/calls/", "/calls/acde/249/", "/_astro/CallPage.vjQ_0P3N.js",
		"/artifacts/acde/2026-04-09_234/tldr.json", "/search-corpus.json"} {
		if !rules.Allowed(pagefetch.ProductToken, path) {
			t.Errorf("robots.txt disallows %s for %s", path, pagefetch.ProductToken)
		}
	}
	if rules.Allowed("Googlebot", "/search-corpus.json") {
		t.Error("the fixture should disallow /search-corpus.json for Googlebot (check the fixture)")
	}
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// chromePath finds a local Chrome; without one the browser test is
// skipped, except in CI.
func chromePath(t *testing.T) string {
	t.Helper()
	var candidates []string
	if runtime.GOOS == "darwin" {
		candidates = append(candidates, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "headless-shell"} {
		if p, err := exec.LookPath(name); err == nil {
			candidates = append(candidates, p)
		}
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if os.Getenv("CI") != "" {
		t.Fatal("no Chrome or Chromium found; browser tests must run in CI")
	}
	t.Skip("no Chrome or Chromium found")
	return ""
}

// localSite is the production Site B definition on a local server, with a
// fast rate and a render timeout to match.
func localSite(t *testing.T, serverURL string) sites.Site {
	t.Helper()
	u, err := url.Parse(serverURL)
	if err != nil {
		t.Fatal(err)
	}
	s := Site()
	s.Name, s.Scheme, s.Host = "forkcast-practice", u.Scheme, u.Host
	s.FetchEnabled, s.Local, s.RateInterval, s.RenderTimeout = true, true, time.Millisecond, 10*time.Second
	// Scaled down like the rate; still not the default, so the site's own
	// transport (D-82) is the one used.
	s.TLSHandshakeTimeout = 2 * time.Second
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	return s
}

// TestRenderedSyntheticArchive renders the synthetic archive in a local
// headless Chrome with the production Site B definition (local origin): the
// listing leads to the past ACD calls only; a recent call's summary, which
// arrives after its transcript, is waited for (RenderSettle) and expanded
// (RenderClick); its key decisions and transcript are extracted, its chat is
// not; an older call has a transcript only; nothing is in the initial HTML.
func TestRenderedSyntheticArchive(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	h := SyntheticArchive{Calls: 12, SummaryDelay: 300 * time.Millisecond}.Handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	httpF, err := pagefetch.New(pagefetch.Options{Timeout: 5 * time.Second, MaxBytes: 1 << 20, Contact: "test@example.org"})
	if err != nil {
		t.Fatal(err)
	}
	bf, err := browser.New(browser.Options{HTTP: httpF, ExecPath: chromePath(t), MaxBytes: 1 << 20, RenderTimeout: 15 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer bf.Close()
	site := localSite(t, srv.URL)
	render := func(path string) *pagefetch.Result {
		t.Helper()
		res, err := bf.FetchWith(context.Background(), site, srv.URL+path, pagefetch.FetchOptions{})
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return res
	}

	list := render(ListPath)
	links, err := Links(list.RequestedURL, list.FinalURL, list.Body)
	if err != nil {
		t.Fatal(err)
	}
	var followed []string
	for _, l := range links {
		if l.Follow == sites.Follow {
			followed = append(followed, strings.TrimPrefix(l.URL, srv.URL))
		}
	}
	if len(followed) != 12 || followed[0] != SyntheticCallPath(0) || followed[11] != SyntheticCallPath(11) {
		t.Fatalf("the rendered listing leads to %v, want the 12 past ACD calls, newest first", followed)
	}

	recent := render(SyntheticCallPath(0))
	if strings.Contains(string(recent.InitialBody), "Synthetic transcript") || strings.Contains(string(recent.InitialBody), "data-timestamp") {
		t.Fatalf("initial body holds call content: %q", recent.InitialBody)
	}
	doc, err := Extract(recent.RequestedURL, recent.Body)
	if err != nil {
		t.Fatal(err)
	}
	text := blocksText(doc.Blocks)
	for _, want := range []string{"Summary (AI-generated by Forkcast)", "Synthetic summary of", "Synthetic action item",
		"Key Decisions (AI-generated by Forkcast)", "Synthetic decision of", "Transcript",
		"[00:04:00] Synthetic Speaker 1: Synthetic transcript line 1 of"} {
		if !strings.Contains(text, want) {
			t.Errorf("rendered recent call lacks %q", want)
		}
	}
	if strings.Contains(text, "chat message") {
		t.Error("the chat log was extracted")
	}
	if doc.Fields["summary"] != true || doc.Fields["key_decisions"] != true || doc.Fields["transcript_lines"] != 30 ||
		doc.Fields["transcript_turns"] != 15 || doc.Fields["editorial_provenance"] != EditorialProvenance {
		t.Errorf("fields = %v", doc.Fields)
	}

	old := render(SyntheticCallPath(11))
	doc, err = Extract(old.RequestedURL, old.Body)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Fields["summary"] != false || doc.Fields["key_decisions"] != false || doc.Fields["editorial_provenance"] != nil ||
		doc.Fields["transcript_lines"] != 30 {
		t.Errorf("transcript-only call fields = %v", doc.Fields)
	}

	mu.Lock()
	defer mu.Unlock()
	for path := range hits {
		u := srv.URL + path
		if path != "/robots.txt" && !InScope(u) && !InResourceScope(u) {
			t.Errorf("request outside the page and resource scopes: %s", path)
		}
	}
	if hits["/_astro/Layout.css"] != 0 {
		t.Error("the stylesheet was requested")
	}
}

// TestCacheableScripts (D-84): the 23 content-hashed scripts a call page
// loaded on 2026-12-01 may be reused within a crawl; unhashed scripts, call
// data and pages never.
func TestCacheableScripts(t *testing.T) {
	if Site().CacheableScript != CacheableScript {
		t.Fatal("the site does not declare its cacheable scripts")
	}
	for _, name := range []string{"CallPage.CdlpfDls", "GlobalSearchIsland.CZEN--WC", "KeyDecisionsSection.D8MJxVar",
		"SearchUi.D1vV2m0U", "SiteNav.astro_astro_type_script_index_0_lang.B29unQJU", "callSearch.MeqbLtrF",
		"callSeries.hts5YQb7", "calls._Ygtpm8C", "client.BxYkSJg_", "colors.BpCtjk7f", "eipMarkdownLinks.BDLsXqA7",
		"eips.Bku76XDj", "globalSearchBridge.CKI3d75k", "jsx-runtime.gUMWb2lq", "navigation.CcCNd8k_", "page.tougUCvb",
		"preload-helper.oCYlU9a4", "react-dom.DxH4unGq", "react.BWTvaE3c", "searchShortcuts.BSLnoaSs",
		"timestamp.Dr5iloD1", "upcomingCalls.CFzpAoaA", "CallsIndexPage.CRzE6d07"} {
		if p := "/_astro/" + name + ".js"; !CacheableScript.MatchString(p) {
			t.Errorf("%s is not cacheable", p)
		}
	}
	for _, p := range []string{"/_astro/app.js", "/_astro/calls.js", "/_astro/x.js", "/_astro/page.tougUCvb.css",
		"/artifacts/acdt/2026-04-20_078/config.json", "/artifacts/acdc/2026-11-26_192/transcript_corrected.vtt",
		"/calls/acdt/105/", "/other/page.tougUCvb.js", "/_astro/sub/page.tougUCvb.js"} {
		if CacheableScript.MatchString(p) {
			t.Errorf("%s is cacheable", p)
		}
	}
}
