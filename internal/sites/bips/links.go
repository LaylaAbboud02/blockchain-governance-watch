package bips

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/links"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/urlnorm"
)

// Crawl limits for bips.dev: the home page (depth 0) lists every BIP
// (depth 1); about 220 pages in total (D-44).
const (
	DefaultMaxPages = 250
	DefaultMaxDepth = 1
)

// RateInterval is bips.dev's request rate: one request per second, shared
// by all workers (docs/compliance.md, D-47).
const RateInterval = time.Second

// IsListing reports the home page, which lists the BIPs but is not a BIP
// itself. It is stored with its links and no document (D-44).
func IsListing(pageURL string) bool {
	u, err := url.Parse(pageURL)
	return err == nil && u.Path == "/" && u.RawQuery == ""
}

// CanonicalURL returns the canonical URL of a BIP page on the given origin
// ("https://bips.dev"): "/34", "/34/" and "/034/" all become
// "https://bips.dev/34/". It reports false for any other path, or a query.
func CanonicalURL(origin string, u *url.URL) (string, bool) {
	if u.RawQuery != "" {
		return "", false
	}
	segment := strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/")
	if segment == "" || strings.Contains(segment, "/") {
		return "", false
	}
	for _, r := range segment {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	n, err := strconv.Atoi(segment)
	if err != nil {
		return "", false
	}
	return origin + "/" + strconv.Itoa(n) + "/", true
}

// Links extracts the links of a bips.dev page: from the <article> of a BIP
// page, or from the whole body of the home page. Internal links to BIP
// pages are put in canonical form and followed; every other link is
// recorded only. The rules use the page's own origin, so they work the same
// for bips.dev, the demo fixture server and local test servers.
func Links(pageURL, baseURL string, body []byte) ([]sites.Link, error) {
	page, err := url.Parse(pageURL)
	if err != nil {
		return nil, fmt.Errorf("bips: parsing page URL: %w", err)
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("bips: parsing base URL: %w", err)
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("bips: parsing HTML: %w", err)
	}

	root := doc.Find("body")
	if !IsListing(pageURL) {
		root = doc.Find("article")
		if root.Length() != 1 {
			return nil, errors.New("bips: links: want exactly one <article>")
		}
	}

	origin := page.Scheme + "://" + page.Host
	self := map[string]bool{pageURL: true}
	if final, err := urlnorm.Normalize(baseURL); err == nil {
		self[final] = true
	}
	if c, ok := CanonicalURL(origin, page); ok {
		self[c] = true
	}

	var out []sites.Link
	seen := map[[2]string]bool{}
	for _, l := range links.Extract(root, links.Base(doc, base), pageURL) {
		u, err := url.Parse(l.URL)
		if err != nil {
			continue
		}
		link := sites.Link{URL: l.URL, Text: l.Text, Internal: u.Scheme+"://"+u.Host == origin}
		if link.Internal {
			if c, ok := CanonicalURL(origin, u); ok {
				link.URL, link.Follow = c, sites.Follow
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
