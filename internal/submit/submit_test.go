package submit

import (
	"context"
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
		sites.Site{Name: "b", Scheme: "http", Host: "127.0.0.1:1002", Method: sites.FetchHTTP, FetchEnabled: true, Extract: extract},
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
	if site != "a" || !reflect.DeepEqual(urls, []string{"http://127.0.0.1:1001/9/", "http://127.0.0.1:1001/3/"}) {
		t.Errorf("Validate() = %q, %q", site, urls)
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
	calls int
}

func (f *fakeStore) CreateCrawlWithURLs(_ context.Context, site string, urls []string, _ store.CrawlOptions) (int64, []int64, error) {
	f.calls++
	f.site, f.urls = site, urls
	return 5, []int64{10, 11}, nil
}

func TestCrawl(t *testing.T) {
	st := &fakeStore{}
	id, ids, site, err := Crawl(context.Background(), st, registry(t), []string{"http://127.0.0.1:1001/9/", "http://127.0.0.1:1001/3/"})
	if err != nil || id != 5 || len(ids) != 2 || site != "a" {
		t.Fatalf("Crawl() = %d %v %q %v", id, ids, site, err)
	}
	if st.calls != 1 || st.site != "a" || len(st.urls) != 2 {
		t.Errorf("store got %d calls: %q %q", st.calls, st.site, st.urls)
	}

	// A rejected submission never reaches the store.
	st = &fakeStore{}
	_, _, _, err = Crawl(context.Background(), st, registry(t), []string{"http://127.0.0.1:1001/9/", "https://bips.dev/9/"})
	if err == nil || st.calls != 0 {
		t.Errorf("mixed submission: err = %v, store calls = %d", err, st.calls)
	}
}
