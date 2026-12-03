package export

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
)

// fixture returns a saved, licensed BIP page (internal/sites/bips/testdata).
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "sites", "bips", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// content returns a hashed version from a document.
func content(t *testing.T, version int, d document.Document) Content {
	t.Helper()
	h, err := d.Hash()
	if err != nil {
		t.Fatal(err)
	}
	return Content{Version: version, Title: d.Title, ContentHash: h, Fields: d.Fields, Blocks: d.Blocks,
		CrawledAt: time.Date(2026, 12, 1, 0, 0, version, 0, time.UTC)}
}

func extract(t *testing.T, url string, body []byte) document.Document {
	t.Helper()
	d, err := bips.Extract(url, body)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestEncodingAnomalies(t *testing.T) {
	for text, want := range map[string]bool{
		"plain ASCII text": false,
		"Ünïcödé, “quotes” and — dashes, 日本語":   false,
		"Ã¢â‚¬Å“double-encoded quotesÃ¢â‚¬":     true,
		"â€œcp1252 mojibakeâ€":                  true,
		"Ã© Latin-1 decoded UTF-8":              true,
		"replacement � character":               true,
		"C1 control \u0093 from ISO-8859-1":     true,
		"Ãtienne, a capital A with tilde alone": false,
	} {
		c := Content{Title: "t", Blocks: []document.Block{{Type: document.BlockParagraph, Text: text}}}
		if got := HasEncodingAnomaly(c); got != want {
			t.Errorf("HasEncodingAnomaly(%q) = %v, want %v", text, got, want)
		}
	}
	// Every string of the content is checked: title, items, tables, fields.
	for _, c := range []Content{
		{Title: "Ã© title"},
		{Title: "t", Blocks: []document.Block{{Type: document.BlockList, Items: []string{"ok", "â€"}}}},
		{Title: "t", Blocks: []document.Block{{Type: document.BlockTable, Header: []string{"h"}, Rows: [][]string{{"�"}}}}},
		{Title: "t", Fields: map[string]any{"authors": []string{"A â€ B"}}},
	} {
		if !HasEncodingAnomaly(c) {
			t.Errorf("anomaly not found in %+v", c)
		}
	}
}

func TestMovedNotices(t *testing.T) {
	for title, want := range map[string]bool{
		"MOVED: A new coordinator is live":     true,
		"  moved: lower case":                  true,
		"Moved funds between wallets":          false,
		"Why the MOVED: prefix is not content": false,
	} {
		if got := IsMovedNotice(title); got != want {
			t.Errorf("IsMovedNotice(%q) = %v, want %v", title, got, want)
		}
	}
}

// TestFieldsKeepTheirHashedTypes: fields decoded from JSON get back the
// types the crawler hashed, so the recomputed hash matches; other types are
// refused, not converted.
func TestFieldsKeepTheirHashedTypes(t *testing.T) {
	orig := document.Document{Title: "T", Blocks: []document.Block{{Type: document.BlockParagraph, Text: "p"}},
		Fields: map[string]any{"bip": 9, "authors": []string{"A <a@example.org>"}, "final": true, "status": "Final", "none": []string{}}}
	raw, err := json.Marshal(orig.Fields)
	if err != nil {
		t.Fatal(err)
	}
	fields, err := decodeFields(raw)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := orig.Hash()
	got, _ := document.Document{Title: orig.Title, Blocks: orig.Blocks, Fields: fields}.Hash()
	if got != want {
		t.Errorf("hash after decoding = %s, want %s", got, want)
	}
	if err := (document.Document{Title: "T", Blocks: orig.Blocks, Fields: fields}).Validate(); err != nil {
		t.Errorf("decoded fields fail the schema: %v", err)
	}
	for _, bad := range []string{`{"x": 1.5}`, `{"x": [1, 2]}`, `{"x": {"y": "z"}}`} {
		if _, err := decodeFields([]byte(bad)); err == nil {
			t.Errorf("decodeFields(%s) accepted", bad)
		}
	}
}

// TestClassifyChanges uses saved BIP pages and the current Site A adapter.
func TestClassifyChanges(t *testing.T) {
	site := bips.Site()
	const url = "https://bips.dev/9/"
	body := fixture(t, "bip-0009.html")
	edited := []byte(strings.Replace(string(body), "<h2>Motivation", "<h2>Motivation and history", 1))
	current := extract(t, url, body)
	currentHash, _ := current.Hash()
	if h, _ := extract(t, url, edited).Hash(); h == currentHash {
		t.Fatal("the edit does not change the extracted content")
	}
	oldExtractor := current
	oldExtractor.Title += " (older extractor)"
	oldHash, _ := oldExtractor.Hash()

	for name, tt := range map[string]struct {
		prevHash       string
		prev, next     []byte
		kind           string
		source, extrac bool
	}{
		"source changed":                 {currentHash, body, edited, SourceChange, true, false},
		"extractor corrected":            {oldHash, body, body, ExtractorCorrection, false, true},
		"both":                           {oldHash, body, edited, SourceAndExtractor, true, true},
		"neither: adapter changed since": {currentHash, body, body, Undetermined, false, false},
		"unreadable raw page":            {currentHash, []byte("<html><body>not a BIP</body></html>"), body, Undetermined, false, false},
	} {
		c := classifyBodies(site, url, tt.prevHash, tt.prev, tt.next)
		if c.Kind != tt.kind || c.SourceChanged != tt.source || c.ExtractorChanged != tt.extrac {
			t.Errorf("%s: %+v, want %s (source %v, extractor %v)", name, c, tt.kind, tt.source, tt.extrac)
		}
	}
}

// TestChooseAppliesTheRules: exclusions with reasons, multi-version
// documents first, then ascending IDs, up to the per-site count.
func TestChooseAppliesTheRules(t *testing.T) {
	site := bips.Site()
	good := func(id int64, versions int) candidate {
		c := candidate{ID: id, URL: "https://bips.dev/" + string(rune('a'+id)) + "/"}
		for v := 1; v <= versions; v++ {
			c.Versions = append(c.Versions, storedVersion{Content: content(t, v, document.Document{
				Title: "BIP", Blocks: []document.Block{{Type: document.BlockParagraph, Text: strings.Repeat("v", v)}}})})
		}
		return c
	}
	with := func(c candidate, f func(*candidate)) candidate { f(&c); return c }
	all := []candidate{
		good(9, 1), good(3, 1),
		good(7, 2),
		with(good(1, 1), func(c *candidate) { c.Removed = true }),
		with(good(2, 1), func(c *candidate) { c.Versions[0].Title = "MOVED: elsewhere" }),
		with(good(4, 1), func(c *candidate) { c.Versions[0].Title = "Ã© broken" }),
		with(good(5, 1), func(c *candidate) { c.Versions[0].Blocks = nil }),
		with(good(6, 1), func(c *candidate) { c.URL = "https://example.org/6/" }),
		// Only an older version is invalid: still excluded, since every
		// version is exported.
		with(good(10, 2), func(c *candidate) { c.Versions[0].Blocks = nil }),
		good(8, 1),
	}
	selected, excluded, eligible := choose(site, all, 3)
	var ids []int64
	for _, c := range selected {
		ids = append(ids, c.ID)
	}
	if eligible != 4 || len(ids) != 3 || ids[0] != 7 || ids[1] != 3 || ids[2] != 8 {
		t.Errorf("selected %v of %d eligible, want [7 3 8] of 4", ids, eligible)
	}
	reasons := map[int64]string{}
	for _, e := range excluded {
		reasons[e.ID] = e.Reason
	}
	want := map[int64]string{1: ExcludedRemoved, 2: ExcludedMovedNotice, 4: ExcludedEncoding, 5: ExcludedInvalid, 6: ExcludedOutsideSite, 10: ExcludedInvalid}
	for id, r := range want {
		if reasons[id] != r {
			t.Errorf("document %d excluded as %q, want %q", id, reasons[id], r)
		}
	}
	if len(excluded) != len(want) {
		t.Errorf("%d exclusions, want %d", len(excluded), len(want))
	}
}

func TestHistoryIntegrity(t *testing.T) {
	v := func(n int, text string) storedVersion {
		return storedVersion{Content: content(t, n, document.Document{Title: "T", Blocks: []document.Block{{Type: document.BlockParagraph, Text: text}}})}
	}
	if err := checkHistory(1, []storedVersion{v(1, "a"), v(2, "b")}); err != nil {
		t.Errorf("valid history: %v", err)
	}
	tampered := v(1, "a")
	tampered.Title = "changed after hashing"
	for name, h := range map[string][]storedVersion{
		"gap":          {v(1, "a"), v(3, "b")},
		"same content": {v(1, "a"), v(2, "a")},
		"hash":         {tampered},
	} {
		if err := checkHistory(1, h); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := checkHistory(1, []storedVersion{tampered}); !errors.Is(err, ErrHashMismatch) {
		t.Errorf("tampered content: %v, want ErrHashMismatch", err)
	}
}

// sampleExport builds a small valid export in memory: one site, two
// documents, one of them with a source-changed second version.
func sampleExport(t *testing.T) *Export {
	t.Helper()
	site := bips.Site()
	mk := func(id int64, url string, versions ...document.Document) Document {
		var cs []Content
		for i, d := range versions {
			cs = append(cs, content(t, i+1, d))
		}
		d := Document{ID: id, Site: site.Name, URL: url, Content: cs[len(cs)-1], Links: []Link{}}
		for i, c := range cs {
			v := Version{Version: c.Version, ContentHash: c.ContentHash, CrawledAt: c.CrawledAt}
			if i > 0 {
				v.Change = &Change{Kind: SourceChange, SourceChanged: true}
			}
			d.Versions = append(d.Versions, v)
		}
		d.OlderVersions = cs[:len(cs)-1]
		return d
	}
	nine := extract(t, "https://bips.dev/9/", fixture(t, "bip-0009.html"))
	edited := nine
	edited.Blocks = append([]document.Block{{Type: document.BlockParagraph, Text: "Edited at the source."}}, nine.Blocks...)
	three := extract(t, "https://bips.dev/3/", fixture(t, "bip-0003.html"))
	file := SiteFile{Format: Format, Site: site.Name, Origin: "https://bips.dev",
		Documents: []Document{mk(3, "https://bips.dev/3/", three), mk(9, "https://bips.dev/9/", nine, edited)}}
	e := &Export{Manifest: newManifest(Options{PerSite: 2, Now: func() time.Time { return time.Unix(0, 0) }}, 7), Files: []SiteFile{file}}
	e.Manifest.Sites = []SiteSummary{summarize(site, file, 2, 2, nil)}
	if err := e.Manifest.total(e.Files); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestWriteAndVerify(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "export")
	if err := Write(dir, sampleExport(t)); err != nil {
		t.Fatal(err)
	}
	rep, err := Verify(dir)
	if err != nil {
		t.Fatalf("Verify() = %v", err)
	}
	if rep.Documents != 2 || rep.Versions != 3 || rep.Sites["bips"] != 2 || rep.Changes[SourceChange] != 1 {
		t.Errorf("report %+v", rep)
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("directory mode %v, want 0700", info.Mode().Perm())
	}
	for _, name := range []string{ManifestFile, "bips.json"} {
		if info, err := os.Stat(filepath.Join(dir, name)); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v, %v; want 0600", name, info.Mode().Perm(), err)
		}
	}
	if err := Write(dir, sampleExport(t)); err == nil {
		t.Error("Write() into a non-empty directory succeeded")
	}
}

func TestWriteRefusesAGitRepository(t *testing.T) {
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Write(filepath.Join(repo, "data", "export"), sampleExport(t)); err == nil || !strings.Contains(err.Error(), "Git repository") {
		t.Errorf("Write() inside a repository = %v, want a refusal", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "data")); !os.IsNotExist(err) {
		t.Error("something was created inside the repository")
	}
}

// TestVerifyDetectsTampering: a changed byte fails the manifest hash; a
// changed text with a recomputed file hash fails the content hash; a wrong
// count, a removed source change and an excluded document fail too.
func TestVerifyDetectsTampering(t *testing.T) {
	cases := map[string]func(t *testing.T, dir string){
		"file byte": func(t *testing.T, dir string) {
			p := filepath.Join(dir, "bips.json")
			b, _ := os.ReadFile(p)
			b[len(b)/2] ^= 1
			_ = os.WriteFile(p, b, 0o600)
		},
		"content edited, file hash updated": func(t *testing.T, dir string) {
			rewrite(t, dir, func(f *SiteFile) { f.Documents[0].Blocks[0].Text += " edited" })
		},
		"count": func(t *testing.T, dir string) {
			rewrite(t, dir, func(f *SiteFile) { f.Documents = f.Documents[:1] })
		},
		"no source change": func(t *testing.T, dir string) {
			rewrite(t, dir, func(f *SiteFile) { f.Documents[1].Versions[1].Change.Kind = ExtractorCorrection })
		},
		"older version invalid, hashes updated": func(t *testing.T, dir string) {
			rewrite(t, dir, func(f *SiteFile) {
				d := &f.Documents[1]
				old := &d.OlderVersions[0]
				old.Blocks = []document.Block{{Type: document.BlockParagraph, Text: " "}}
				h, _ := document.Document{Title: old.Title, Blocks: old.Blocks, Fields: old.Fields}.Hash()
				old.ContentHash, d.Versions[0].ContentHash = h, h
			})
		},
		"moved notice": func(t *testing.T, dir string) {
			rewrite(t, dir, func(f *SiteFile) {
				d := &f.Documents[0]
				d.Title = "MOVED: " + d.Title
				h, _ := document.Document{Title: d.Title, Blocks: d.Blocks, Fields: d.Fields}.Hash()
				d.ContentHash, d.Versions[0].ContentHash = h, h
			})
		},
	}
	for name, tamper := range cases {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "export")
			if err := Write(dir, sampleExport(t)); err != nil {
				t.Fatal(err)
			}
			tamper(t, dir)
			if _, err := Verify(dir); err == nil {
				t.Error("Verify() accepted a tampered export")
			}
		})
	}
}

// rewrite changes a site file and updates its hash and size in the
// manifest, as a careless editor would.
func rewrite(t *testing.T, dir string, change func(*SiteFile)) {
	t.Helper()
	var f SiteFile
	raw, _ := os.ReadFile(filepath.Join(dir, "bips.json"))
	if err := decodeSiteFile(raw, &f); err != nil {
		t.Fatal(err)
	}
	change(&f)
	sum, n, err := writeJSON(filepath.Join(dir, "bips.json"), f)
	if err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if err := readJSON(filepath.Join(dir, ManifestFile), &m); err != nil {
		t.Fatal(err)
	}
	m.Sites[0].SHA256, m.Sites[0].Bytes = sum, n
	if _, _, err := writeJSON(filepath.Join(dir, ManifestFile), m); err != nil {
		t.Fatal(err)
	}
}

func TestOnlyRealSitesAreTargets(t *testing.T) {
	local := bips.Site()
	local.Name, local.Host, local.Local = "bips-local", "fixture-server:8080", true
	local.Scheme = "http"
	r, err := sites.NewRegistry(bips.Site(), local)
	if err != nil {
		t.Fatal(err)
	}
	got, err := targetSites(Options{Registry: r})
	if err != nil || len(got) != 1 || got[0].Name != bips.Name {
		t.Errorf("default targets %v, %v; want only bips", got, err)
	}
	if _, err := targetSites(Options{Registry: r, Sites: []string{"bips-local"}}); err == nil {
		t.Error("a local site was accepted")
	}
	if _, err := targetSites(Options{Registry: r, Sites: []string{"bips", "bips"}}); err == nil {
		t.Error("a duplicated site was accepted")
	}
}
