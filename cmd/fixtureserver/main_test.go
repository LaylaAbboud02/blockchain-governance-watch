package main

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
)

func TestHandlerServesOnlyFixtures(t *testing.T) {
	pages, err := bips.Fixtures()
	if err != nil {
		t.Fatal(err)
	}
	h := handler(pages, slog.New(slog.NewTextHandler(io.Discard, nil)))

	for _, path := range []string{"/3/", "/9/", "/173/"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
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
	for _, path := range []string{"/", "/1/", "/9", "/robots.txt", "/../testdata/bip-0009.html"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != 404 {
			t.Errorf("%s: status %d, want 404", path, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/9/", nil))
	if rec.Code != 404 {
		t.Errorf("POST: status %d, want 404", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != 200 {
		t.Errorf("/healthz: %d", rec.Code)
	}
}
