package browser

// Unit tests of the script cache's rules (D-84), without a browser: which
// responses may be stored, how their age and freshness are computed (RFC
// 9111), the bounds, crawl isolation and request directives.

import (
	"bytes"
	"net/http"
	"testing"
	"time"

	pagefetch "github.com/LaylaAbboud02/blockchain-governance-watch/internal/fetch"
)

var t0 = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

// scriptResult is a 200 JavaScript response received at t0 for a request
// sent 1 s earlier, with the given header lines added to a Date of t0.
func scriptResult(lines ...string) *pagefetch.Result {
	h := http.Header{}
	h.Set("Date", t0.Format(http.TimeFormat))
	for i := 0; i+1 < len(lines); i += 2 {
		h.Add(lines[i], lines[i+1])
	}
	return &pagefetch.Result{
		RequestedURL: "https://example.test/_astro/app.AbCd1234.js", FinalURL: "https://example.test/_astro/app.AbCd1234.js",
		StatusCode: 200, ContentType: "text/javascript; charset=utf-8", Header: h, Body: []byte("x"),
		RequestedAt: t0.Add(-time.Second), FetchedAt: t0,
	}
}

func TestStorableResponses(t *testing.T) {
	ok := func(r *pagefetch.Result) bool { _, ok := storable(r); return ok }
	if !ok(scriptResult("Cache-Control", "max-age=600")) {
		t.Fatal("a fresh max-age=600 script is not storable")
	}
	if !ok(scriptResult("Cache-Control", "public, max-age=31536000, immutable", "Vary", "Accept-Encoding")) {
		t.Fatal("an immutable script with Vary: Accept-Encoding is not storable")
	}
	refused := map[string]*pagefetch.Result{
		"no Cache-Control":       scriptResult(),
		"Expires only":           scriptResult("Expires", t0.Add(time.Hour).Format(http.TimeFormat)),
		"no-store":               scriptResult("Cache-Control", "max-age=600, no-store"),
		"no-cache":               scriptResult("Cache-Control", "no-cache, max-age=600"),
		"no-cache with fields":   scriptResult("Cache-Control", `max-age=600, no-cache="Set-Cookie"`),
		"private":                scriptResult("Cache-Control", "private, max-age=600"),
		"max-age=0":              scriptResult("Cache-Control", "max-age=0"),
		"quoted max-age":         scriptResult("Cache-Control", `max-age="600"`),
		"max-age without value":  scriptResult("Cache-Control", "max-age"),
		"negative max-age":       scriptResult("Cache-Control", "max-age=-1"),
		"duplicate max-age":      scriptResult("Cache-Control", "max-age=600, max-age=60"),
		"duplicate across lines": scriptResult("Cache-Control", "max-age=600", "Cache-Control", "max-age=60"),
		"value on public":        scriptResult("Cache-Control", "public=yes, max-age=600"),
		"malformed directive":    scriptResult("Cache-Control", "max age=600"),
		"Set-Cookie":             scriptResult("Cache-Control", "max-age=600", "Set-Cookie", "a=b"),
		"Vary: Cookie":           scriptResult("Cache-Control", "max-age=600", "Vary", "Accept-Encoding, Cookie"),
		"Vary: *":                scriptResult("Cache-Control", "max-age=600", "Vary", "*"),
		"Pragma":                 scriptResult("Cache-Control", "max-age=600", "Pragma", "no-cache"),
		"malformed Age":          scriptResult("Cache-Control", "max-age=600", "Age", "1.5"),
		"two Age values":         scriptResult("Cache-Control", "max-age=600", "Age", "1", "Age", "2"),
		"already stale by Age":   scriptResult("Cache-Control", "max-age=600", "Age", "600"),
	}
	for name, r := range refused {
		if ok(r) {
			t.Errorf("%s: storable, want refused", name)
		}
	}
	noDate := scriptResult("Cache-Control", "max-age=600")
	noDate.Header.Del("Date")
	badDate := scriptResult("Cache-Control", "max-age=600")
	badDate.Header.Set("Date", "yesterday")
	twoDates := scriptResult("Cache-Control", "max-age=600")
	twoDates.Header.Add("Date", t0.Format(http.TimeFormat))
	redirected := scriptResult("Cache-Control", "max-age=600")
	redirected.FinalURL += "?v=2"
	notJS := scriptResult("Cache-Control", "max-age=600")
	notJS.ContentType = "application/json"
	notOK := scriptResult("Cache-Control", "max-age=600")
	notOK.StatusCode = 203
	noTimes := scriptResult("Cache-Control", "max-age=600")
	noTimes.RequestedAt = time.Time{}
	for name, r := range map[string]*pagefetch.Result{"no Date": noDate, "malformed Date": badDate, "two Dates": twoDates,
		"redirected": redirected, "not JavaScript": notJS, "not 200": notOK, "no request time": noTimes} {
		if ok(r) {
			t.Errorf("%s: storable, want refused", name)
		}
	}
}

// TestConservativeAge follows RFC 9111 4.2.3: the initial age is the larger
// of the apparent age (response time - Date) and Age plus the response delay.
func TestConservativeAge(t *testing.T) {
	cases := []struct {
		name  string
		date  time.Time
		age   string
		delay time.Duration
		want  time.Duration
	}{
		{"server clock in step", t0, "", time.Second, time.Second},
		{"Age from a cache on the way", t0, "100", time.Second, 101 * time.Second},
		{"server clock behind: apparent age wins", t0.Add(-200 * time.Second), "100", time.Second, 200 * time.Second},
		{"server clock ahead: never negative", t0.Add(time.Hour), "", 2 * time.Second, 2 * time.Second},
	}
	for _, c := range cases {
		r := scriptResult("Cache-Control", "max-age=600")
		r.Header.Set("Date", c.date.Format(http.TimeFormat))
		if c.age != "" {
			r.Header.Set("Age", c.age)
		}
		r.RequestedAt = t0.Add(-c.delay)
		e, ok := storable(r)
		if !ok {
			t.Fatalf("%s: not storable", c.name)
		}
		if e.initialAge != c.want || e.lifetime != 600*time.Second {
			t.Errorf("%s: initial age %v, lifetime %v; want %v, 10m0s", c.name, e.initialAge, e.lifetime, c.want)
		}
	}
}

func TestFreshness(t *testing.T) {
	r := scriptResult("Cache-Control", "max-age=600", "Age", "99") // initial age 100 s
	e, ok := storable(r)
	if !ok {
		t.Fatal("not storable")
	}
	for _, c := range []struct {
		at   time.Time
		want bool
	}{
		{t0, true},
		{t0.Add(499 * time.Second), true},
		{t0.Add(500 * time.Second), false}, // current age 600 s = lifetime: stale
		{t0.Add(-time.Second), false},      // the clock went back
	} {
		if got := e.fresh(c.at); got != c.want {
			t.Errorf("fresh at %v = %v, want %v", c.at.Sub(t0), got, c.want)
		}
	}
}

func entry(url string, size int) *cacheEntry {
	return &cacheEntry{url: url, body: bytes.Repeat([]byte("a"), size), lifetime: time.Hour, responseAt: t0}
}

func TestCacheExpiryBoundsAndCrawlIsolation(t *testing.T) {
	now := t0
	c := newScriptCache()
	c.now = func() time.Time { return now }

	c.put(1, entry("u1", 10))
	if _, ok := c.get(1, "u1"); !ok {
		t.Fatal("fresh entry not found")
	}
	if _, ok := c.get(2, "u1"); ok {
		t.Fatal("another crawl reused crawl 1's script")
	}
	if _, ok := c.get(1, "u1"); ok {
		t.Fatal("crawl 1's script survived a switch to crawl 2")
	}

	c.put(1, entry("u1", 10))
	now = t0.Add(time.Hour)
	if _, ok := c.get(1, "u1"); ok || c.order.Len() != 0 {
		t.Fatal("a stale entry was served or kept")
	}
	now = t0

	for i := range cacheMaxEntries + 1 {
		c.put(1, entry(string(rune('A'+i)), 1))
	}
	if c.order.Len() != cacheMaxEntries {
		t.Fatalf("%d entries, want at most %d", c.order.Len(), cacheMaxEntries)
	}
	if _, ok := c.get(1, "A"); ok {
		t.Fatal("the least recently used entry was not evicted")
	}

	c.put(3, entry("big1", cacheMaxBytes/2))
	c.put(3, entry("big2", cacheMaxBytes/2))
	c.put(3, entry("big3", cacheMaxBytes/2))
	if c.bytes > cacheMaxBytes || c.order.Len() != 2 {
		t.Fatalf("%d bytes in %d entries, want within %d", c.bytes, c.order.Len(), cacheMaxBytes)
	}
	c.put(3, entry("huge", cacheMaxBytes+1))
	if _, ok := c.get(3, "huge"); ok {
		t.Fatal("an entry larger than the cache was stored")
	}
}

func TestRequestDirectivesBypassTheCache(t *testing.T) {
	for _, h := range []map[string]any{{"Cache-Control": "no-cache"}, {"cache-control": "max-age=0"}, {"Pragma": "no-cache"}} {
		if !requestBypassesCache(h) {
			t.Errorf("request headers %v do not bypass the cache", h)
		}
	}
	if requestBypassesCache(map[string]any{"Accept": "*/*", "Referer": "https://example.test/"}) {
		t.Error("an ordinary script request bypasses the cache")
	}
}
