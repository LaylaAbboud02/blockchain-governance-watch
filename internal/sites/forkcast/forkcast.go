// Package forkcast is the site adapter for Site B: the AllCoreDevs protocol
// calls on Forkcast (forkcast.org), an Ethereum upgrade tracker whose source
// is the ethereum/forkcast repository (D-79). AllCoreDevs (ACD) calls are where Ethereum's
// protocol upgrades are decided. Extraction uses goquery selectors only, on
// the DOM the headless browser rendered; no LLM-based extraction (GR-2).
//
// Why a browser is needed (SITE-3): Forkcast is an Astro site whose page
// bodies are React islands rendered on the client. The HTML as served holds
// the title and the navigation but none of a call's content; the call page's
// scripts (/_astro/*.js) load the call's files from the same origin
// (/artifacts/{series}/{date}_{number}/: config.json, tldr.json,
// key_decisions.json, transcript_corrected.vtt, chat.txt, ...) and only then
// render the summary and the transcript. Observed on 2026-12-01 by the
// feasibility probe (docs/compliance.md, Site B).
//
// Scope: the calls listing ("/calls/", depth 0, a listing page) and the
// pages of past AllCoreDevs calls ("/calls/{acde|acdc|acdt}/{number}/",
// depth 1), found through the listing's "previous calls" section. Upcoming
// and today's calls (no transcript yet), breakout and other series, EIP
// pages and every other path are recorded only. Resources: only same-origin
// GET scripts under /_astro/ and the ACD calls' artifact files.
//
// Content: the call's title, date, series and number, the agenda link, the
// summary and key decisions Forkcast publishes (AI-generated: kept under
// their own headings and marked as such in the fields), and the transcript,
// grouped into speaker turns. The chat log is not extracted.
package forkcast

import (
	"bytes"
	"fmt"
	"net/url"
	"regexp"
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
	Name = "forkcast"
	Host = "forkcast.org"
	// ListPath is the calls listing.
	ListPath = "/calls/"
	// SeedURL is the calls listing.
	SeedURL = "https://" + Host + ListPath
)

// Series are the AllCoreDevs call series in scope (D-79), with the names
// Forkcast shows.
var Series = map[string]string{
	"acde": "AllCoreDevs - Execution",
	"acdc": "AllCoreDevs - Consensus",
	"acdt": "AllCoreDevs - Testing",
}

// Crawl limits: the listing (depth 0) and the first 120 past ACD calls it
// links to (depth 1), newest first. The listing showed 147 past ACD calls on
// 2026-12-01; 120 calls is the bounded full crawl (110-120 substantive
// documents, docs/compliance.md).
const (
	DefaultMaxPages = 121
	DefaultMaxDepth = 1
)

// Politeness and rendering (D-80). RateInterval is one request every two
// seconds, shared by all workers, for every request: robots.txt, pages,
// scripts and data files. A call page made 31 requests on 2026-12-01 (23
// scripts, 7 data files and the page); RenderMaxRequests leaves a margin.
// RenderTimeout is the shortest render bound that lets 40 rate-limited
// requests finish; operations use more (docs/compliance.md).
const (
	RateInterval      = 2 * time.Second
	RenderMaxRequests = 40
	RenderTimeout     = 120 * time.Second
	// RenderSettle waits for the call's data files after the first
	// transcript line appears, so a summary loaded later is not missed.
	RenderSettle = time.Second
	// TLSHandshakeTimeout (D-82): two live pilot attempts on 2026-12-01
	// stopped on a script whose TLS handshake exceeded the default 10 s
	// (cause not established). 30 s tolerates a slow handshake; a render
	// still fits in RenderTimeout (40 requests at 2 s plus one 30 s handshake).
	TLSHandshakeTimeout = 30 * time.Second
)

// Render selectors, from the pages rendered on 2026-12-01.
const (
	// RenderWait matches once either kind of page is rendered: a transcript
	// line of a call, or a call link in the listing's "previous calls".
	RenderWait = `#call-transcript-content [data-timestamp], section[aria-labelledby="previous-calls-heading"] a[href*="/calls/"]`
	// renderClick expands the call's collapsed editorial sections (the
	// summary is a collapsed button controlling "call-summary-content");
	// renderClickWait matches once one of them is expanded.
	renderClick     = `button[aria-controls^="call-"][aria-expanded="false"]`
	renderClickWait = `button[aria-controls^="call-"][aria-expanded="true"]`
)

// Site returns the Site B definition. Fetching is disabled here, so tests
// built on it can never reach forkcast.org; the production registry enables
// it, pilot-only (production.SiteB).
func Site() sites.Site {
	return sites.Site{
		Name:                Name,
		Scheme:              "https",
		Host:                Host,
		Method:              sites.FetchBrowser,
		RenderWait:          RenderWait,
		RenderClick:         renderClick,
		RenderClickWait:     renderClickWait,
		RenderSettle:        RenderSettle,
		RenderMaxRequests:   RenderMaxRequests,
		RenderTimeout:       RenderTimeout,
		TLSHandshakeTimeout: TLSHandshakeTimeout,
		FetchEnabled:        false,
		RequireRobotsTxt:    true,
		// Script and data responses are not stored, so the watchdog cannot
		// see them: the crawler stops on the first 429 or 5xx itself (D-81).
		StopOnFirstServerError: true,
		Extract:                Extract,
		IsListing:              IsListing,
		InScope:                InScope,
		InResourceScope:        InResourceScope,
		CacheableScript:        CacheableScript,
		Links:                  Links,
		Limits:                 sites.Limits{MaxPages: DefaultMaxPages, MaxDepth: DefaultMaxDepth},
		RateInterval:           RateInterval,
	}
}

// Kind is the kind of a Forkcast URL.
type Kind int

const (
	// Other URLs are recorded only.
	Other Kind = iota
	// ListPage is the calls listing.
	ListPage
	// CallPage is one AllCoreDevs call.
	CallPage
)

// callPath matches an ACD call's path, with or without the trailing slash.
var callPath = regexp.MustCompile(`^/calls/(acde|acdc|acdt)/([0-9]{1,4})/?$`)

// Classify returns the kind of u on the site at origin (scheme://host), and
// its canonical form: Forkcast's own, with a trailing slash, no query and no
// fragment. A URL with a query string is Other.
func Classify(origin string, u *url.URL) (Kind, string) {
	if u.Scheme+"://"+u.Host != origin || u.RawQuery != "" {
		return Other, ""
	}
	path := u.EscapedPath()
	if path == ListPath || path == strings.TrimSuffix(ListPath, "/") {
		return ListPage, origin + ListPath
	}
	if m := callPath.FindStringSubmatch(path); m != nil {
		return CallPage, origin + "/calls/" + m[1] + "/" + m[2] + "/"
	}
	return Other, ""
}

func origin(u *url.URL) string { return u.Scheme + "://" + u.Host }

func classifyRaw(raw string) (Kind, string, *url.URL) {
	u, err := url.Parse(raw)
	if err != nil {
		return Other, "", nil
	}
	kind, canonical := Classify(origin(u), u)
	return kind, canonical, u
}

// IsListing reports the calls listing. It is stored with its links and no
// document (D-44).
func IsListing(pageURL string) bool {
	kind, _, _ := classifyRaw(pageURL)
	return kind == ListPage
}

// InScope is Site B's page scope (D-76): only the listing and ACD call
// pages, in their canonical form, may be requested.
func InScope(pageURL string) bool {
	kind, canonical, _ := classifyRaw(pageURL)
	return kind != Other && canonical == pageURL
}

// Resource paths a rendered page may load (D-80): the site's built scripts,
// and the files of an ACD call.
var (
	scriptPath   = regexp.MustCompile(`^/_astro/[A-Za-z0-9_.-]+\.js$`)
	artifactPath = regexp.MustCompile(`^/artifacts/(acde|acdc|acdt)/[0-9]{4}-[0-9]{2}-[0-9]{2}_[0-9]{1,4}/[a-z0-9_]+\.(json|vtt|txt)$`)
)

// CacheableScript matches Forkcast's content-hashed build scripts,
// /_astro/<name>.<8-character hash>.js (D-84): the hash changes with the
// file's content, so a new build has new URLs. A call page loads 23 of them,
// the same for every call of one build (2026-12-01). The artifact files of a
// call never match: they are per call and change.
var CacheableScript = regexp.MustCompile(`^/_astro/[A-Za-z0-9_.-]+\.[A-Za-z0-9_-]{8}\.js$`)

// InResourceScope is Site B's resource scope: same-origin GET scripts under
// /_astro/ and the artifact files of ACD calls, without a query. Everything
// else a page tries to load on the origin ends its render (package browser).
func InResourceScope(resourceURL string) bool {
	u, err := url.Parse(resourceURL)
	if err != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	path := u.EscapedPath()
	return scriptPath.MatchString(path) || artifactPath.MatchString(path)
}

func parseHTML(body []byte) (*goquery.Document, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("forkcast: parsing HTML: %w", err)
	}
	return doc, nil
}

// previousCalls is the listing's section of past calls. Only its ACD call
// links are followed: "Today" and "Upcoming" calls have no transcript yet.
const previousCalls = `section[aria-labelledby="previous-calls-heading"]`

// Links extracts the links of a rendered page. On the listing every link is
// recorded and the past ACD calls are followed one level deeper; on a call
// page the links outside the chat log are recorded and none is followed.
// The rules use the page's own origin, so they work the same on
// forkcast.org and on local test servers.
func Links(pageURL, baseURL string, body []byte) ([]sites.Link, error) {
	page, err := url.Parse(pageURL)
	if err != nil {
		return nil, fmt.Errorf("forkcast: parsing page URL: %w", err)
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("forkcast: parsing base URL: %w", err)
	}
	doc, err := parseHTML(body)
	if err != nil {
		return nil, err
	}
	pageOrigin := origin(page)
	pageKind, pageCanonical := Classify(pageOrigin, page)
	linkBase := links.Base(doc, base)

	follow := map[string]bool{}
	root := doc.Find("body")
	if pageKind == ListPage {
		for _, l := range links.Extract(doc.Find(previousCalls), linkBase, pageURL) {
			if u, err := url.Parse(l.URL); err == nil {
				if kind, canonical := Classify(pageOrigin, u); kind == CallPage {
					follow[canonical] = true
				}
			}
		}
	} else {
		root = root.Clone()
		root.Find("#call-chat-content").Remove()
	}

	self := map[string]bool{pageURL: true, pageCanonical: true}
	if final, err := urlnorm.Normalize(baseURL); err == nil {
		self[final] = true
	}
	var out []sites.Link
	seen := map[string]bool{}
	for _, l := range links.Extract(root, linkBase, pageURL) {
		u, err := url.Parse(l.URL)
		if err != nil {
			continue
		}
		link := sites.Link{URL: l.URL, Text: l.Text, Internal: origin(u) == pageOrigin}
		if link.Internal {
			if kind, canonical := Classify(pageOrigin, u); kind != Other {
				link.URL = canonical
				if pageKind == ListPage && kind == CallPage && follow[canonical] {
					link.Follow = sites.Follow
				}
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

// callID returns the series and number of a call page URL.
func callID(pageURL string) (series string, number int, ok bool) {
	kind, canonical, _ := classifyRaw(pageURL)
	if kind != CallPage {
		return "", 0, false
	}
	u, _ := url.Parse(canonical)
	m := callPath.FindStringSubmatch(u.EscapedPath())
	n, err := strconv.Atoi(m[2])
	return m[1], n, err == nil
}
