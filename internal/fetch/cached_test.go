package fetch

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
)

// TestAuthorizeCachedChecksWithoutSending (D-84): the checks before a
// cached answer are those of a live resource request that send nothing:
// method, origin and resource scope, robots.txt and the site stop. A
// refusal has the same kind as for a live request, and nothing is waited
// for, released or sent either way.
func TestAuthorizeCachedChecksWithoutSending(t *testing.T) {
	var sent int
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent++ }))
	defer srv.Close()
	site := localSite(t, srv.URL)
	site.Method, site.RenderWait, site.RateInterval = sites.FetchBrowser, "main", time.Millisecond
	site.InResourceScope = func(u string) bool { return strings.HasPrefix(u, srv.URL+"/r/") }
	gate := &fakeGate{decide: func(u string) error {
		if strings.HasSuffix(u, "/r/disallowed.js") {
			return ErrDisallowed
		}
		return nil
	}}
	stopped := false
	stopper := &fakeStopper{authorize: func(int) error {
		if stopped {
			return errStopped
		}
		return nil
	}}
	lim := &fakeLimiter{}
	f := newFetcher(t, Options{Gate: gate, Limiter: lim, Stopper: stopper})
	ctx := context.Background()

	if got, err := f.AuthorizeCached(ctx, site, srv.URL+"/r/app.js"); err != nil || got != srv.URL+"/r/app.js" {
		t.Fatalf("allowed script: %q, %v", got, err)
	}
	_, err := f.AuthorizeCached(ctx, site, srv.URL+"/page")
	wantFetchError(t, err, KindRefused, false)
	_, err = f.AuthorizeCached(ctx, site, "https://other.test/r/app.js")
	wantFetchError(t, err, KindRefused, false)
	_, err = f.AuthorizeCached(ctx, site, srv.URL+"/r/disallowed.js")
	wantFetchError(t, err, KindDisallowed, false)
	stopped = true
	_, err = f.AuthorizeCached(ctx, site, srv.URL+"/r/app.js")
	wantFetchError(t, err, KindStopped, true)

	httpSite := localSite(t, srv.URL)
	httpSite.RateInterval = time.Millisecond
	if _, err := f.AuthorizeCached(ctx, httpSite, srv.URL+"/r/app.js"); err == nil {
		t.Error("a plain-HTTP site's resource was authorized from the cache")
	}
	pilot := site
	pilot.PilotOnly = true
	stopped = false
	if _, err := f.AuthorizeCached(ctx, pilot, srv.URL+"/r/app.js"); !errors.Is(err, sites.ErrPilotRefused) {
		t.Errorf("pilot-only site without a pilot limiter: %v, want ErrPilotRefused (fail closed)", err)
	}
	lim.mu.Lock()
	defer lim.mu.Unlock()
	if sent != 0 || len(lim.calls) != 0 || len(lim.claims) != 0 {
		t.Errorf("sent %d, waits %v, claims %v; want nothing", sent, lim.calls, lim.claims)
	}
}

// TestReleasesAreCounted (D-84): every request released under a context
// is counted, a redirect and a release whose connection then fails
// included; a refusal before the release is not.
func TestReleasesAreCounted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved" {
			http.Redirect(w, r, "/page", http.StatusFound)
			return
		}
		htmlHandler("<p>ok</p>")(w, r)
	}))
	defer srv.Close()
	site := localSite(t, srv.URL)
	site.RateInterval = time.Millisecond
	gate := &fakeGate{decide: func(u string) error {
		if strings.HasSuffix(u, "/disallowed") {
			return ErrDisallowed
		}
		return nil
	}}
	f := newFetcher(t, Options{Gate: gate, Limiter: &fakeLimiter{}})
	rel := &Releases{}
	ctx := WithReleases(context.Background(), rel)

	if _, err := f.Fetch(ctx, site, srv.URL+"/moved"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Fetch(ctx, site, srv.URL+"/disallowed"); err == nil {
		t.Fatal("disallowed page fetched")
	}
	if n := rel.Count(); n != 2 {
		t.Fatalf("%d releases, want 2 (the request and its redirect)", n)
	}
	srv.Close()
	if _, err := f.Fetch(ctx, site, srv.URL+"/page"); err == nil {
		t.Fatal("fetch from a closed server succeeded")
	}
	if n := rel.Count(); n != 3 {
		t.Fatalf("%d releases, want 3: a release whose connection failed counts", n)
	}
}

// TestResultKeepsHeadersAndTiming: the final response's header and the
// request and response times are kept for the cache's decisions (D-84).
func TestResultKeepsHeadersAndTiming(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "max-age=600")
		w.Header().Add("Set-Cookie", "a=b")
		w.Header().Set("Vary", "Accept-Encoding")
		htmlHandler("<p>ok</p>")(w, r)
	}))
	defer srv.Close()
	res, err := newFetcher(t, Options{}).Fetch(context.Background(), localSite(t, srv.URL), srv.URL+"/page")
	if err != nil {
		t.Fatal(err)
	}
	if res.Header.Get("Cache-Control") != "max-age=600" || res.Header.Get("Set-Cookie") != "a=b" ||
		res.Header.Get("Vary") != "Accept-Encoding" || res.Header.Get("Date") == "" {
		t.Errorf("header = %v", res.Header)
	}
	if res.RequestedAt.IsZero() || res.FetchedAt.Before(res.RequestedAt) {
		t.Errorf("requested at %v, fetched at %v", res.RequestedAt, res.FetchedAt)
	}
}
