package webui

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newTestServer(t *testing.T, apiBaseURL string) http.Handler {
	t.Helper()
	srv, err := New(slog.New(slog.NewTextHandler(io.Discard, nil)), apiBaseURL, http.DefaultClient)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return srv.Routes()
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestIndexShowsAPIStatus(t *testing.T) {
	healthyAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer healthyAPI.Close()

	failingAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failingAPI.Close()

	stoppedAPI := httptest.NewServer(http.NotFoundHandler())
	stoppedAPI.Close() // connection refused

	tests := []struct {
		name       string
		apiBaseURL string
		wantStatus string
	}{
		{"healthy API", healthyAPI.URL, "ok"},
		{"API trailing slash", healthyAPI.URL + "/", "ok"},
		{"API returns 503", failingAPI.URL, "unreachable"},
		{"API not running", stoppedAPI.URL, "unreachable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := get(t, newTestServer(t, tt.apiBaseURL), "/")

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
			}
			if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
				t.Errorf("Content-Type = %q", got)
			}
			body := rec.Body.String()
			want := `class="badge badge-` + tt.wantStatus + `">` + tt.wantStatus + `<`
			if !strings.Contains(body, want) {
				t.Errorf("body does not contain %q:\n%s", want, body)
			}
			if !strings.Contains(body, "<title>Blockchain Governance Watch</title>") {
				t.Error("body is missing the layout title")
			}
		})
	}
}

func TestHealthz(t *testing.T) {
	rec := get(t, newTestServer(t, "http://api.invalid"), "/healthz")
	if rec.Code != http.StatusOK || rec.Body.String() != "ok\n" {
		t.Errorf("GET /healthz = %d %q, want 200 \"ok\\n\"", rec.Code, rec.Body.String())
	}
}

func TestStaticAssetsAreServed(t *testing.T) {
	rec := get(t, newTestServer(t, "http://api.invalid"), "/static/app.css")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/css") {
		t.Errorf("Content-Type = %q, want text/css", got)
	}
}

func TestRenderUnknownPageReturns500(t *testing.T) {
	srv, err := New(slog.New(slog.NewTextHandler(io.Discard, nil)), "http://api.invalid", http.DefaultClient)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	rec := httptest.NewRecorder()
	srv.render(rec, httptest.NewRequest(http.MethodGet, "/", nil), "missing", nil)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
}
