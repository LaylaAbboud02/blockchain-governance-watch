package fetch

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
)

// TestResourceFetchUsesTheResourceScope (D-80): a browser page's scripts and
// data files, and their redirects, are checked against the site's resource
// scope, never its page scope; a page fetch is never admitted by a resource
// rule. Refused URLs are never requested.
func TestResourceFetchUsesTheResourceScope(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/r/moved.js":
			http.Redirect(w, r, "/r/app.js", http.StatusFound)
		case "/r/to-page.js":
			http.Redirect(w, r, "/page", http.StatusFound)
		default:
			w.Header().Set("Content-Type", "text/javascript")
			_, _ = w.Write([]byte("// ok"))
		}
	}))
	defer srv.Close()
	site := localSite(t, srv.URL)
	site.Method, site.RenderWait = sites.FetchBrowser, "main"
	site.InScope = func(u string) bool { return u == srv.URL+"/page" }
	site.InResourceScope = func(u string) bool { return strings.HasPrefix(u, srv.URL+"/r/") }
	f := newFetcher(t, Options{})
	ctx := context.Background()

	res, err := f.FetchResourceForBrowser(ctx, site, srv.URL+"/r/moved.js", FetchOptions{Accept: "*/*"})
	if err != nil || res.StatusCode != 200 || res.FinalURL != srv.URL+"/r/app.js" {
		t.Fatalf("resource redirect inside the resource scope: %+v, %v", res, err)
	}
	if _, err := f.FetchResourceForBrowser(ctx, site, srv.URL+"/r/to-page.js", FetchOptions{}); !errors.Is(err, ErrRedirectNotAllowed) {
		t.Errorf("resource redirected to a page: %v, want ErrRedirectNotAllowed", err)
	}
	if _, err := f.FetchResourceForBrowser(ctx, site, srv.URL+"/page", FetchOptions{}); !errors.Is(err, sites.ErrOutOfScope) {
		t.Errorf("page fetched as a resource: %v, want ErrOutOfScope", err)
	}
	if _, err := f.FetchForBrowser(ctx, site, srv.URL+"/r/app.js", FetchOptions{}); !errors.Is(err, sites.ErrOutOfScope) {
		t.Errorf("resource fetched as a page: %v, want ErrOutOfScope", err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"/r/moved.js", "/r/app.js", "/r/to-page.js"}
	if strings.Join(seen, ",") != strings.Join(want, ",") {
		t.Errorf("server saw %v, want %v (no refused URL requested)", seen, want)
	}
}
