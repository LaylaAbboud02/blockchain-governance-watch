package browser

// Tests of the Site B safeguards (D-80): the resource scope, the per-site
// request limit and render bound, settling, clicking every expander, and
// checking a page that never becomes ready for a bot challenge.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	pagefetch "github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
)

// scriptedSite serves /page (a shell loading /app.js) and /app.js, which runs
// script; extra handlers are added to the mux.
func scriptedSite(t *testing.T, script string, extra map[string]string) *server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/page", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!DOCTYPE html><html><head><script src="/app.js" defer></script></head><body></body></html>`))
	})
	mux.HandleFunc("/app.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = w.Write([]byte(script))
	})
	for path, body := range extra {
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
		})
	}
	return newServer(t, mux)
}

// TestPageScopeDoesNotBlockResources: a site whose page scope admits only
// /page still loads the page's script and data (its resource scope admits
// them), and they are checked against the resource scope, not the page scope.
func TestPageScopeDoesNotBlockResources(t *testing.T) {
	srv := scriptedSite(t, `fetch("/data/1.json").then(r => r.json()).then(d => {
  const c = document.createElement("div"); c.id = "content"; c.textContent = d.text; document.body.append(c); });`,
		map[string]string{"/data/1.json": `{"text":"loaded through the resource scope"}`})
	site := browserSite(t, srv.URL)
	site.InScope = func(u string) bool { return u == srv.URL+"/page" }
	site.InResourceScope = func(u string) bool { return u == srv.URL+"/app.js" || strings.HasPrefix(u, srv.URL+"/data/") }
	f := newFetcher(t, &policies{}, Options{})
	res, err := f.FetchWith(context.Background(), site, srv.URL+"/page", pagefetch.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res.Body), "loaded through the resource scope") {
		t.Fatalf("rendered body lacks the data: %s", res.Body)
	}
}

// TestOutOfScopeResourceEndsTheRender: a same-origin data request outside
// the resource scope is never sent, and the page is not stored without it:
// the render fails (not retried) instead of reading an incomplete page.
func TestOutOfScopeResourceEndsTheRender(t *testing.T) {
	srv := scriptedSite(t, `const c = document.createElement("div"); c.id = "content"; document.body.append(c);
fetch("/private/data.json");`, map[string]string{"/private/data.json": `{}`})
	site := browserSite(t, srv.URL)
	site.InResourceScope = func(u string) bool { return u == srv.URL+"/app.js" }
	site.RenderSettle = 300 * time.Millisecond
	f := newFetcher(t, &policies{}, Options{})
	res, err := f.FetchWith(context.Background(), site, srv.URL+"/page", pagefetch.FetchOptions{})
	fe := fetchErr(t, err)
	if fe.Kind != pagefetch.KindRefused || fe.Retryable || res != nil {
		t.Fatalf("result %v, error %v; want a permanent refusal and no page", res, err)
	}
	if got := srv.paths(); !slices.Equal(got, []string{"/page", "/app.js"}) {
		t.Fatalf("site requests = %v; the out-of-scope resource must not be sent", got)
	}
}

// TestSiteRequestLimitOverridesTheDefault: a site's RenderMaxRequests bounds
// its pages, whatever the fetcher's default.
func TestSiteRequestLimitOverridesTheDefault(t *testing.T) {
	srv := newServer(t, fixtureMux(t))
	site := browserSite(t, srv.URL)
	site.RenderMaxRequests = 1
	f := newFetcher(t, &policies{}, Options{RenderTimeout: 3 * time.Second})
	if _, err := f.FetchWith(context.Background(), site, srv.URL+"/action/1", pagefetch.FetchOptions{}); err == nil {
		t.Fatal("rendered with a data request beyond the site's limit")
	}
	if got := srv.paths(); !slices.Equal(got, []string{"/action/1", "/app.js"}) {
		t.Fatalf("site requests = %v, want the page and one request", got)
	}
}

// TestRenderTimeoutBelowTheSiteNeedIsRefused: a fetcher whose render timeout
// cannot cover the site's rate-limited requests sends nothing.
func TestRenderTimeoutBelowTheSiteNeedIsRefused(t *testing.T) {
	srv := newServer(t, fixtureMux(t))
	site := browserSite(t, srv.URL)
	site.RenderTimeout = time.Minute
	f := newFetcher(t, &policies{}, Options{RenderTimeout: 10 * time.Second})
	_, err := f.FetchWith(context.Background(), site, srv.URL+"/action/1", pagefetch.FetchOptions{})
	if fe := fetchErr(t, err); fe.Kind != pagefetch.KindRefused || !errors.Is(err, ErrRenderTimeoutTooShort) {
		t.Fatalf("error = %v, want ErrRenderTimeoutTooShort", err)
	}
	if got := srv.paths(); len(got) != 0 {
		t.Fatalf("site requests = %v, want none", got)
	}
}

// TestSettleWaitsForLaterData: content loaded by a request that starts after
// RenderWait matched is in the DOM that is read.
func TestSettleWaitsForLaterData(t *testing.T) {
	script := `const c = document.createElement("div"); c.id = "content"; document.body.append(c);
setTimeout(() => fetch("/late.json").then(r => r.json()).then(d => {
  const s = document.createElement("p"); s.id = "late"; s.textContent = d.text; document.body.append(s); }), 200);`
	srv := scriptedSite(t, script, map[string]string{"/late.json": `{"text":"late summary"}`})
	site := browserSite(t, srv.URL)
	f := newFetcher(t, &policies{}, Options{})

	res, err := f.FetchWith(context.Background(), site, srv.URL+"/page", pagefetch.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(res.Body), "late summary") {
		t.Log("without settling the late data happened to be read too (timing); the settled render is checked next")
	}
	site.RenderSettle = 500 * time.Millisecond
	res, err = f.FetchWith(context.Background(), site, srv.URL+"/page", pagefetch.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res.Body), "late summary") {
		t.Fatalf("settled render lacks the late data: %s", res.Body)
	}
}

// TestEveryExpanderIsClicked: all RenderClick buttons are clicked once.
func TestEveryExpanderIsClicked(t *testing.T) {
	script := `for (const id of ["a", "b"]) {
  const b = document.createElement("button"); b.className = "more"; b.setAttribute("aria-expanded", "false");
  b.onclick = () => { b.setAttribute("aria-expanded", "true"); const p = document.createElement("p"); p.textContent = "expanded " + id; document.body.append(p); };
  document.body.append(b);
}
const c = document.createElement("div"); c.id = "content"; document.body.append(c);`
	srv := scriptedSite(t, script, nil)
	site := browserSite(t, srv.URL)
	site.RenderClick, site.RenderClickWait = `button.more[aria-expanded="false"]`, `button.more[aria-expanded="true"]`
	f := newFetcher(t, &policies{}, Options{})
	res, err := f.FetchWith(context.Background(), site, srv.URL+"/page", pagefetch.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"expanded a", "expanded b"} {
		if !strings.Contains(string(res.Body), want) {
			t.Errorf("rendered body lacks %q", want)
		}
	}
}

// TestChallengeBeforeReadinessStopsTheSite: a challenge that replaces the
// content, so RenderWait never matches, stops the site instead of passing
// for a slow page (a render timeout that would be retried).
func TestChallengeBeforeReadinessStopsTheSite(t *testing.T) {
	srv := scriptedSite(t, `const c = document.createElement("div"); c.className = "cf-turnstile"; document.body.append(c);`, nil)
	obs := &challengeObserver{}
	f := newFetcher(t, &policies{}, Options{Rendered: obs, RenderTimeout: 3 * time.Second})
	res, err := f.FetchWith(context.Background(), browserSite(t, srv.URL), srv.URL+"/page", pagefetch.FetchOptions{})
	if fe := fetchErr(t, err); fe.Kind != pagefetch.KindStopped || !errors.Is(err, pagefetch.ErrSiteStopped) || res != nil {
		t.Fatalf("result %v, error %v; want a site stop", res, err)
	}
	if len(obs.checked) != 1 {
		t.Errorf("checked %v, want the unready page once", obs.checked)
	}
}

// TestUnreadyPageWithoutChallengeTimesOut: a page that never becomes ready
// and shows no challenge is checked, then fails as a retryable timeout.
func TestUnreadyPageWithoutChallengeTimesOut(t *testing.T) {
	srv := scriptedSite(t, `document.body.append(document.createElement("p"));`, nil)
	obs := &challengeObserver{}
	f := newFetcher(t, &policies{}, Options{Rendered: obs, RenderTimeout: 4 * time.Second})
	_, err := f.FetchWith(context.Background(), browserSite(t, srv.URL), srv.URL+"/page", pagefetch.FetchOptions{})
	if fe := fetchErr(t, err); fe.Kind != pagefetch.KindTimeout || !fe.Retryable || !errors.Is(err, errNotReady) {
		t.Fatalf("error = %v, want a retryable not-ready timeout", err)
	}
	if len(obs.checked) != 1 {
		t.Errorf("checked %v, want the unready page once", obs.checked)
	}
}

// TestReadinessEndsBeforeAnEarlierDeadline reproduces the CI failure of
// 2026-12-01: readiness was timed from when the tab was ready, so when the
// render's own deadline came first (slow tab set-up there; an earlier caller
// deadline here) the page was closed without the challenge check. Readiness
// now ends a reserve before the render's real deadline: the unready page is
// still checked, and a challenge on it still stops the site.
func TestReadinessEndsBeforeAnEarlierDeadline(t *testing.T) {
	for name, tt := range map[string]struct {
		script string
		kind   pagefetch.Kind
	}{
		"no challenge": {`document.body.append(document.createElement("p"));`, pagefetch.KindTimeout},
		"challenge":    {`const c = document.createElement("div"); c.className = "cf-turnstile"; document.body.append(c);`, pagefetch.KindStopped},
	} {
		srv := scriptedSite(t, tt.script, nil)
		obs := &challengeObserver{}
		// Render timeout 12 s (reserve 3 s), but the caller's deadline is 5 s away.
		f := newFetcher(t, &policies{}, Options{Rendered: obs, RenderTimeout: 12 * time.Second})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, err := f.FetchWith(ctx, browserSite(t, srv.URL), srv.URL+"/page", pagefetch.FetchOptions{})
		cancel()
		if fe := fetchErr(t, err); fe.Kind != tt.kind {
			t.Errorf("%s: error = %v, want kind %s", name, err, tt.kind)
		}
		if tt.kind == pagefetch.KindTimeout && !errors.Is(err, errNotReady) {
			t.Errorf("%s: error = %v, want the not-ready timeout", name, err)
		}
		if len(obs.checked) != 1 {
			t.Errorf("%s: checked %v, want the unready page once", name, obs.checked)
		}
	}
}
