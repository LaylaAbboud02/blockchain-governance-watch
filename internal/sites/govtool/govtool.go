// Package govtool is the former, provisional Site B adapter, kept disabled
// and unregistered (replaced by Forkcast, D-79; D-60 unresolved): the
// read-only archive of the 2025 Cardano treasury budget proposals in Cardano
// GovTool (gov.tools/budget_discussion). Extraction uses goquery selectors
// only, on the DOM the headless browser rendered; no LLM-based extraction
// (GR-2).
//
// Why a browser is needed (SITE-3): GovTool is a single-page application.
// Every URL is answered with the same application shell, an empty
// <div id="root"> and a script; the proposal is fetched by that script from
// a static JSON file on the same origin (/budget-proposals-2025/<id>.json)
// and only then put into the page. The initial HTML holds none of it.
//
// Scope: the archive's list page ("/budget_discussion", depth 0) and one
// page per proposal ("/budget_discussion/<id>", depth 1), found through the
// "View Details" links of the list. Everything else (governance actions,
// DRep pages, category routes, wallet pages, other hosts) is recorded only.
//
// The page shows the first part of a proposal and hides the rest behind a
// "Read more" button; the browser clicks it once (Site.RenderClick) and
// reads the page when "Show less" appears.
//
// The selectors (data-testid attributes) and URL forms come from GovTool's
// public, Apache-2.0 source code at release v3.0.0 (2026-10-26, the release
// on its main branch), and were checked on 2026-11-29 against two pages the
// user saved from gov.tools in a normal browser (the list page and one
// expanded proposal), kept sanitized in testdata/snapshot-*.html. Fetching
// stays disabled (D-60, docs/compliance.md).
package govtool

import (
	"bytes"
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

// Site identification.
const (
	Name = "govtool"
	Host = "gov.tools"
	// ListPath is the archive's list page, and the prefix of proposal pages.
	ListPath = "/budget_discussion"
	// SeedURL is the archive's list page.
	SeedURL = "https://" + Host + ListPath
)

// Crawl limits: the list page (depth 0) and the proposals it links to
// (depth 1). The archive holds 197 proposals (its list.json in GovTool's
// source); 250 crawl URLs leave room for all of them.
const (
	DefaultMaxPages = 250
	DefaultMaxDepth = 1
)

// RateInterval is a PROVISIONAL, conservative rate: one request every two
// seconds, shared by all workers. A rendered page makes several requests
// (the page, its scripts, its JSON file), each taking a slot. It must be
// confirmed before any live crawl (docs/compliance.md).
const RateInterval = 2 * time.Second

// Render selectors (from GovTool v3.0.0's source).
const (
	// RenderWait matches once either kind of page is rendered: a proposal's
	// title, or a "View Details" link of the list.
	RenderWait = `[data-testid="title-content"], [data-testid$="-view-details-link-wrapper"]`
	// readMore reveals the rest of a proposal; showLess replaces it then.
	readMore = `[data-testid="read-more-button"]`
	showLess = `[data-testid="show-less-button"]`
)

// Site returns the Site B definition. Fetching is disabled: the site is not
// approved for live crawling (D-60).
func Site() sites.Site {
	return sites.Site{
		Name:            Name,
		Scheme:          "https",
		Host:            Host,
		Method:          sites.FetchBrowser,
		RenderWait:      RenderWait,
		RenderClick:     readMore,
		RenderClickWait: showLess,
		FetchEnabled:    false,
		// gov.tools answers /robots.txt with its HTML application page: not
		// permission to crawl (D-60). With this requirement such a response
		// refuses every page at runtime, even if the site were registered.
		RequireRobotsTxt: true,
		Extract:          Extract,
		IsListing:        IsListing,
		Links:            Links,
		Limits:           sites.Limits{MaxPages: DefaultMaxPages, MaxDepth: DefaultMaxDepth},
		RateInterval:     RateInterval,
	}
}

// Kind is the kind of an archive URL.
type Kind int

const (
	// Other URLs are recorded only.
	Other Kind = iota
	// ListPage is the archive's list page.
	ListPage
	// ProposalPage is one archived proposal.
	ProposalPage
)

// Classify returns the kind of u on the archive at origin (scheme://host),
// and its canonical form: no trailing slash, no query, no fragment. A URL
// with a query string is Other (sorting and filtering variants are not
// crawled).
func Classify(origin string, u *url.URL) (Kind, string) {
	if u.Scheme+"://"+u.Host != origin || u.RawQuery != "" {
		return Other, ""
	}
	path := strings.TrimSuffix(u.EscapedPath(), "/")
	if path == ListPath {
		return ListPage, origin + ListPath
	}
	rest, ok := strings.CutPrefix(path, ListPath+"/")
	if !ok {
		return Other, ""
	}
	id, ok := proposalID(rest)
	if !ok {
		return Other, ""
	}
	return ProposalPage, origin + ListPath + "/" + strconv.Itoa(id)
}

// proposalID parses a proposal's numeric master ID (digits only, no sign,
// leading zeros dropped, at least 1).
func proposalID(s string) (int, bool) {
	if s == "" || len(s) > 9 {
		return 0, false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	return n, err == nil && n > 0
}

func origin(u *url.URL) string { return u.Scheme + "://" + u.Host }

func parseHTML(body []byte) (*goquery.Document, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("govtool: parsing HTML: %w", err)
	}
	return doc, nil
}

// IsListing reports the archive's list page. It is stored with its links
// and no document (D-44).
func IsListing(pageURL string) bool {
	u, err := url.Parse(pageURL)
	if err != nil {
		return false
	}
	kind, _ := Classify(origin(u), u)
	return kind == ListPage
}

// cardLinkSelector is a list card's "View Details" link. Only these are
// followed: proposal summaries on the list can link to proposals that are
// not in the archive (GovTool sends those back to the list page), which
// would fail as a navigation away (validated on the saved list page).
const cardLinkSelector = `a[data-testid$="-view-details-link-wrapper"]`

// Links extracts the links of a rendered archive page. On the list page
// every link is recorded and the cards' "View Details" links are followed
// one level deeper (duplicates are dropped). On a
// proposal page only the links inside the proposal's own sections are
// recorded, and none is followed. The rules use the page's own origin, so
// they work the same on gov.tools and on local test servers.
func Links(pageURL, baseURL string, body []byte) ([]sites.Link, error) {
	page, err := url.Parse(pageURL)
	if err != nil {
		return nil, fmt.Errorf("govtool: parsing page URL: %w", err)
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("govtool: parsing base URL: %w", err)
	}
	doc, err := parseHTML(body)
	if err != nil {
		return nil, err
	}
	pageOrigin := origin(page)
	pageKind, pageCanonical := Classify(pageOrigin, page)

	root := doc.Find("body")
	if pageKind != ListPage {
		root = proposalSections(doc)
	}
	self := map[string]bool{pageURL: true, pageCanonical: true}
	if final, err := urlnorm.Normalize(baseURL); err == nil {
		self[final] = true
	}

	cards := map[string]bool{}
	if pageKind == ListPage {
		linkBase := links.Base(doc, base)
		doc.Find(cardLinkSelector).Each(func(_ int, a *goquery.Selection) {
			if target, err := linkBase.Parse(strings.TrimSpace(a.AttrOr("href", ""))); err == nil {
				if norm, err := urlnorm.Normalize(target.String()); err == nil {
					cards[norm] = true
				}
			}
		})
	}

	var out []sites.Link
	seen := map[string]bool{}
	for _, l := range links.Extract(root, links.Base(doc, base), pageURL) {
		u, err := url.Parse(l.URL)
		if err != nil {
			continue
		}
		link := sites.Link{URL: l.URL, Text: l.Text, Internal: origin(u) == pageOrigin}
		if link.Internal {
			if kind, canonical := Classify(pageOrigin, u); kind != Other {
				if pageKind == ListPage && kind == ProposalPage && cards[l.URL] {
					link.Follow = sites.Follow
				}
				link.URL = canonical
			}
		}
		if self[link.URL] || seen[link.URL] {
			continue
		}
		seen[link.URL] = true
		out = append(out, link)
	}
	return out, nil
}
