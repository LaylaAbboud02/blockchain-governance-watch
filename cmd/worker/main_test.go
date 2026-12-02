package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/browser"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/config"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/production"
)

// noChallenge is a rendered-page check that never stops the site, so a
// refusal can only come from the real-site switch.
type noChallenge struct{}

func (noChallenge) ObserveRendered(context.Context, sites.Site, string, []byte) error { return nil }

func load(t *testing.T, env map[string]string) config.Config {
	t.Helper()
	cfg, err := config.Load(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// TestBrowserWorkerRefusesRealSitesByDefault (D-85): a browser worker
// configured as the browser-worker container is (BROWSER_WORKER=true,
// BROWSER_REAL_SITES unset or "false") refuses a real site before any
// network access, even with a contact and a rendered-page check in place.
// Site B's production definition is pointed at a local server, which must
// receive no request. Only BROWSER_REAL_SITES=true, which the authorized
// host-browser operations set, allows real sites.
func TestBrowserWorkerRefusesRealSitesByDefault(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("page"))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	site := production.SiteB()
	site.Scheme, site.Host = u.Scheme, u.Host // still not Local: a real site
	if site.Local || site.Method != sites.FetchBrowser {
		t.Fatalf("test site must be a real browser site: %+v", site)
	}

	for name, env := range map[string]map[string]string{
		"unset":                   {"BROWSER_WORKER": "true"},
		"false (the container's)": {"BROWSER_WORKER": "true", "BROWSER_REAL_SITES": "false"},
	} {
		t.Run(name, func(t *testing.T) {
			env["CRAWLER_CONTACT"] = "crawler@example.org"
			cfg := load(t, env)
			hf, err := fetch.New(fetch.Options{Timeout: 5 * time.Second, MaxBytes: 1 << 20, Contact: cfg.CrawlerContact})
			if err != nil {
				t.Fatal(err)
			}
			opts := browserOptions(cfg, hf, noChallenge{})
			if opts.AllowRealSites {
				t.Fatal("AllowRealSites = true without BROWSER_REAL_SITES=true")
			}
			bf, err := browser.New(opts)
			if err != nil {
				t.Fatal(err)
			}
			defer bf.Close()
			_, err = bf.FetchWith(context.Background(), site, srv.URL+"/calls/", fetch.FetchOptions{})
			var fe *fetch.Error
			if !errors.Is(err, browser.ErrRealSite) || !errors.As(err, &fe) || fe.Kind != fetch.KindRefused || fe.Retryable {
				t.Errorf("FetchWith(real site) = %v, want a permanent ErrRealSite refusal", err)
			}
		})
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("the server received %d request(s); a real site must be refused before any network access", n)
	}

	// The authorized host-browser fallback sets it explicitly.
	cfg := load(t, map[string]string{"BROWSER_WORKER": "true", "BROWSER_REAL_SITES": "true"})
	if !browserOptions(cfg, nil, noChallenge{}).AllowRealSites {
		t.Error("BROWSER_REAL_SITES=true does not allow real sites")
	}
}
