// Package urlnorm normalizes URLs into the canonical form used as the
// deduplication key (the shared seen set, D-13).
//
// Only transformations that keep the URL pointing at the same resource are
// applied (RFC 3986 §6), plus query sorting and fragment removal, which are
// standard for crawlers. Site-specific rules (for example trailing slashes or
// tracking parameters) belong in the site adapters.
package urlnorm

import (
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
)

// Normalize returns the canonical form of an absolute http or https URL:
//
//   - scheme and host are lowercased, and a trailing dot on the host is removed
//   - the default port (80 for http, 443 for https) is removed
//   - an empty path becomes "/"
//   - "." and ".." path segments are resolved
//   - percent-encodings are uppercased, and encoded unreserved characters are decoded
//   - query parameters are sorted by name (keeping the order of repeated names),
//     and an empty query is removed
//   - the fragment is removed
//
// URLs with credentials (user:pass@host) are rejected so secrets are never stored.
func Normalize(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("parsing URL %q: %w", raw, err)
	}
	if !u.IsAbs() {
		return "", fmt.Errorf("URL %q is not absolute", raw)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("URL %q: unsupported scheme %q", raw, u.Scheme)
	}
	if u.User != nil {
		return "", fmt.Errorf("URL %q: credentials in URLs are not allowed", raw)
	}
	if u.Opaque != "" {
		return "", fmt.Errorf("URL %q is not hierarchical", raw)
	}

	host, err := normalizeHost(u, scheme)
	if err != nil {
		return "", fmt.Errorf("URL %q: %w", raw, err)
	}

	path := removeDotSegments(normalizePercentEncoding(u.EscapedPath()))
	if path == "" {
		path = "/"
	}

	var b strings.Builder
	b.WriteString(scheme)
	b.WriteString("://")
	b.WriteString(host)
	b.WriteString(path)
	if query := normalizeQuery(u.RawQuery); query != "" {
		b.WriteByte('?')
		b.WriteString(query)
	}
	return b.String(), nil
}

// Host returns the lowercased host name (without port) of a URL, as used for
// site allow-lists and per-domain rate limits.
func Host(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("parsing URL %q: %w", raw, err)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return "", fmt.Errorf("URL %q has no host", raw)
	}
	return host, nil
}

func normalizeHost(u *url.URL, scheme string) (string, error) {
	// Hostname and Port strip IPv6 brackets, so the literal is re-bracketed below.
	host, port := u.Hostname(), u.Port()
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" {
		return "", errors.New("missing host")
	}
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if strings.Contains(host, ":") { // IPv6 literal
		host = "[" + host + "]"
	}
	if port != "" {
		return host + ":" + port, nil
	}
	return host, nil
}

// normalizeQuery sorts "name=value" pairs by name with a stable sort, so
// repeated names keep their relative order (it can be significant).
func normalizeQuery(raw string) string {
	if raw == "" {
		return ""
	}
	var pairs []string
	for _, p := range strings.Split(raw, "&") {
		if p != "" {
			pairs = append(pairs, normalizePercentEncoding(p))
		}
	}
	sort.SliceStable(pairs, func(i, j int) bool {
		return queryName(pairs[i]) < queryName(pairs[j])
	})
	return strings.Join(pairs, "&")
}

func queryName(pair string) string {
	name, _, _ := strings.Cut(pair, "=")
	return name
}

// normalizePercentEncoding uppercases the hex digits of percent-encodings and
// decodes encoded unreserved characters (RFC 3986 §6.2.2.2). Other characters
// stay encoded, so for example %2F is never turned into a path separator.
func normalizePercentEncoding(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]) {
			c := unhex(s[i+1])<<4 | unhex(s[i+2])
			if isUnreserved(c) {
				b.WriteByte(c)
			} else {
				b.WriteByte('%')
				b.WriteString(strings.ToUpper(s[i+1 : i+3]))
			}
			i += 2
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// removeDotSegments implements RFC 3986 §5.2.4. Unlike path.Clean it keeps
// trailing slashes and repeated slashes, which servers may treat differently.
func removeDotSegments(path string) string {
	var out []string
	input := path
	for input != "" {
		switch {
		case strings.HasPrefix(input, "../"):
			input = input[3:]
		case strings.HasPrefix(input, "./"):
			input = input[2:]
		case strings.HasPrefix(input, "/./"):
			input = input[2:]
		case input == "/.":
			input = "/"
		case strings.HasPrefix(input, "/../"):
			input = input[3:]
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
		case input == "/..":
			input = "/"
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
		case input == "." || input == "..":
			input = ""
		default:
			start := 0
			if input[0] == '/' {
				start = 1
			}
			end := strings.IndexByte(input[start:], '/')
			if end < 0 {
				end = len(input)
			} else {
				end += start
			}
			out = append(out, input[:end])
			input = input[end:]
		}
	}
	return strings.Join(out, "")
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

func isUnreserved(c byte) bool {
	return ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || ('0' <= c && c <= '9') ||
		c == '-' || c == '.' || c == '_' || c == '~'
}
