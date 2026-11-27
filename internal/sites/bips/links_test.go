package bips

import (
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
)

func TestCanonicalURL(t *testing.T) {
	const origin = "https://bips.dev"
	for path, want := range map[string]string{
		"/34":   "https://bips.dev/34/",
		"/34/":  "https://bips.dev/34/",
		"/034/": "https://bips.dev/34/",
		"/0/":   "https://bips.dev/0/",
	} {
		u, _ := url.Parse(origin + path)
		if got, ok := CanonicalURL(origin, u); !ok || got != want {
			t.Errorf("CanonicalURL(%q) = %q, %v; want %q", path, got, ok, want)
		}
	}
	for _, path := range []string{"/", "/authors", "/3/bip-0002.mediawiki", "/34/x/", "/bip-34/", "/34?x=1", "/-1/", "/99999999999999999999999/"} {
		u, _ := url.Parse(origin + path)
		if got, ok := CanonicalURL(origin, u); ok {
			t.Errorf("CanonicalURL(%q) = %q, want not a BIP page", path, got)
		}
	}
}

func TestIsListing(t *testing.T) {
	if !IsListing("https://bips.dev/") || !IsListing("http://fixture-server:8080/") {
		t.Error("home page is not a listing page")
	}
	for _, u := range []string{"https://bips.dev/9/", "https://bips.dev/?page=2", "https://bips.dev/authors"} {
		if IsListing(u) {
			t.Errorf("IsListing(%q) = true", u)
		}
	}
}

func followed(ls []sites.Link) []string {
	var out []string
	for _, l := range ls {
		if l.Follow == sites.Follow {
			out = append(out, l.URL)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func TestLinksFromBIPFixtures(t *testing.T) {
	tests := []struct {
		file, url string
		follow    []int
	}{
		// BIP 9 and 173 link to other BIPs as "/<n>", without the trailing slash.
		{"bip-0009.html", "https://bips.dev/9/", []int{16, 34, 65, 66, 68, 112, 113, 141}},
		{"bip-0173.html", "https://bips.dev/173/", []int{13, 16, 141, 142, 143, 350}},
		// BIP 3 links to other BIPs' source files (".mediawiki"), which are not BIP pages.
		{"bip-0003.html", "https://bips.dev/3/", nil},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			got, err := Links(tt.url, tt.url, readFixture(t, tt.file))
			if err != nil {
				t.Fatalf("Links() error = %v", err)
			}
			var want []string
			for _, n := range tt.follow {
				want = append(want, "https://bips.dev/"+strconv.Itoa(n)+"/")
			}
			slices.Sort(want)
			if f := followed(got); !reflect.DeepEqual(f, want) {
				t.Errorf("followed = %v\nwant       %v", f, want)
			}
			for _, l := range got {
				if l.URL == tt.url {
					t.Errorf("self link %+v", l)
				}
				if l.Follow != sites.RecordOnly && !l.Internal {
					t.Errorf("external link followed: %+v", l)
				}
				if l.Internal && l.Follow == sites.RecordOnly {
					if _, ok := CanonicalURL("https://bips.dev", mustParse(t, l.URL)); ok {
						t.Errorf("BIP page link recorded but not followed: %+v", l)
					}
				}
			}
			external := 0
			for _, l := range got {
				if !l.Internal {
					external++
				}
			}
			if tt.file != "bip-0009.html" && external == 0 {
				t.Errorf("no external links recorded")
			}
		})
	}
}

func TestLinksRecordsNonBIPPagesAndKeepsTexts(t *testing.T) {
	body := page("  BIP: 42\n  Title: X\n  Authors: A\n  Status: Draft\n  Type: Informational\n", `
<p><a href="/34">BIP 34</a> and <a href="/34/">again</a> and <a href="/034">zero</a> and <a href="/34">BIP 34</a></p>
<p><a href="/3/bip-0002.mediawiki">BIP 2 source</a> <a href="/authors">Authors</a> <a href="/42">This BIP</a> <a href="#x">frag</a></p>
<p><a href="https://github.com/bitcoin/bips">GitHub</a> <a href="http://bips.dev/34/">plain http</a></p>`)
	got, err := Links("https://bips.dev/42/", "https://bips.dev/42/", body)
	if err != nil {
		t.Fatal(err)
	}
	want := []sites.Link{
		{URL: "https://bips.dev/34/", Text: "BIP 34", Internal: true, Follow: sites.Follow},
		{URL: "https://bips.dev/34/", Text: "again", Internal: true, Follow: sites.Follow},
		{URL: "https://bips.dev/34/", Text: "zero", Internal: true, Follow: sites.Follow},
		{URL: "https://bips.dev/3/bip-0002.mediawiki", Text: "BIP 2 source", Internal: true},
		{URL: "https://bips.dev/authors", Text: "Authors", Internal: true},
		{URL: "https://github.com/bitcoin/bips", Text: "GitHub"},
		{URL: "http://bips.dev/34/", Text: "plain http"}, // other scheme: another origin, not crawled
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Links() =\n%+v\nwant\n%+v", got, want)
	}
}

func TestLinksOfTheHomePage(t *testing.T) {
	// A small stand-in for the home page (the real one is not saved yet).
	body := []byte(`<html><body><nav><a href="/">Home</a> <a href="/authors">Authors</a></nav>
<ul><li><a href="/1">BIP 1</a></li><li><a href="/2/">BIP 2</a></li><li><a href="/9">BIP 9</a></li></ul>
<footer><a href="https://github.com/nickmonad/bips.dev">Source</a></footer></body></html>`)
	got, err := Links("http://fixture-server:8080/", "http://fixture-server:8080/", body)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"http://fixture-server:8080/1/", "http://fixture-server:8080/2/", "http://fixture-server:8080/9/"}
	if f := followed(got); !reflect.DeepEqual(f, want) {
		t.Errorf("followed = %v, want %v", f, want)
	}
	if len(got) != 5 { // 3 BIPs, /authors, the source link; "/" is the page itself
		t.Errorf("links = %+v", got)
	}
}

func TestLinksAfterRedirect(t *testing.T) {
	// Requested as /9, served from /9/: relative links resolve against /9/,
	// and links to either form of the page itself are dropped.
	body := page("  BIP: 9\n  Title: X\n  Authors: A\n  Status: Draft\n  Type: Informational\n",
		`<p><a href="sub/">relative</a> <a href="/9">self</a> <a href="/9/">self again</a></p>`)
	got, err := Links("https://bips.dev/9", "https://bips.dev/9/", body)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].URL != "https://bips.dev/9/sub/" {
		t.Errorf("Links() = %+v", got)
	}
}

func TestLinksNeedsArticleOnBIPPages(t *testing.T) {
	if _, err := Links("https://bips.dev/9/", "https://bips.dev/9/", []byte("<html><body><a href='/1/'>x</a></body></html>")); err == nil {
		t.Error("Links() on a BIP page without <article> succeeded")
	}
}

func mustParse(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// TestSyntheticHomeLinks: from the seed (the home page), only canonical BIP
// URLs on the page's own origin are followed; navigation, sorting queries
// and external links are recorded only. On the demo origin an absolute
// bips.dev link is external, so the practice run never reaches bips.dev.
func TestSyntheticHomeLinks(t *testing.T) {
	home, err := SyntheticHome()
	if err != nil {
		t.Fatal(err)
	}
	for _, origin := range []string{"https://bips.dev", "http://fixture-server:8080"} {
		seed := origin + "/"
		if !IsListing(seed) {
			t.Fatalf("%s is not a listing page", seed)
		}
		got, err := Links(seed, seed, home)
		if err != nil {
			t.Fatalf("%s: %v", origin, err)
		}
		followed := map[string]bool{}
		recorded := map[string]bool{}
		for _, l := range got {
			if l.Follow == sites.RecordOnly {
				recorded[l.URL] = true
				continue
			}
			u, _ := url.Parse(l.URL)
			if c, ok := CanonicalURL(origin, u); !ok || c != l.URL || !l.Internal || l.Follow != sites.Follow {
				t.Errorf("%s: followed non-canonical link %+v", origin, l)
			}
			followed[l.URL] = true
		}
		want := map[string]bool{origin + "/3/": true, origin + "/9/": true, origin + "/173/": true}
		if !reflect.DeepEqual(followed, want) {
			t.Errorf("%s: followed %v, want %v", origin, followed, want)
		}
		for _, r := range []string{origin + "/authors/", origin + "/status/", origin + "/?sort=created",
			"https://github.com/nickmonad/bips.dev", "https://example.org/donate/"} {
			if !recorded[r] {
				t.Errorf("%s: %s not recorded", origin, r)
			}
		}
		if origin != "https://bips.dev" && !recorded["https://bips.dev/3/"] {
			t.Errorf("%s: the absolute bips.dev link must be recorded only, not followed", origin)
		}
	}
}
