package webui

import (
	"encoding/json"
	"fmt"
	"html/template"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// templateFuncs are the helpers available to every template. None of them
// marks scraped text as trusted HTML: html/template escapes all of it.
var templateFuncs = template.FuncMap{
	"fmtTime":  fmtTime,
	"fmtTimeP": func(t *time.Time) string { return fmtTimePtr(t) },
	"safeURL":  safeURL,
	"seq": func(from, to int) []int {
		var out []int
		for i := from; i <= to; i++ {
			out = append(out, i)
		}
		return out
	},
	"shortHash": func(s string) string { return truncate(s, 12) },
	"truncate":  truncate,
	"intOrNA":   intOrNA,
	"add":       func(a, b int) int { return a + b },
	"heading":   headingLevel,
	"fields":    documentFields,
	"siteLabel": siteLabel,
	"kb":        func(n int) string { return fmt.Sprintf("%.1f KB", float64(n)/1024) },
	"stopOf":    func(site string, st *siteStop) siteInfo { return siteInfo{Name: site, SiteStop: st} },
	"provenance": func(p string) string {
		if l, ok := provenanceLabels[p]; ok {
			return l
		}
		return p
	},
	"joinPath": func(p []string) string { return strings.Join(p, " › ") },
}

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.UTC().Format("2006-01-02 15:04:05 UTC")
}

func fmtTimePtr(t *time.Time) string {
	if t == nil {
		return "—"
	}
	return fmtTime(*t)
}

// safeURL returns raw as a link target only when it is an absolute http or
// https URL; anything else (javascript:, data:, relative) gives "" and the
// template shows the text without a link.
func safeURL(raw string) template.URL {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return ""
	}
	// The URL is a parsed http(s) URL; html/template still escapes it in
	// the attribute.
	return template.URL(u.String()) // #nosec G203 -- scheme checked above
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// intOrNA shows an unknown (null) metric as "unavailable", never as 0.
func intOrNA(p *int) string {
	if p == nil {
		return "unavailable"
	}
	return strconv.Itoa(*p)
}

// headingLevel maps a block's heading level (1-6) to h2-h6: the page title
// is the h1.
func headingLevel(level int) int {
	return min(max(level+1, 2), 6)
}

type field struct {
	Key   string
	Value string
}

// documentFields returns a document's site-specific fields as sorted
// key/value text.
func documentFields(raw json.RawMessage) []field {
	var m map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &m) != nil {
		return nil
	}
	out := make([]field, 0, len(m))
	for k, v := range m {
		var s string
		switch x := v.(type) {
		case string:
			s = x
		case nil:
			s = "—"
		default:
			s = fieldText(x)
		}
		out = append(out, field{Key: strings.ReplaceAll(k, "_", " "), Value: s})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// fieldText shows a field value as plain text: lists of values comma
// separated, objects as JSON (the template escapes the result).
func fieldText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64, bool:
		return fmt.Sprint(x)
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = fieldText(e)
		}
		return strings.Join(parts, ", ")
	default:
		var b strings.Builder
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		if enc.Encode(x) != nil {
			return ""
		}
		return strings.TrimSpace(b.String())
	}
}

// siteLabel describes a site for people: local fixture sites are copies
// served by a local test server, not data fetched from the real website.
func siteLabel(local bool) string {
	if local {
		return "local fixture"
	}
	return ""
}

func urlQueryEscape(s string) string { return url.QueryEscape(s) }

// pager is the pagination of a list, with links that keep the other query
// parameters (search text, site filter, ...).
type pager struct {
	Page       int
	TotalPages int
	Total      int
	PrevURL    string
	NextURL    string
}

func newPager(path string, query url.Values, param string, page, pageSize, total int) pager {
	p := pager{Page: page, Total: total, TotalPages: max(1, (total+pageSize-1)/pageSize)}
	link := func(n int) string {
		q := url.Values{}
		for k, v := range query {
			q[k] = v
		}
		if n <= 1 {
			q.Del(param)
		} else {
			q.Set(param, strconv.Itoa(n))
		}
		if len(q) == 0 {
			return path
		}
		return path + "?" + q.Encode()
	}
	if page > 1 {
		p.PrevURL = link(page - 1)
	}
	if page < p.TotalPages {
		p.NextURL = link(page + 1)
	}
	return p
}

// pageParam reads a 1-based page number; anything invalid is page 1.
func pageParam(q url.Values, name string) int {
	n, err := strconv.Atoi(q.Get(name))
	if err != nil || n < 1 || n > 100000 {
		return 1
	}
	return n
}
