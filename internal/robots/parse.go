// Package robots implements robots.txt (RFC 9309) for the crawler: a parser
// and matcher (this file) and a checker that fetches, caches and enforces a
// site's rules for every request (checker.go, D-45, D-46).
package robots

import (
	"bytes"
	"strings"
)

// MaxSize is how much of a robots.txt file is parsed; RFC 9309 requires at
// least 500 KiB. Anything after it is ignored.
const MaxSize = 500 << 10

type rule struct {
	allow   bool
	pattern string // normalized (see normalizePattern); may contain * and a final $
}

type group struct {
	agents []string // lowercased product tokens, or "*"
	rules  []rule
}

// Robots is a parsed robots.txt file.
type Robots struct {
	groups []group
}

// Parse parses a robots.txt body. It never fails: lines it does not
// understand are ignored, so an empty, invalid or HTML body allows
// everything (RFC 9309 §2.2).
func Parse(body []byte) *Robots {
	if len(body) > MaxSize {
		body = body[:MaxSize]
	}
	body = bytes.TrimPrefix(body, []byte("\xef\xbb\xbf")) // UTF-8 byte order mark

	r := &Robots{}
	var cur *group
	inRules := false // the current group has seen a rule line
	for _, line := range strings.Split(string(body), "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		switch key {
		case "user-agent":
			// Consecutive user-agent lines form one group; one after a rule starts a new group.
			if cur == nil || inRules {
				r.groups = append(r.groups, group{})
				cur = &r.groups[len(r.groups)-1]
				inRules = false
			}
			cur.agents = append(cur.agents, productToken(value))
		case "allow", "disallow":
			if cur == nil {
				continue // rules before any user-agent line belong to no group
			}
			inRules = true
			if value == "" {
				continue // an empty rule matches nothing
			}
			cur.rules = append(cur.rules, rule{allow: key == "allow", pattern: normalizePattern(value)})
		}
	}
	return r
}

// productToken returns the lowercased product token of a user-agent value,
// e.g. "BlockchainGovernanceWatch/0.1" -> "blockchaingovernancewatch".
func productToken(v string) string {
	if i := strings.IndexAny(v, "/ \t"); i >= 0 {
		v = v[:i]
	}
	return strings.ToLower(v)
}

// Allowed reports whether the crawler with the given product token (e.g.
// "BlockchainGovernanceWatch") may fetch target, the URL's escaped path and
// query (e.g. "/a/b?c=d"). Rules come from every group naming the product
// token (case-insensitively) or, if there is none, from the "*" groups. The
// longest matching rule wins and Allow wins a tie (RFC 9309 §2.2.2).
// /robots.txt itself is always allowed.
func (r *Robots) Allowed(product, target string) bool {
	if target == "" {
		target = "/"
	}
	if target == "/robots.txt" {
		return true
	}
	rules := r.rulesFor(strings.ToLower(product))
	best, allowed := -1, true
	for _, ru := range rules {
		if !match(ru.pattern, target) {
			continue
		}
		n := len(ru.pattern)
		if n > best || (n == best && ru.allow) {
			best, allowed = n, ru.allow
		}
	}
	return allowed
}

func (r *Robots) rulesFor(product string) []rule {
	var specific, star []rule
	foundSpecific := false
	for _, g := range r.groups {
		switch {
		case contains(g.agents, product):
			specific = append(specific, g.rules...)
			foundSpecific = true
		case contains(g.agents, "*"):
			star = append(star, g.rules...)
		}
	}
	if foundSpecific {
		return specific
	}
	return star
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// match reports whether target starts with pattern, where * matches any
// sequence of characters and a final $ anchors the end.
func match(pattern, target string) bool {
	if strings.HasSuffix(pattern, "$") {
		pattern = pattern[:len(pattern)-1]
	} else {
		pattern += "*" // patterns match prefixes
	}
	// Glob matching with backtracking to the last *.
	p, t := 0, 0
	star, mark := -1, 0
	for t < len(target) {
		switch {
		case p < len(pattern) && pattern[p] == '*':
			star, mark = p, t
			p++
		case p < len(pattern) && pattern[p] == target[t]:
			p++
			t++
		case star >= 0:
			p = star + 1
			mark++
			t = mark
		default:
			return false
		}
	}
	for p < len(pattern) && pattern[p] == '*' {
		p++
	}
	return p == len(pattern)
}

// normalizePattern puts a rule path into the form urlnorm gives URL paths,
// so they compare octet by octet: percent-escapes in uppercase hex, escapes
// of unreserved characters decoded, other non-ASCII and control bytes and
// spaces percent-encoded. * and $ keep their meaning.
func normalizePattern(p string) string {
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch {
		case c == '%' && i+2 < len(p) && isHex(p[i+1]) && isHex(p[i+2]):
			v := unhex(p[i+1])<<4 | unhex(p[i+2])
			if isUnreserved(v) {
				b.WriteByte(v)
			} else {
				b.WriteByte('%')
				b.WriteByte(upper(p[i+1]))
				b.WriteByte(upper(p[i+2]))
			}
			i += 2
		case c >= 0x80 || c <= 0x20 || c == 0x7f:
			const hexDigits = "0123456789ABCDEF"
			b.WriteByte('%')
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&0xf])
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func isHex(c byte) bool {
	return ('0' <= c && c <= '9') || ('a' <= c && c <= 'f') || ('A' <= c && c <= 'F')
}

func unhex(c byte) byte {
	switch {
	case '0' <= c && c <= '9':
		return c - '0'
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10
	default:
		return c - 'A' + 10
	}
}

func upper(c byte) byte {
	if 'a' <= c && c <= 'f' {
		return c - 'a' + 'A'
	}
	return c
}

func isUnreserved(c byte) bool {
	return ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || ('0' <= c && c <= '9') ||
		c == '-' || c == '.' || c == '_' || c == '~'
}
