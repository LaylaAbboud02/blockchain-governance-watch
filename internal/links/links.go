// Package links extracts the links a page contains (T4-11) with goquery.
// It is site-agnostic: site adapters choose the root to extract from and
// decide which links to follow.
package links

import (
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/PuerkitoBio/goquery"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/urlnorm"
)

// MaxTextLength bounds stored link text (in characters).
const MaxTextLength = 500

// Link is one link on a page: the normalized absolute target and its text.
type Link struct {
	URL  string
	Text string
}

// Base returns the URL that relative links on the page resolve against: the
// document's <base href> when it is a valid http(s) URL, otherwise pageURL
// (the URL the page was finally served from).
func Base(doc *goquery.Document, pageURL *url.URL) *url.URL {
	href, ok := doc.Find("base[href]").First().Attr("href")
	if !ok {
		return pageURL
	}
	b, err := pageURL.Parse(strings.TrimSpace(href))
	if err != nil || (b.Scheme != "http" && b.Scheme != "https") || b.Host == "" {
		return pageURL
	}
	return b
}

// Extract returns the distinct links of the <a href> elements under root, in
// document order. Targets are resolved against base and normalized; links
// that are empty, fragment-only, not http(s), invalid, or that point back to
// the page itself (self, a normalized URL) are left out. A target that
// appears with different texts is returned once per text.
func Extract(root *goquery.Selection, base *url.URL, self string) []Link {
	var out []Link
	seen := map[Link]bool{}
	root.Find("a[href]").Each(func(_ int, a *goquery.Selection) {
		href := strings.TrimSpace(a.AttrOr("href", ""))
		if href == "" || strings.HasPrefix(href, "#") {
			return
		}
		target, err := base.Parse(href)
		if err != nil || (target.Scheme != "http" && target.Scheme != "https") {
			return
		}
		norm, err := urlnorm.Normalize(target.String())
		if err != nil || norm == self {
			return
		}
		l := Link{URL: norm, Text: text(a)}
		if !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	})
	return out
}

// text is the link's visible text, or its title or image alt text when it
// has none, with whitespace collapsed and length bounded.
func text(a *goquery.Selection) string {
	t := collapse(a.Text())
	if t == "" {
		t = collapse(a.AttrOr("title", ""))
	}
	if t == "" {
		t = collapse(a.Find("img[alt]").First().AttrOr("alt", ""))
	}
	if utf8.RuneCountInString(t) > MaxTextLength {
		t = string([]rune(t)[:MaxTextLength])
	}
	return t
}

func collapse(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
