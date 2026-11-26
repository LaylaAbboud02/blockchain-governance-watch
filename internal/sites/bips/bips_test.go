package bips

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// fixtures are the saved, unmodified bips.dev pages (see testdata/README.md).
var fixtures = []struct {
	file         string
	url          string
	title        string
	fields       map[string]any
	firstHeading string
	tables       int
}{
	{
		file:  "bip-0003.html",
		url:   "https://bips.dev/3/",
		title: "BIP 3: Updated BIP Process",
		fields: map[string]any{
			"bip":      3,
			"authors":  []string{"Murch"},
			"status":   "Deployed",
			"type":     "Process",
			"assigned": "2025-01-09",
			"license":  "BSD-2-Clause",
			"discussion": []string{
				"2024-05-13: https://github.com/murchandamus/bips/pull/2",
				"2024-04-02: https://gnusha.org/pi/bitcoindev/59fa94cea6f70e02b1ce0da07ae230670730171c.camel@timruffing.de/#t",
			},
			"version":  "1.4.0",
			"requires": []string{"123"},
			"replaces": []string{"2"},
		},
		firstHeading: "Abstract",
		tables:       0,
	},
	{
		file:  "bip-0009.html",
		url:   "https://bips.dev/9/",
		title: "BIP 9: Version bits with timeout and delay",
		fields: map[string]any{
			"bip":      9,
			"authors":  []string{"Pieter Wuille", "Peter Todd", "Greg Maxwell", "Rusty Russell"},
			"status":   "Deployed",
			"type":     "Informational",
			"assigned": "2015-10-04",
			"license":  "PD",
		},
		firstHeading: "Abstract",
		tables:       2,
	},
	{
		file:  "bip-0173.html",
		url:   "https://bips.dev/173/",
		title: "BIP 173: Base32 address format for native v0-16 witness outputs",
		fields: map[string]any{
			"bip":                  173,
			"layer":                "Applications",
			"authors":              []string{"Pieter Wuille", "Greg Maxwell"},
			"comments_summary":     "No comments yet.",
			"comments_uri":         "https://github.com/bitcoin/bips/wiki/Comments:BIP-0173",
			"status":               "Deployed",
			"type":                 "Informational",
			"assigned":             "2017-03-20",
			"license":              "BSD-2-Clause",
			"replaces":             []string{"142"},
			"proposed_replacement": []string{"350"},
		},
		firstHeading: "Introduction",
		tables:       2,
	},
}

func TestExtractFixtures(t *testing.T) {
	for _, fx := range fixtures {
		t.Run(fx.file, func(t *testing.T) {
			body := readFixture(t, fx.file)
			doc, err := Extract(fx.url, body)
			if err != nil {
				t.Fatalf("Extract() error = %v", err)
			}

			if doc.Title != fx.title {
				t.Errorf("Title = %q, want %q", doc.Title, fx.title)
			}
			page, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			if pageTitle := strings.TrimSpace(page.Find("title").Text()); doc.Title != pageTitle {
				t.Errorf("Title %q differs from the page <title> %q", doc.Title, pageTitle)
			}

			if !reflect.DeepEqual(doc.Fields, fx.fields) {
				for k, want := range fx.fields {
					if got := doc.Fields[k]; !reflect.DeepEqual(got, want) {
						t.Errorf("Fields[%q] = %#v, want %#v", k, got, want)
					}
				}
				for k, got := range doc.Fields {
					if _, ok := fx.fields[k]; !ok {
						t.Errorf("unexpected Fields[%q] = %#v", k, got)
					}
				}
			}

			if err := doc.Validate(); err != nil {
				t.Errorf("Validate() = %v", err)
			}
			first := doc.Blocks[0]
			if first.Type != document.BlockHeading || first.Text != fx.firstHeading {
				t.Errorf("first block = %+v, want heading %q", first, fx.firstHeading)
			}

			// The preamble is not a block. (BIP 3 itself contains code blocks
			// that document the header template; those stay.)
			_, titleText, _ := strings.Cut(fx.title, ": ")
			tables := 0
			for _, b := range doc.Blocks {
				if b.Type == document.BlockTable {
					tables++
				}
				if strings.Contains(b.Text, "Title: "+titleText) {
					t.Errorf("preamble leaked into block %+v", b)
				}
			}
			if tables != fx.tables {
				t.Errorf("tables = %d, want %d", tables, fx.tables)
			}
		})
	}
}

func TestExtractStoresNoEmailAddresses(t *testing.T) {
	for _, fx := range fixtures {
		body := readFixture(t, fx.file)
		if !bytes.Contains(body, []byte("&lt;")) || !bytes.Contains(body, []byte("@")) {
			t.Fatalf("%s: test setup: fixture should contain author e-mail addresses", fx.file)
		}
		doc, err := Extract(fx.url, body)
		if err != nil {
			t.Fatalf("%s: Extract() error = %v", fx.file, err)
		}
		for _, name := range doc.Fields["authors"].([]string) {
			if strings.ContainsAny(name, "@<>") {
				t.Errorf("%s: author %q contains an e-mail address", fx.file, name)
			}
		}
		for k, v := range doc.Fields {
			if s, ok := v.(string); ok && strings.ContainsAny(s, "<>") {
				t.Errorf("%s: Fields[%q] = %q contains angle brackets", fx.file, k, s)
			}
		}
	}
}

func TestExtractIsDeterministic(t *testing.T) {
	body := readFixture(t, "bip-0009.html")
	a, err := Extract("https://bips.dev/9/", body)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Extract("https://bips.dev/9/", body)
	if err != nil {
		t.Fatal(err)
	}
	ha, err := a.Hash()
	if err != nil {
		t.Fatal(err)
	}
	hb, err := b.Hash()
	if err != nil {
		t.Fatal(err)
	}
	if ha != hb {
		t.Errorf("hashes differ: %s vs %s", ha, hb)
	}
}

func TestExtractKeepsTableStructure(t *testing.T) {
	doc, err := Extract("https://bips.dev/9/", readFixture(t, "bip-0009.html"))
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range doc.Blocks {
		if b.Type == document.BlockTable {
			if want := []string{"Key", "Required", "Type", "Description"}; !reflect.DeepEqual(b.Header, want) {
				t.Errorf("table header = %q, want %q", b.Header, want)
			}
			if len(b.Rows) == 0 {
				t.Error("table has no rows")
			}
		}
	}
}

func TestSite(t *testing.T) {
	s := Site()
	if err := s.Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
	if s.Name != Name || s.Scheme != "https" || s.Host != Host || s.FetchEnabled {
		t.Errorf("Site() = %+v, want https://bips.dev with fetching disabled", s)
	}
}

// page wraps a preamble and article body in the bips.dev structure.
func page(preamble, rest string) []byte {
	return []byte("<html><head><title>t</title></head><body><div><article>\n<pre><code>" +
		preamble + "</code></pre>\n" + rest + "</article></div></body></html>")
}

const okPreamble = "  BIP: 42\n  Title: Example\n  Authors: Jane Doe &lt;jane@example.org&gt;\n  Status: Draft\n  Type: Informational\n"

func TestExtractNewerHeaderConventions(t *testing.T) {
	// BIP 3 style: Authors, Deputies, Assigned, Discussion, Version, Proposed-Replacement.
	preamble := "  BIP: 42\n" +
		"  Title: Newer style\n" +
		"  Authors: Jane Doe &lt;jane@example.org&gt;\n" +
		"  Deputies: John Roe &lt;john@example.org&gt;\n" +
		"  Status: Complete\n" +
		"  Type: Specification\n" +
		"  Assigned: 2025-03-01\n" +
		"  License: CC0-1.0 OR MIT\n" +
		"  Discussion: 2025-01-02: https://example.org/a\n" +
		"              2025-02-03: https://example.org/b\n" +
		"  Version: 1.0.0\n" +
		"  Proposed-Replacement: 43\n"
	doc, err := Extract("https://bips.dev/42/", page(preamble, "<h2>Abstract</h2><p>Text.</p>"))
	if err != nil {
		t.Fatalf("Extract() error = %v", err)
	}
	want := map[string]any{
		"bip":                  42,
		"authors":              []string{"Jane Doe"},
		"deputies":             []string{"John Roe"},
		"status":               "Complete",
		"type":                 "Specification",
		"assigned":             "2025-03-01",
		"license":              "CC0-1.0 OR MIT",
		"discussion":           []string{"2025-01-02: https://example.org/a", "2025-02-03: https://example.org/b"},
		"version":              "1.0.0",
		"proposed_replacement": []string{"43"},
	}
	if !reflect.DeepEqual(doc.Fields, want) {
		t.Errorf("Fields =\n%#v\nwant\n%#v", doc.Fields, want)
	}
}

func TestExtractOlderHeaderConventions(t *testing.T) {
	// BIP 2 style: Author (singular), Created, Post-History, Superseded-By,
	// License-Code, several authors on one line, a bare address, an unknown header.
	preamble := "  BIP: 42\n" +
		"  Layer: Consensus (soft fork)\n" +
		"  Title: Older style\n" +
		"  Author: Jane Doe &lt;jane@example.org&gt;, John Roe &lt;john@example.org&gt;\n" +
		"          Richard Miles jane.alt@example.org\n" +
		"  Comments-URI: https://example.org/comments\n" +
		"  Status: Final\n" +
		"  Type: Standards Track\n" +
		"  Created: 2016-02-04\n" +
		"  License: BSD-2-Clause\n" +
		"  License-Code: MIT\n" +
		"  Post-History: 2016-02-05: https://example.org/thread\n" +
		"  Requires: BIP 32, 173\n" +
		"  Superseded-By: 350\n" +
		"  Shepherd: Unknown Header &lt;x@example.org&gt;\n"
	doc, err := Extract("https://bips.dev/42/", page(preamble, "<h2>Abstract</h2><p>Text.</p>"))
	if err != nil {
		t.Fatalf("Extract() error = %v", err)
	}
	want := map[string]any{
		"bip":           42,
		"layer":         "Consensus (soft fork)",
		"authors":       []string{"Jane Doe", "John Roe", "Richard Miles"},
		"comments_uri":  "https://example.org/comments",
		"status":        "Final",
		"type":          "Standards Track",
		"created":       "2016-02-04",
		"license":       "BSD-2-Clause",
		"license_code":  "MIT",
		"discussion":    []string{"2016-02-05: https://example.org/thread"},
		"requires":      []string{"32", "173"},
		"superseded_by": []string{"350"},
	}
	if !reflect.DeepEqual(doc.Fields, want) {
		t.Errorf("Fields =\n%#v\nwant\n%#v", doc.Fields, want)
	}
	if doc.Title != "BIP 42: Older style" {
		t.Errorf("Title = %q", doc.Title)
	}
}

func TestExtractRejects(t *testing.T) {
	ok := page(okPreamble, "<h2>Abstract</h2><p>Text.</p>")
	if _, err := Extract("https://bips.dev/42/", ok); err != nil {
		t.Fatalf("baseline page rejected: %v", err)
	}

	tests := []struct {
		name    string
		url     string
		body    []byte
		wantErr string
	}{
		{"home page URL", "https://bips.dev/", ok, "not a BIP page URL"},
		{"non-numeric URL", "https://bips.dev/authors/", ok, "not a BIP page URL"},
		{"zero-padded URL", "https://bips.dev/042/", ok, "not a BIP page URL"},
		{"nested URL", "https://bips.dev/42/x/", ok, "not a BIP page URL"},
		{"no article", "https://bips.dev/42/", []byte("<html><body><p>x</p></body></html>"), "exactly one <article>"},
		{"two articles", "https://bips.dev/42/", []byte("<article><pre>BIP: 42</pre></article><article></article>"), "exactly one <article>"},
		{"no preamble", "https://bips.dev/42/", []byte("<article><h2>Abstract</h2><pre>BIP: 42</pre></article>"), "preamble not found"},
		{"empty preamble", "https://bips.dev/42/", page("  \n", "<p>x</p>"), "preamble is empty"},
		{"malformed line", "https://bips.dev/42/", page("  BIP: 42\n  just text\n", "<p>x</p>"), "malformed preamble line"},
		{"number mismatch", "https://bips.dev/43/", ok, "does not match the URL"},
		{"BIP not a number", "https://bips.dev/42/", page(strings.Replace(okPreamble, "BIP: 42", "BIP: forty-two", 1), "<p>x</p>"), "is not a number"},
		{"missing BIP", "https://bips.dev/42/", page(strings.Replace(okPreamble, "  BIP: 42\n", "", 1), "<p>x</p>"), "BIP header is missing"},
		{"missing title", "https://bips.dev/42/", page(strings.Replace(okPreamble, "  Title: Example\n", "", 1), "<p>x</p>"), "title header is missing"},
		{"missing status", "https://bips.dev/42/", page(strings.Replace(okPreamble, "  Status: Draft\n", "", 1), "<p>x</p>"), `"status" is missing`},
		{"missing type", "https://bips.dev/42/", page(strings.Replace(okPreamble, "  Type: Informational\n", "", 1), "<p>x</p>"), `"type" is missing`},
		{"authors without names", "https://bips.dev/42/", page(strings.Replace(okPreamble, "Jane Doe ", "", 1), "<p>x</p>"), `"authors" is missing`},
		{"Author and Authors", "https://bips.dev/42/", page(okPreamble+"  Author: John Roe\n", "<p>x</p>"), "more than once"},
		{"duplicate BIP, same number", "https://bips.dev/42/", page(okPreamble+"  BIP: 42\n", "<p>x</p>"), "BIP header appears more than once"},
		{"duplicate BIP, other number", "https://bips.dev/42/", page(okPreamble+"  BIP: 43\n", "<p>x</p>"), "BIP header appears more than once"},
		{"duplicate BIP before the URL's number", "https://bips.dev/42/", page("  BIP: 43\n"+okPreamble, "<p>x</p>"), "BIP header appears more than once"},
		{"duplicate title, same text", "https://bips.dev/42/", page(okPreamble+"  Title: Example\n", "<p>x</p>"), "title header appears more than once"},
		{"duplicate title, other text", "https://bips.dev/42/", page(okPreamble+"  Title: Replacement\n", "<p>x</p>"), "title header appears more than once"},
		{"no content after preamble", "https://bips.dev/42/", page(okPreamble, ""), "invalid document"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Extract(tt.url, tt.body)
			if err == nil {
				t.Fatal("Extract() error = nil, want rejection")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want it to mention %q", err, tt.wantErr)
			}
		})
	}
}

func TestExtractReportsAllPreambleProblems(t *testing.T) {
	_, err := Extract("https://bips.dev/42/", page("  BIP: 42\n", "<p>x</p>"))
	if err == nil {
		t.Fatal("Extract() error = nil")
	}
	for _, want := range []string{"title header is missing", `"authors" is missing`, `"status" is missing`, `"type" is missing`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}
