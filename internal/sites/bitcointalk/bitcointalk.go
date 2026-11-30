// Package bitcointalk is the site adapter for Site C, bitcointalk.org
// (provisional): the Development & Technical Discussion board (board 6) and
// the first page of each of its topics. Extraction uses goquery selectors and
// plain string parsing only; no LLM-based extraction (GR-2).
//
// Scope (SITE-4): a crawl starts at the board's first listing page. Board
// listing pages follow each other through query-string pagination
// ("index.php?board=6.<offset>", same depth) and lead to the first page of
// each topic ("index.php?topic=<id>.0", one level deeper). Everything else —
// other boards and child boards, later topic pages, single-message links,
// profiles, login, registration, search, sorting variants, advertisements
// and other hosts — is recorded only, never crawled.
//
// Only the FIRST PAGE of each topic is crawled (by default 20 posts): a
// document is not a complete thread when the topic has more pages, and its
// fields say so (topic_pages, thread_complete).
//
// The selectors were checked on 2026-11-29 against manually saved pages of
// the real forum (two board 6 listing pages and one topic page), kept
// sanitized in testdata/snapshot-*.html; testdata/README.md describes them
// and the synthetic fixtures. Fetching stays disabled.
package bitcointalk

import (
	"bytes"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html/charset"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/links"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/urlnorm"
)

// Site identification.
const (
	Name = "bitcointalk"
	Host = "bitcointalk.org"
	// BoardID is the only board in scope: Development & Technical Discussion.
	BoardID = 6
	// SeedURL is the board's first listing page.
	SeedURL = "https://" + Host + "/index.php?board=6.0"
)

// Crawl limits: the board's listing pages (depth 0, pagination at the same
// depth) and the topics they list (depth 1). 600 crawl URLs leave room for
// 500+ topics and the listing pages that lead to them (SITE-4).
const (
	DefaultMaxPages = 600
	DefaultMaxDepth = 1
)

// RateInterval is one request every two seconds, shared by all workers:
// half the administrator's guidance of at most one request per second on
// average (senior compliance review 2026-11-30, docs/compliance.md).
const RateInterval = 2 * time.Second

// Site returns the bitcointalk.org definition with fetching disabled, so
// tests built on it can never reach the forum. Only the production registry
// enables it (production.SiteC, D-75); every live crawl still needs its own
// authorization (D-32, D-49, D-61).
func Site() sites.Site {
	return sites.Site{
		Name:         Name,
		Scheme:       "https",
		Host:         Host,
		Method:       sites.FetchHTTP,
		FetchEnabled: false,
		Extract:      Extract,
		IsListing:    IsListing,
		Links:        Links,
		InScope:      InScope,
		Limits:       sites.Limits{MaxPages: DefaultMaxPages, MaxDepth: DefaultMaxDepth},
		RateInterval: RateInterval,
	}
}

// InScope is the site's page scope (D-76): exactly the canonical URLs of
// board 6 listing pages and topic first pages, as Classify defines them, on
// the URL's own origin (bitcointalk.org, or a local test server). Seeds,
// discovered pages and redirect targets outside it are refused before any
// request.
func InScope(pageURL string) bool {
	u, err := url.Parse(pageURL)
	if err != nil {
		return false
	}
	kind, canonical := Classify(u.Scheme+"://"+u.Host, u)
	return kind != Other && canonical == pageURL
}

// Kind classifies a URL of the forum.
type Kind int

const (
	// Other is any URL outside the crawl scope.
	Other Kind = iota
	// BoardPage is a listing page of board 6.
	BoardPage
	// TopicPage is the first page of a topic.
	TopicPage
)

// sessionParam is the session ID SMF adds to links for clients without a
// cookie (the crawler keeps no cookies); it never changes the resource.
const sessionParam = "PHPSESSID"

// Classify returns the kind and the canonical URL of u on origin (for
// example "https://bitcointalk.org"). Canonical forms are
// origin+"/index.php?board=6.<offset>" and origin+"/index.php?topic=<id>.0";
// "topic=<id>" alone means its first page. Offsets and IDs lose leading
// zeros, and a PHPSESSID parameter is dropped. Any other parameter (sorting,
// actions, "all", "prev_next", ...) or form makes the URL Other.
func Classify(origin string, u *url.URL) (Kind, string) {
	if u.Scheme+"://"+u.Host != origin || u.Path != "/index.php" {
		return Other, ""
	}
	params := queryParams(u.RawQuery)
	if len(params) != 1 {
		return Other, ""
	}
	name, value, ok := strings.Cut(params[0], "=")
	if !ok {
		return Other, ""
	}
	switch name {
	case "board":
		board, offset, ok := strings.Cut(value, ".")
		b, okB := number(board)
		o, okO := number(offset)
		if !ok || !okB || !okO || b != BoardID {
			return Other, ""
		}
		return BoardPage, fmt.Sprintf("%s/index.php?board=%d.%d", origin, BoardID, o)
	case "topic":
		id, start, hasStart := strings.Cut(value, ".")
		t, okT := number(id)
		if !okT || t == 0 {
			return Other, ""
		}
		if hasStart {
			// Only the first page: later pages ("topic=N.20"), single
			// messages ("topic=N.msgM") and "topic=N.new" are out of scope.
			if s, ok := number(start); !ok || s != 0 {
				return Other, ""
			}
		}
		return TopicPage, fmt.Sprintf("%s/index.php?topic=%d.0", origin, t)
	}
	return Other, ""
}

// queryParams splits a raw query on SMF's ";" and the standard "&",
// dropping empty parts and the session ID.
func queryParams(raw string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(raw, func(r rune) bool { return r == ';' || r == '&' }) {
		if name, _, _ := strings.Cut(p, "="); name == sessionParam {
			continue
		}
		out = append(out, p)
	}
	return out
}

// number parses a non-negative decimal number made of digits only.
func number(s string) (int, bool) {
	if s == "" || len(s) > 12 {
		return 0, false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

// parseHTML decodes the page from the character set it declares and parses
// it. The forum declares ISO-8859-1 in a <meta> element (verified on saved
// pages, 2026-11-29) and sends raw single-byte characters such as 0x92 for
// a right quote; following the HTML standard, that label means windows-1252.
// Without a declaration the bytes are read as UTF-8 when valid, otherwise
// as windows-1252.
func parseHTML(body []byte) (*goquery.Document, error) {
	r, err := charset.NewReader(bytes.NewReader(body), "text/html")
	if err != nil {
		return nil, fmt.Errorf("bitcointalk: decoding HTML: %w", err)
	}
	doc, err := goquery.NewDocumentFromReader(r)
	if err != nil {
		return nil, fmt.Errorf("bitcointalk: parsing HTML: %w", err)
	}
	return doc, nil
}

// origin returns scheme://host of a normalized URL.
func origin(u *url.URL) string { return u.Scheme + "://" + u.Host }

// IsListing reports board listing pages. They are stored with their links
// and no document (D-44).
func IsListing(pageURL string) bool {
	u, err := url.Parse(pageURL)
	if err != nil {
		return false
	}
	kind, _ := Classify(origin(u), u)
	return kind == BoardPage
}

// Links extracts the links of a forum page. On a board listing page every
// link in the body is recorded; links to board 6 listing pages are followed
// at the same depth (pagination) and links to the first page of a topic one
// level deeper. On a topic page only the links inside posts are recorded,
// and none is followed. The rules use the page's own origin, so they work the
// same on bitcointalk.org and on local test servers.
func Links(pageURL, baseURL string, body []byte) ([]sites.Link, error) {
	page, err := url.Parse(pageURL)
	if err != nil {
		return nil, fmt.Errorf("bitcointalk: parsing page URL: %w", err)
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("bitcointalk: parsing base URL: %w", err)
	}
	doc, err := parseHTML(body)
	if err != nil {
		return nil, err
	}
	pageOrigin := origin(page)
	pageKind, pageCanonical := Classify(pageOrigin, page)

	root := doc.Find("body")
	if pageKind != BoardPage {
		root = doc.Find(postSelector)
	}
	self := map[string]bool{pageURL: true, pageCanonical: true}
	if final, err := urlnorm.Normalize(baseURL); err == nil {
		self[final] = true
	}

	var out []sites.Link
	seen := map[[2]string]bool{}
	for _, l := range links.Extract(root, links.Base(doc, base), pageURL) {
		u, err := url.Parse(l.URL)
		if err != nil {
			continue
		}
		link := sites.Link{URL: l.URL, Text: l.Text, Internal: origin(u) == pageOrigin}
		if link.Internal {
			if kind, canonical := Classify(pageOrigin, u); kind != Other {
				link.URL = canonical
				if pageKind == BoardPage {
					link.Follow = sites.Follow
					if kind == BoardPage {
						link.Follow = sites.FollowSameDepth
					}
				}
			}
		}
		key := [2]string{link.URL, link.Text}
		if self[link.URL] || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, link)
	}
	return out, nil
}
