package links

import (
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
)

func parse(t *testing.T, html string) *goquery.Document {
	t.Helper()
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(html))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

const page = `<html><body><article>
<a href="/34">BIP 34</a>
<a href="https://Example.org:443/x?b=2&a=1#frag">  External
   site </a>
<a href="../2/">Up two</a>
<a href="#section">Fragment only</a>
<a href="">Empty</a>
<a href="mailto:someone@example.org">Mail</a>
<a href="javascript:void(0)">JS</a>
<a href="http://[::1]:namedport/">Invalid</a>
<a href="/9/#abstract">Self with fragment</a>
<a href="/34">BIP 34</a>
<a href="/34">Same target, other text</a>
<a href="/img/"><img src="x.png" alt="Picture link"></a>
<a href="/titled/" title="Title text"></a>
<a>No href</a>
</article><nav><a href="/outside/">Outside root</a></nav></body></html>`

func TestExtract(t *testing.T) {
	doc := parse(t, page)
	base := mustURL(t, "https://bips.dev/9/")
	got := Extract(doc.Find("article"), base, "https://bips.dev/9/")
	want := []Link{
		{"https://bips.dev/34", "BIP 34"},
		{"https://example.org/x?a=1&b=2", "External site"},
		{"https://bips.dev/2/", "Up two"},
		{"https://bips.dev/34", "Same target, other text"},
		{"https://bips.dev/img/", "Picture link"},
		{"https://bips.dev/titled/", "Title text"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Extract() =\n%v\nwant\n%v", got, want)
	}
}

func TestBase(t *testing.T) {
	page := mustURL(t, "https://bips.dev/9/")
	for html, want := range map[string]string{
		`<html><head></head><body></body></html>`:                          "https://bips.dev/9/",
		`<html><head><base href="https://bips.dev/docs/"></head></html>`:   "https://bips.dev/docs/",
		`<html><head><base href="/other/"></head></html>`:                  "https://bips.dev/other/",
		`<html><head><base href="javascript:alert(1)"></head></html>`:      "https://bips.dev/9/",
		`<html><head><base href="ftp://files.example.org/"></head></html>`: "https://bips.dev/9/",
		`<html><head><base target="_blank"></head></html>`:                 "https://bips.dev/9/",
	} {
		if got := Base(parse(t, html), page).String(); got != want {
			t.Errorf("Base(%s) = %s, want %s", html, got, want)
		}
	}

	doc := parse(t, `<html><head><base href="https://bips.dev/docs/"></head><body><a href="intro/">Intro</a></body></html>`)
	got := Extract(doc.Selection, Base(doc, page), "https://bips.dev/9/")
	if len(got) != 1 || got[0].URL != "https://bips.dev/docs/intro/" {
		t.Errorf("links resolved against <base> = %v", got)
	}
}

func TestTextIsBounded(t *testing.T) {
	long := strings.Repeat("é", MaxTextLength+50)
	doc := parse(t, `<a href="/x/">`+long+`</a>`)
	got := Extract(doc.Selection, mustURL(t, "https://bips.dev/"), "https://bips.dev/")
	if len(got) != 1 || len([]rune(got[0].Text)) != MaxTextLength {
		t.Errorf("text length = %d runes, want %d", len([]rune(got[0].Text)), MaxTextLength)
	}
}
