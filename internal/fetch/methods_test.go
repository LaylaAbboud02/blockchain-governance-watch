package fetch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
)

// browserSite is localSite with the headless-browser fetch method.
func browserSite(t *testing.T, serverURL string) sites.Site {
	t.Helper()
	s := localSite(t, serverURL)
	s.Method, s.RenderWait = sites.FetchBrowser, "#content"
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestEachEntryPointRefusesTheOtherMethod(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		htmlHandler(page)(w, r)
	}))
	defer srv.Close()
	f := newFetcher(t, Options{})

	_, err := f.FetchWith(context.Background(), browserSite(t, srv.URL), srv.URL+"/", FetchOptions{})
	wantFetchError(t, err, KindRefused, false)
	_, err = f.FetchForBrowser(context.Background(), localSite(t, srv.URL), srv.URL+"/", FetchOptions{})
	wantFetchError(t, err, KindRefused, false)
	if n := hits.Load(); n != 0 {
		t.Fatalf("server got %d requests, want 0", n)
	}
}

func TestFetchForBrowserReturnsScriptsWithTheirAccept(t *testing.T) {
	var accept, ua atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		accept.Store(r.Header.Get("Accept"))
		ua.Store(r.Header.Get("User-Agent"))
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = w.Write([]byte("console.log(1)"))
	}))
	defer srv.Close()
	gate, limiter := &fakeGate{}, &fakeLimiter{}
	f := newFetcher(t, Options{Gate: gate, Limiter: limiter})
	site := browserSite(t, srv.URL)
	site.RateInterval = time.Millisecond

	res, err := f.FetchForBrowser(context.Background(), site, srv.URL+"/app.js", FetchOptions{Accept: "*/*"})
	if err != nil {
		t.Fatal(err)
	}
	// Not HTML, so not a page outcome; the browser fetcher gives it to the
	// browser as it is.
	if res.StatusCode != 200 || string(res.Body) != "console.log(1)" || res.ContentType != "text/javascript" {
		t.Fatalf("result = %d %q %q", res.StatusCode, res.ContentType, res.Body)
	}
	if accept.Load() != "*/*" || ua.Load() != testUA {
		t.Fatalf("Accept = %v, User-Agent = %v", accept.Load(), ua.Load())
	}
	if len(gate.checked) != 1 || len(limiter.calls) != 1 {
		t.Fatalf("gate calls %v, limiter calls %v; want one each", gate.checked, limiter.calls)
	}
	if f.UserAgent() != testUA {
		t.Fatalf("UserAgent() = %q", f.UserAgent())
	}
}

func TestFetchRobotsServesBrowserSites(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("User-agent: *\nDisallow: /private\n"))
	}))
	defer srv.Close()
	f := newFetcher(t, Options{})
	res, err := f.FetchRobots(context.Background(), browserSite(t, srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 {
		t.Fatalf("status = %d", res.StatusCode)
	}
}

type recordingFetcher struct{ calls []string }

func (r *recordingFetcher) FetchWith(_ context.Context, site sites.Site, rawURL string, _ FetchOptions) (*Result, error) {
	r.calls = append(r.calls, string(site.Method)+" "+rawURL)
	return &Result{RequestedURL: rawURL}, nil
}

func TestMethodsRoutesBySiteMethod(t *testing.T) {
	httpF, browserF := &recordingFetcher{}, &recordingFetcher{}
	m := Methods{sites.FetchHTTP: httpF, sites.FetchBrowser: browserF}
	static := localSite(t, "http://127.0.0.1:1")
	rendered := browserSite(t, "http://127.0.0.1:2")

	if _, err := m.FetchWith(context.Background(), static, "http://127.0.0.1:1/a", FetchOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.FetchWith(context.Background(), rendered, "http://127.0.0.1:2/b", FetchOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(httpF.calls) != 1 || httpF.calls[0] != "http http://127.0.0.1:1/a" {
		t.Fatalf("HTTP fetcher calls = %v", httpF.calls)
	}
	if len(browserF.calls) != 1 || browserF.calls[0] != "browser http://127.0.0.1:2/b" {
		t.Fatalf("browser fetcher calls = %v", browserF.calls)
	}

	// The services configure no browser yet: a browser site is refused.
	_, err := Methods{sites.FetchHTTP: httpF}.FetchWith(context.Background(), rendered, "http://127.0.0.1:2/b", FetchOptions{})
	wantFetchError(t, err, KindRefused, false)
	if len(browserF.calls) != 1 {
		t.Fatal("refused fetch reached a fetcher")
	}
}
