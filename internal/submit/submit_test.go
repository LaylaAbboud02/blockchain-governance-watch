package submit

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/store"
)

func registry(t *testing.T) *sites.Registry {
	t.Helper()
	extract := func(string, []byte) (document.Document, error) { return document.Document{}, nil }
	r, err := sites.NewRegistry(
		sites.Site{Name: "live", Scheme: "https", Host: "bips.dev", Method: sites.FetchHTTP, FetchEnabled: false, Extract: extract},
		sites.Site{Name: "a", Scheme: "http", Host: "127.0.0.1:1001", Method: sites.FetchHTTP, FetchEnabled: true, Extract: extract},
		sites.Site{Name: "b", Scheme: "http", Host: "127.0.0.1:1002", Method: sites.FetchHTTP, FetchEnabled: true, Extract: extract,
			Limits: sites.Limits{MaxPages: 250, MaxDepth: 1}},
	)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestValidate(t *testing.T) {
	site, urls, err := Validate(registry(t), []string{"http://127.0.0.1:1001/9/#x", "HTTP://127.0.0.1:1001/3/"})
	if err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if site.Name != "a" || !reflect.DeepEqual(urls, []string{"http://127.0.0.1:1001/9/", "http://127.0.0.1:1001/3/"}) {
		t.Errorf("Validate() = %q, %q", site.Name, urls)
	}
}

func TestValidateRejects(t *testing.T) {
	tests := map[string]struct {
		urls []string
		want string
	}{
		"no URLs":        {nil, "no URLs"},
		"unknown site":   {[]string{"https://example.org/"}, "no registered site"},
		"mixed sites":    {[]string{"http://127.0.0.1:1001/1/", "http://127.0.0.1:1002/2/"}, "one site per crawl"},
		"fetch disabled": {[]string{"https://bips.dev/9/"}, "fetching is disabled"},
		"duplicate":      {[]string{"http://127.0.0.1:1001/9/", "http://127.0.0.1:1001/9/#frag"}, "listed twice"},
		"relative":       {[]string{"/9/"}, ""},
		"too many":       {make([]string, MaxURLs+1), "at most"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, _, err := Validate(registry(t), tt.urls)
			if err == nil {
				t.Fatal("Validate() error = nil")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to mention %q", err, tt.want)
			}
		})
	}
}

type fakeStore struct {
	site  string
	urls  []string
	opts  store.CrawlOptions
	calls int
	stop  *store.SiteStop
}

func (f *fakeStore) ActiveSiteStop(context.Context, string) (store.SiteStop, bool, error) {
	if f.stop == nil {
		return store.SiteStop{}, false, nil
	}
	return *f.stop, true, nil
}

// A stopped site accepts no new crawl until it is resumed (D-51).
func TestCrawlRefusesAStoppedSite(t *testing.T) {
	st := &fakeStore{stop: &store.SiteStop{Kind: store.StopForbidden, Reason: "HTTP 403"}}
	_, _, _, _, err := Crawl(context.Background(), st, registry(t), []string{"http://127.0.0.1:1002/9/"}, Defaults())
	if !errors.Is(err, ErrSiteStopped) || st.calls != 0 {
		t.Errorf("Crawl() err = %v, %d crawls recorded; want ErrSiteStopped and none", err, st.calls)
	}
}

func (f *fakeStore) CreateCrawlWithURLs(_ context.Context, site string, urls []string, opts store.CrawlOptions) (int64, []int64, error) {
	f.calls++
	f.site, f.urls, f.opts = site, urls, opts
	return 5, []int64{10, 11}, nil
}

func TestCrawl(t *testing.T) {
	st := &fakeStore{}
	id, ids, site, opts, err := Crawl(context.Background(), st, registry(t), []string{"http://127.0.0.1:1002/9/", "http://127.0.0.1:1002/3/"}, Defaults())
	if err != nil || id != 5 || len(ids) != 2 || site.Name != "b" {
		t.Fatalf("Crawl() = %d %v %q %v", id, ids, site.Name, err)
	}
	want := store.CrawlOptions{Mode: store.ModeFull, MaxPages: 250, MaxDepth: 1}
	if st.calls != 1 || st.site != "b" || len(st.urls) != 2 || st.opts != want || opts != want {
		t.Errorf("store got %d calls: %q %q %+v (returned %+v)", st.calls, st.site, st.urls, st.opts, opts)
	}

	// A rejected submission never reaches the store.
	for name, tt := range map[string]struct {
		urls []string
		opts Options
	}{
		"mixed sites":            {[]string{"http://127.0.0.1:1001/9/", "https://bips.dev/9/"}, Defaults()},
		"fewer pages than seeds": {[]string{"http://127.0.0.1:1001/9/", "http://127.0.0.1:1001/3/"}, Options{MaxPages: 1, MaxDepth: 0}},
		"bad mode":               {[]string{"http://127.0.0.1:1001/9/"}, Options{Mode: "partial", MaxPages: SiteDefault, MaxDepth: SiteDefault}},
	} {
		st := &fakeStore{}
		if _, _, _, _, err := Crawl(context.Background(), st, registry(t), tt.urls, tt.opts); err == nil || st.calls != 0 {
			t.Errorf("%s: err = %v, store calls = %d", name, err, st.calls)
		}
	}
}

func TestResolve(t *testing.T) {
	withLimits := sites.Site{Name: "s", Limits: sites.Limits{MaxPages: 250, MaxDepth: 1}}
	noLimits := sites.Site{Name: "s"}
	tests := []struct {
		name  string
		site  sites.Site
		opts  Options
		seeds int
		want  store.CrawlOptions
		ok    bool
	}{
		{"site defaults", withLimits, Defaults(), 1, store.CrawlOptions{Mode: "full", MaxPages: 250, MaxDepth: 1}, true},
		{"no site limits: seeds only", noLimits, Defaults(), 3, store.CrawlOptions{Mode: "full", MaxPages: DefaultMaxPages, MaxDepth: 0}, true},
		{"default pages raised to the seed count", noLimits, Defaults(), 150, store.CrawlOptions{Mode: "full", MaxPages: 150, MaxDepth: 0}, true},
		{"explicit", withLimits, Options{Mode: "incremental", MaxPages: 10, MaxDepth: 0}, 2, store.CrawlOptions{Mode: "incremental", MaxPages: 10, MaxDepth: 0}, true},
		{"empty mode is full", withLimits, Options{MaxPages: 5, MaxDepth: 2}, 1, store.CrawlOptions{Mode: "full", MaxPages: 5, MaxDepth: 2}, true},
		{"zero pages", withLimits, Options{MaxPages: 0, MaxDepth: 0}, 1, store.CrawlOptions{}, false},
		{"too many pages", withLimits, Options{MaxPages: MaxMaxPages + 1, MaxDepth: 0}, 1, store.CrawlOptions{}, false},
		{"too deep", withLimits, Options{MaxPages: 5, MaxDepth: MaxMaxDepth + 1}, 1, store.CrawlOptions{}, false},
		{"negative depth", withLimits, Options{MaxPages: 5, MaxDepth: -2}, 1, store.CrawlOptions{}, false},
		{"fewer pages than seeds", withLimits, Options{MaxPages: 2, MaxDepth: 0}, 3, store.CrawlOptions{}, false},
	}
	for _, tt := range tests {
		got, err := tt.opts.Resolve(tt.site, tt.seeds)
		if tt.ok && (err != nil || got != tt.want) {
			t.Errorf("%s: Resolve() = %+v, %v; want %+v", tt.name, got, err, tt.want)
		}
		if !tt.ok && err == nil {
			t.Errorf("%s: Resolve() = %+v, want an error", tt.name, got)
		}
	}
}
