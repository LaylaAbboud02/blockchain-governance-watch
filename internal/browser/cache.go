package browser

import (
	"container/list"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	pagefetch "github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
)

// The script cache (D-84) lets later pages of one crawl reuse the
// content-hashed scripts an earlier page fetched (Site.CacheableScript), so
// a page sends its HTML and data files but not the same scripts again. It
// is a private cache in the sense of RFC 9111: a script is stored only when
// its response allows it, and reused only while the response is fresh by
// its own Cache-Control max-age, with its age computed conservatively from
// Date, Age and the request and response times. A stale entry is dropped
// and fetched again in full: there is no revalidation and no stale serving.
// Every reuse first passes the checks of a live request that send nothing
// (fetch.Fetcher.AuthorizeCached). The cache lives in memory, for one crawl
// at a time, within fixed bounds.
const (
	cacheMaxEntries = 64
	cacheMaxBytes   = 8 << 20
)

// cacheEntry is one stored script.
type cacheEntry struct {
	url         string
	contentType string
	body        []byte
	lifetime    time.Duration // freshness lifetime: the response's max-age
	initialAge  time.Duration // corrected initial age (RFC 9111 4.2.3)
	responseAt  time.Time     // when the response was received
}

// fresh reports whether the entry may still be used at now: its current age
// (initial age plus the time since the response) is below its lifetime. A
// clock that went back makes it stale.
func (e *cacheEntry) fresh(now time.Time) bool {
	resident := now.Sub(e.responseAt)
	return resident >= 0 && e.initialAge+resident < e.lifetime
}

// scriptCache holds the scripts of one crawl, least recently used first out.
type scriptCache struct {
	mu         sync.Mutex
	crawl      int64
	entries    map[string]*list.Element // of *cacheEntry
	order      *list.List               // front: most recently used
	bytes      int64
	maxEntries int
	maxBytes   int64
	now        func() time.Time
}

func newScriptCache() *scriptCache {
	return &scriptCache{entries: map[string]*list.Element{}, order: list.New(),
		maxEntries: cacheMaxEntries, maxBytes: cacheMaxBytes, now: time.Now}
}

// forCrawl empties the cache when it held another crawl's scripts. Called
// with mu held.
func (c *scriptCache) forCrawl(crawl int64) {
	if c.crawl == crawl {
		return
	}
	c.crawl = crawl
	c.entries = map[string]*list.Element{}
	c.order.Init()
	c.bytes = 0
}

func (c *scriptCache) remove(el *list.Element) {
	e := c.order.Remove(el).(*cacheEntry)
	delete(c.entries, e.url)
	c.bytes -= int64(len(e.body))
}

// get returns the crawl's fresh entry for url. A stale entry is removed.
func (c *scriptCache) get(crawl int64, url string) (*cacheEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.forCrawl(crawl)
	el, ok := c.entries[url]
	if !ok {
		return nil, false
	}
	e := el.Value.(*cacheEntry)
	if !e.fresh(c.now()) {
		c.remove(el)
		return nil, false
	}
	c.order.MoveToFront(el)
	return e, true
}

// fresh reports whether e is still fresh now, by the cache's clock.
func (c *scriptCache) fresh(e *cacheEntry) bool {
	c.mu.Lock()
	now := c.now()
	c.mu.Unlock()
	return e.fresh(now)
}

// put stores e for the crawl, evicting the least recently used entries to
// stay within the bounds. An entry larger than the whole cache is not stored.
func (c *scriptCache) put(crawl int64, e *cacheEntry) {
	size := int64(len(e.body))
	if size > c.maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.forCrawl(crawl)
	if el, ok := c.entries[e.url]; ok {
		c.remove(el)
	}
	for c.order.Len() > 0 && (c.order.Len() >= c.maxEntries || c.bytes+size > c.maxBytes) {
		c.remove(c.order.Back())
	}
	c.entries[e.url] = c.order.PushFront(e)
	c.bytes += size
}

// requestBypassesCache reports whether a paused request carries cache
// directives of its own (Cache-Control or Pragma, in any form): such a
// request is answered live and its response is not stored. A page loading
// its scripts normally sends neither.
func requestBypassesCache(headers map[string]any) bool {
	for k := range headers {
		switch strings.ToLower(k) {
		case "cache-control", "pragma":
			return true
		}
	}
	return false
}

// storable returns the cache entry for a script response, or ok false if
// the response may not be stored. Every condition must hold:
//   - HTTP 200 for the URL itself (no redirect), a JavaScript content type;
//   - no Set-Cookie, and Vary absent or only Accept-Encoding;
//   - Cache-Control well formed (cacheControlMaxAge) with a positive
//     max-age and none of no-store, no-cache or private; no Pragma;
//   - exactly one valid Date, at most one valid Age, and request and
//     response times in order;
//   - the corrected initial age below the lifetime (not already stale).
//
// Expires is not used: max-age takes precedence over it (RFC 9111 5.3),
// and without max-age nothing is stored. There is no heuristic freshness.
func storable(res *pagefetch.Result) (*cacheEntry, bool) {
	if res == nil || res.StatusCode != http.StatusOK || res.FinalURL != res.RequestedURL || res.Header == nil {
		return nil, false
	}
	h := res.Header
	if !isJavaScript(res.ContentType) || len(h.Values("Set-Cookie")) > 0 || len(h.Values("Pragma")) > 0 || !varyOK(h.Values("Vary")) {
		return nil, false
	}
	maxAge, ok := cacheControlMaxAge(h.Values("Cache-Control"))
	if !ok {
		return nil, false
	}
	dates := h.Values("Date")
	if len(dates) != 1 {
		return nil, false
	}
	date, err := http.ParseTime(dates[0])
	if err != nil {
		return nil, false
	}
	var age time.Duration
	switch ages := h.Values("Age"); len(ages) {
	case 0:
	case 1:
		v := strings.TrimSpace(ages[0])
		secs, err := strconv.ParseInt(v, 10, 64)
		if err != nil || !isDigits(v) || secs > int64(maxAgeLimit/time.Second) {
			return nil, false
		}
		age = time.Duration(secs) * time.Second
	default:
		return nil, false
	}
	requestAt, responseAt := res.RequestedAt, res.FetchedAt
	if requestAt.IsZero() || responseAt.IsZero() || responseAt.Before(requestAt) {
		return nil, false
	}
	// RFC 9111 4.2.3. FetchedAt is when the body had been read, a little
	// after the response arrived: this makes the age larger, never smaller.
	apparentAge := max(0, responseAt.Sub(date))
	correctedAge := age + responseAt.Sub(requestAt)
	initialAge := max(apparentAge, correctedAge)
	if initialAge >= maxAge {
		return nil, false
	}
	return &cacheEntry{url: res.RequestedURL, contentType: res.ContentType, body: res.Body,
		lifetime: maxAge, initialAge: initialAge, responseAt: responseAt}, true
}

// maxAgeLimit bounds max-age and Age values; larger ones are refused rather
// than overflowing (a crawl lasts hours, not years).
const maxAgeLimit = 365 * 24 * time.Hour

// cacheControlMaxAge parses the response's Cache-Control field lines and
// returns its max-age if the response may be stored. It refuses a
// malformed or ambiguous field: a directive name that is not a token, a
// directive given twice, a max-age that is missing, quoted, not 1*DIGIT,
// zero or too large, or a value on a directive that takes none. It refuses
// no-store, no-cache and private in any form. s-maxage applies to shared
// caches only and is ignored; other well-formed directives (public,
// immutable, must-revalidate, extensions, ...) are ignored, as RFC 9111
// 5.2.3 requires: this cache never serves stale or revalidates anyway.
func cacheControlMaxAge(lines []string) (time.Duration, bool) {
	seen := map[string]bool{}
	var maxAge time.Duration
	for _, line := range lines {
		for _, part := range strings.Split(line, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue // empty list elements are allowed
			}
			name, value, hasValue := strings.Cut(part, "=")
			name = strings.ToLower(strings.TrimSpace(name))
			value = strings.TrimSpace(value)
			if !isToken(name) || seen[name] {
				return 0, false
			}
			seen[name] = true
			switch name {
			case "no-store", "no-cache", "private":
				return 0, false
			case "max-age":
				if !hasValue || !isDigits(value) {
					return 0, false
				}
				secs, err := strconv.ParseInt(value, 10, 64)
				if err != nil || secs <= 0 || secs > int64(maxAgeLimit/time.Second) {
					return 0, false
				}
				maxAge = time.Duration(secs) * time.Second
			case "public", "immutable", "must-revalidate", "proxy-revalidate", "no-transform", "must-understand":
				if hasValue {
					return 0, false
				}
			default:
				// s-maxage, stale-while-revalidate, extensions: well-formed
				// values are ignored, malformed ones refused.
				if hasValue && !isToken(value) && !isQuoted(value) {
					return 0, false
				}
			}
		}
	}
	return maxAge, maxAge > 0
}

// varyOK reports whether Vary is absent or names only Accept-Encoding,
// which the fetcher's transport handles itself.
func varyOK(lines []string) bool {
	for _, line := range lines {
		for _, f := range strings.Split(line, ",") {
			f = strings.TrimSpace(f)
			if f != "" && !strings.EqualFold(f, "Accept-Encoding") {
				return false
			}
		}
	}
	return true
}

func isJavaScript(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && (mediaType == "text/javascript" || mediaType == "application/javascript")
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// isToken reports whether s is an HTTP token (RFC 9110 5.6.2).
func isToken(s string) bool {
	for _, r := range s {
		if r > 0x7e || r <= ' ' || strings.ContainsRune(`"(),/:;<=>?@[\]{}`, r) {
			return false
		}
	}
	return s != ""
}

func isQuoted(s string) bool {
	return len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' && !strings.Contains(s[1:len(s)-1], `"`)
}
