package fetch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// validatingServer answers 304 when the request's validators match.
func validatingServer(t *testing.T, etag, lastModified string) (*httptest.Server, func() []http.Header) {
	var mu sync.Mutex
	var seen []http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Clone())
		mu.Unlock()
		if r.URL.Path == "/old" {
			http.Redirect(w, r, "/new", http.StatusMovedPermanently)
			return
		}
		if etag != "" {
			w.Header().Set("ETag", etag)
		}
		if lastModified != "" {
			w.Header().Set("Last-Modified", lastModified)
		}
		if (etag != "" && r.Header.Get("If-None-Match") == etag) ||
			(etag == "" && lastModified != "" && r.Header.Get("If-Modified-Since") == lastModified) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		htmlHandler(page)(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []http.Header {
		mu.Lock()
		defer mu.Unlock()
		return append([]http.Header(nil), seen...)
	}
}

func TestConditionalRequestGets304(t *testing.T) {
	const etag, lm = `W/"v1"`, "Thu, 26 Nov 2026 05:46:21 GMT"
	srv, seen := validatingServer(t, etag, lm)
	f := newFetcher(t, Options{})
	site := localSite(t, srv.URL)

	r, err := f.FetchWith(context.Background(), site, srv.URL+"/9/", FetchOptions{Conditional: Conditional{ETag: etag, LastModified: lm}})
	if err != nil {
		t.Fatal(err)
	}
	if r.Outcome != NotModified || r.StatusCode != 304 || !r.Conditional || len(r.Body) != 0 || r.ETag != etag {
		t.Errorf("result = %s %d conditional=%v body=%d etag=%q", r.Outcome, r.StatusCode, r.Conditional, len(r.Body), r.ETag)
	}
	h := seen()[0]
	if h.Get("If-None-Match") != etag || h.Get("If-Modified-Since") != lm || h.Get("Cache-Control") != "" {
		t.Errorf("request headers = %v", h)
	}
}

func TestOnlyAvailableValidatorsAreSent(t *testing.T) {
	const lm = "Thu, 26 Nov 2026 05:46:21 GMT"
	srv, seen := validatingServer(t, "", lm)
	f := newFetcher(t, Options{})
	r, err := f.FetchWith(context.Background(), localSite(t, srv.URL), srv.URL+"/9/", FetchOptions{Conditional: Conditional{LastModified: lm}})
	if err != nil || r.Outcome != NotModified {
		t.Fatalf("Last-Modified only: %+v, %v", r, err)
	}
	if h := seen()[0]; h.Get("If-Modified-Since") != lm || h.Values("If-None-Match") != nil {
		t.Errorf("request headers = %v", h)
	}
}

func TestUnconditionalRequestSendsNoValidators(t *testing.T) {
	srv, seen := validatingServer(t, `"v1"`, "Thu, 26 Nov 2026 05:46:21 GMT")
	f := newFetcher(t, Options{})
	for _, fetch := range []func() (*Result, error){
		func() (*Result, error) { return f.Fetch(context.Background(), localSite(t, srv.URL), srv.URL+"/9/") },
		func() (*Result, error) {
			return f.FetchWith(context.Background(), localSite(t, srv.URL), srv.URL+"/9/", FetchOptions{})
		},
	} {
		r, err := fetch()
		if err != nil || r.Outcome != OK || r.Conditional {
			t.Errorf("unconditional fetch = %+v, %v", r, err)
		}
	}
	for _, h := range seen() {
		if h.Values("If-None-Match") != nil || h.Values("If-Modified-Since") != nil {
			t.Errorf("unconditional request carried validators: %v", h)
		}
	}
}

func TestNoCacheRecoveryRequest(t *testing.T) {
	srv, seen := validatingServer(t, `"v1"`, "")
	r, err := newFetcher(t, Options{}).FetchWith(context.Background(), localSite(t, srv.URL), srv.URL+"/9/", FetchOptions{NoCache: true})
	if err != nil || r.Outcome != OK {
		t.Fatalf("%+v, %v", r, err)
	}
	h := seen()[0]
	if h.Get("Cache-Control") != "no-cache" || h.Get("Pragma") != "no-cache" || h.Values("If-None-Match") != nil {
		t.Errorf("recovery request headers = %v", h)
	}
}

func TestValidatorsFollowSameSiteRedirects(t *testing.T) {
	srv, seen := validatingServer(t, `"v1"`, "")
	r, err := newFetcher(t, Options{Gate: &fakeGate{}, Limiter: &fakeLimiter{}}).FetchWith(context.Background(),
		limitedSite(t, srv.URL), srv.URL+"/old", FetchOptions{Conditional: Conditional{ETag: `"v1"`}})
	if err != nil || r.Outcome != NotModified || r.FinalURL != srv.URL+"/new" {
		t.Fatalf("%+v, %v", r, err)
	}
	if h := seen(); len(h) != 2 || h[1].Get("If-None-Match") != `"v1"` {
		t.Errorf("redirect hop headers = %v", h)
	}
}
