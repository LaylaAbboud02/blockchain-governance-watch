// Package bips is the site adapter for Site A, bips.dev (Bitcoin Improvement
// Proposals). It extracts a document from one BIP page with goquery
// selectors and plain string parsing; no LLM-based extraction (GR-2).
//
// Page structure (see testdata/): the BIP is the page's single <article>. Its
// first child is <pre><code> holding the BIP preamble as "Key: value" lines,
// where more deeply indented lines continue the previous value. The preamble
// becomes the document's title and fields; the rest of the article becomes
// its content blocks.
package bips

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/clean"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
)

// Site identification.
const (
	Name = "bips"
	Host = "bips.dev"
)

// Site returns the bips.dev site definition. Its safeguards are in place
// (robots.txt, the shared rate limiter, 429/Retry-After handling, the
// required crawler contact), but fetching stays disabled until live crawling
// is explicitly authorized, in its own reviewed change (D-32, D-49).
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
		Limits:       sites.Limits{MaxPages: DefaultMaxPages, MaxDepth: DefaultMaxDepth},
		RateInterval: RateInterval,
	}
}

// field describes how one preamble header is stored in Document.Fields.
type field struct {
	key  string
	kind fieldKind
}

type fieldKind int

const (
	kindText    fieldKind = iota // string; continuation lines joined with a space
	kindLines                    // []string, one entry per line
	kindPersons                  // []string of names, e-mail addresses removed
	kindBIPs                     // []string of BIP numbers
)

// headers maps preamble header names (BIP 2 and BIP 3 conventions) to fields.
// Headers not listed here, and the Title and BIP headers (which become the
// title and the "bip" field), stay only in the raw HTML.
var headers = map[string]field{
	// BIP 3 renamed Author to Authors and Post-History to Discussion; both
	// spellings map to the same field.
	"Author":               {"authors", kindPersons},
	"Authors":              {"authors", kindPersons},
	"Deputies":             {"deputies", kindPersons}, // BIP 3
	"Post-History":         {"discussion", kindLines},
	"Discussion":           {"discussion", kindLines},
	"Status":               {"status", kindText},
	"Type":                 {"type", kindText},
	"Layer":                {"layer", kindText},
	"Created":              {"created", kindText},  // BIP 2
	"Assigned":             {"assigned", kindText}, // BIP 3
	"License":              {"license", kindText},
	"License-Code":         {"license_code", kindText},
	"Version":              {"version", kindText},
	"Comments-URI":         {"comments_uri", kindText},
	"Comments-Summary":     {"comments_summary", kindText},
	"Requires":             {"requires", kindBIPs},
	"Replaces":             {"replaces", kindBIPs},
	"Superseded-By":        {"superseded_by", kindBIPs},
	"Proposed-Replacement": {"proposed_replacement", kindBIPs},
}

// required fields, in addition to the BIP number and title.
var required = []string{"authors", "status", "type"}

// Extract turns a bips.dev BIP page into a validated document. pageURL must
// be a BIP page URL ("/<number>/"); its number must match the preamble.
func Extract(pageURL string, body []byte) (document.Document, error) {
	number, err := numberFromURL(pageURL)
	if err != nil {
		return document.Document{}, err
	}

	page, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return document.Document{}, fmt.Errorf("bips: parsing HTML: %w", err)
	}
	article := page.Find("article")
	if article.Length() != 1 {
		return document.Document{}, fmt.Errorf("bips: want exactly one <article>, found %d", article.Length())
	}
	pre := article.Children().First()
	if !pre.Is("pre") {
		return document.Document{}, errors.New("bips: preamble not found (the article does not start with <pre>)")
	}

	preamble, err := parsePreamble(pre.Text())
	if err != nil {
		return document.Document{}, err
	}
	doc, err := fromPreamble(preamble, number)
	if err != nil {
		return document.Document{}, err
	}

	// The preamble is stored as fields, not as a content block (D-34).
	content := article.Clone()
	content.Children().First().Remove()
	doc.Blocks = clean.Blocks(content)

	if err := doc.Validate(); err != nil {
		return document.Document{}, fmt.Errorf("bips: invalid document: %w", err)
	}
	return doc, nil
}

// numberFromURL returns the BIP number from a URL whose path is "/<number>/".
func numberFromURL(pageURL string) (int, error) {
	u, err := url.Parse(pageURL)
	if err != nil {
		return 0, fmt.Errorf("bips: parsing URL: %w", err)
	}
	segment := strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/")
	n, err := strconv.Atoi(segment)
	if err != nil || n < 0 || strconv.Itoa(n) != segment {
		return 0, fmt.Errorf("bips: %q is not a BIP page URL (want /<number>/)", pageURL)
	}
	return n, nil
}

// header is one preamble entry; lines holds the first value line and any continuation lines.
type header struct {
	name  string
	lines []string
}

// parsePreamble splits the preamble into headers. A header line is
// "Name: value" at the preamble's base indentation; a more deeply indented
// line continues the previous header.
func parsePreamble(text string) ([]header, error) {
	var hs []header
	base := -1
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if base < 0 {
			base = indent
		}
		if indent > base && len(hs) > 0 {
			last := &hs[len(hs)-1]
			last.lines = append(last.lines, trimmed)
			continue
		}
		name, value, ok := strings.Cut(trimmed, ":")
		if !ok || !isHeaderName(name) {
			return nil, fmt.Errorf("bips: malformed preamble line %q", trimmed)
		}
		h := header{name: name}
		if v := strings.TrimSpace(value); v != "" {
			h.lines = append(h.lines, v)
		}
		hs = append(hs, h)
	}
	if len(hs) == 0 {
		return nil, errors.New("bips: preamble is empty")
	}
	return hs, nil
}

func isHeaderName(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

// fromPreamble builds the title and fields from the preamble headers.
func fromPreamble(hs []header, urlNumber int) (document.Document, error) {
	fields := map[string]any{}
	var title string
	var errs []error
	seenBIP, seenTitle := false, false

	for _, h := range hs {
		value := strings.Join(h.lines, " ")
		switch h.name {
		case "BIP":
			// A second BIP header would make the page's identity ambiguous.
			if seenBIP {
				errs = append(errs, errors.New("BIP header appears more than once"))
				continue
			}
			seenBIP = true
			n, err := strconv.Atoi(value)
			switch {
			case err != nil:
				errs = append(errs, fmt.Errorf("BIP header %q is not a number", value))
			case n != urlNumber:
				errs = append(errs, fmt.Errorf("BIP header %d does not match the URL's BIP %d", n, urlNumber))
			default:
				fields["bip"] = n
			}
			continue
		case "Title":
			if seenTitle {
				errs = append(errs, errors.New("title header appears more than once"))
				continue
			}
			seenTitle = true
			title = value
			continue
		}

		f, ok := headers[h.name]
		if !ok || len(h.lines) == 0 {
			continue
		}
		if _, dup := fields[f.key]; dup {
			errs = append(errs, fmt.Errorf("header for field %q appears more than once", f.key))
			continue
		}
		switch f.kind {
		case kindText:
			fields[f.key] = value
		case kindLines:
			fields[f.key] = append([]string(nil), h.lines...)
		case kindPersons:
			if names := personNames(h.lines); len(names) > 0 {
				fields[f.key] = names
			}
		case kindBIPs:
			if numbers := bipNumbers(value); len(numbers) > 0 {
				fields[f.key] = numbers
			}
		}
	}

	if !seenBIP {
		errs = append(errs, errors.New("BIP header is missing"))
	}
	if title == "" {
		errs = append(errs, errors.New("title header is missing"))
	}
	for _, key := range required {
		if _, ok := fields[key]; !ok {
			errs = append(errs, fmt.Errorf("required field %q is missing", key))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return document.Document{}, fmt.Errorf("bips: preamble: %w", err)
	}
	return document.Document{Title: fmt.Sprintf("BIP %d: %s", urlNumber, title), Fields: fields}, nil
}

// personNames returns the names in author lines such as
// "Jane Doe <jane@example.org>", without e-mail addresses (D-34).
// Several people on one line are separated by commas.
func personNames(lines []string) []string {
	var names []string
	for _, line := range lines {
		for _, part := range strings.Split(stripAngleBrackets(line), ",") {
			var words []string
			for _, w := range strings.Fields(part) {
				if !strings.Contains(w, "@") { // a bare address
					words = append(words, w)
				}
			}
			if name := strings.Join(words, " "); name != "" {
				names = append(names, name)
			}
		}
	}
	return names
}

// stripAngleBrackets removes "<...>" segments, which hold e-mail addresses in BIP preambles.
func stripAngleBrackets(s string) string {
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch {
		case r == '<':
			depth++
		case r == '>' && depth > 0:
			depth--
		case depth == 0:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// bipNumbers returns the BIP numbers in a value such as "32, 173" or "BIP 2".
func bipNumbers(value string) []string {
	var numbers []string
	for _, tok := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		if n, err := strconv.Atoi(tok); err == nil && n >= 0 {
			numbers = append(numbers, strconv.Itoa(n))
		}
	}
	return numbers
}
