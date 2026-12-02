package main

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/robots"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/forkcast"
)

func newHandler(t *testing.T) http.Handler {
	t.Helper()
	pages, err := bips.DemoPages()
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return withFailures(handler(pages, logger), logger)
}

func get(h http.Handler, path string, header http.Header) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range header {
		req.Header[k] = v
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHandlerServesOnlyDemoPages(t *testing.T) {
	h := newHandler(t)
	for _, path := range []string{"/3/", "/9/", "/173/"} {
		rec := get(h, path, nil)
		if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
			t.Errorf("%s: %d %q", path, rec.Code, rec.Header().Get("Content-Type"))
		}
		doc, err := bips.Extract("http://fixture-server:8080"+path, rec.Body.Bytes())
		if err != nil {
			t.Errorf("%s: served page does not extract: %v", path, err)
		} else if !strings.HasPrefix(doc.Title, "BIP ") {
			t.Errorf("%s: title %q", path, doc.Title)
		}
	}
	if rec := get(h, "/", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "SYNTHETIC FIXTURE") {
		t.Errorf("/: %d, want the synthetic home page", rec.Code)
	}
	for _, path := range []string{"/1/", "/9", "/authors/", "/../testdata/bip-0009.html"} {
		if rec := get(h, path, nil); rec.Code != 404 {
			t.Errorf("%s: status %d, want 404", path, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/9/", nil))
	if rec.Code != 404 {
		t.Errorf("POST: status %d, want 404", rec.Code)
	}
	if rec := get(h, "/healthz", nil); rec.Code != 200 {
		t.Errorf("/healthz: %d", rec.Code)
	}
}

// TestRobotsTxtIsBipsDevs: the practice run applies bips.dev's recorded
// rules, which allow every page for our crawler.
func TestRobotsTxtIsBipsDevs(t *testing.T) {
	rec := get(newHandler(t), "/robots.txt", nil)
	if rec.Code != 200 || rec.Body.String() != bips.RecordedRobotsTxt {
		t.Fatalf("/robots.txt: %d %q", rec.Code, rec.Body.String())
	}
	rules := robots.Parse(rec.Body.Bytes())
	for _, path := range []string{"/", "/9/", "/173/"} {
		if !rules.Allowed(fetch.ProductToken, path) {
			t.Errorf("%s disallowed", path)
		}
	}
}

// TestConditionalRequestsGet304: every page has a weak ETag and a
// Last-Modified date; a request repeating either gets 304 with no body.
func TestConditionalRequestsGet304(t *testing.T) {
	h := newHandler(t)
	etags := map[string]bool{}
	for _, path := range []string{"/", "/3/", "/9/", "/173/"} {
		first := get(h, path, nil)
		etag, lm := first.Header().Get("ETag"), first.Header().Get("Last-Modified")
		if !strings.HasPrefix(etag, `W/"`) || lm != "Thu, 26 Nov 2026 13:37:00 GMT" {
			t.Fatalf("%s: ETag %q, Last-Modified %q", path, etag, lm)
		}
		etags[etag] = true

		for name, header := range map[string]http.Header{
			"If-None-Match":     {"If-None-Match": {etag}},
			"If-Modified-Since": {"If-Modified-Since": {lm}},
			"both":              {"If-None-Match": {etag}, "If-Modified-Since": {lm}},
		} {
			rec := get(h, path, header)
			if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 || rec.Header().Get("ETag") != etag {
				t.Errorf("%s with %s: %d, %d bytes, ETag %q; want 304, no body", path, name, rec.Code, rec.Body.Len(), rec.Header().Get("ETag"))
			}
		}
		// A different ETag means the stored copy is stale: full response,
		// even if the date would match (If-None-Match takes precedence).
		rec := get(h, path, http.Header{"If-None-Match": {`W/"stale"`}, "If-Modified-Since": {lm}})
		if rec.Code != 200 || rec.Body.Len() == 0 {
			t.Errorf("%s with a stale ETag: %d, want 200 with the page", path, rec.Code)
		}
	}
	if len(etags) != 4 {
		t.Errorf("ETags are not distinct per page: %v", etags)
	}
}

// TestFailuresOnDemand: the demo server injects failures from query
// parameters (FAIL-5) and then serves the real fixture, which still extracts.
func TestFailuresOnDemand(t *testing.T) {
	h := newHandler(t)
	rec := get(h, "/9/?fail=429&retry_after=2&times=1", nil)
	if rec.Code != 429 || rec.Header().Get("Retry-After") != "2" {
		t.Fatalf("first request: %d Retry-After %q, want 429 with Retry-After 2", rec.Code, rec.Header().Get("Retry-After"))
	}
	rec = get(h, "/9/?fail=429&retry_after=2&times=1", nil)
	if rec.Code != 200 {
		t.Fatalf("second request: %d, want the page", rec.Code)
	}
	if _, err := bips.Extract("http://fixture-server:8080/9/?fail=429&retry_after=2&times=1", rec.Body.Bytes()); err != nil {
		t.Errorf("page after the failure does not extract: %v", err)
	}
	for range 3 {
		if rec := get(h, "/173/?fail=503", nil); rec.Code != 503 {
			t.Errorf("always-failing URL: %d, want 503", rec.Code)
		}
	}
	if rec := get(h, "/9/?fail=200", nil); rec.Code != 400 {
		t.Errorf("invalid failure: %d, want 400", rec.Code)
	}
}

// TestForkcastModeServesTheSyntheticArchive (D-85): the forkcast mode
// serves a plain-text robots.txt, the calls listing, call pages and their
// artifacts from the synthetic archive, plus the health check.
func TestForkcastModeServesTheSyntheticArchive(t *testing.T) {
	h := forkcastHandler(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if rec := get(h, "/healthz", nil); rec.Code != 200 {
		t.Errorf("/healthz: %d", rec.Code)
	}
	rec := get(h, "/robots.txt", nil)
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
		t.Errorf("/robots.txt: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	for _, path := range []string{forkcast.ListPath, forkcast.SyntheticCallPath(0), forkcast.SyntheticCallPath(forkcastCalls - 1), "/_astro/app.js"} {
		if rec := get(h, path, nil); rec.Code != 200 {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
	for _, path := range []string{forkcast.SyntheticCallPath(forkcastCalls + 5), "/eips/7702/"} {
		if rec := get(h, path, nil); rec.Code != 404 {
			t.Errorf("%s: %d, want 404", path, rec.Code)
		}
	}
}
