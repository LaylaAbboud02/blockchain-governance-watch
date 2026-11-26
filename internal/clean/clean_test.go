package clean

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
)

func loadFixture(t *testing.T, path string) *goquery.Document {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("opening fixture: %v", err)
	}
	defer func() { _ = f.Close() }()
	doc, err := goquery.NewDocumentFromReader(f)
	if err != nil {
		t.Fatalf("parsing fixture: %v", err)
	}
	return doc
}

func TestBlocksFromHandwrittenFixture(t *testing.T) {
	doc := loadFixture(t, "testdata/article.html")
	got := Blocks(doc.Find("body"))

	want := []document.Block{
		{Type: document.BlockHeading, Level: 1, Text: "Proposal Title"},
		{Type: document.BlockParagraph, Text: "First paragraph with bold, emphasis, a link and inline code."},
		{Type: document.BlockHeading, Level: 2, Text: "Specification"},
		{Type: document.BlockParagraph, Text: "Loose text directly inside a section."},
		{Type: document.BlockParagraph, Text: "Nested inline text after a line break."},
		{Type: document.BlockList, Items: []string{"First item", "Second item with nested one nested two"}},
		{Type: document.BlockList, Ordered: true, Items: []string{"Step one", "Step two"}},
		{
			Type:   document.BlockTable,
			Header: []string{"Key", "Required", "Type"},
			Rows:   [][]string{{"rules", "No", "Array of Strings"}, {"vbavailable", "No", "Object"}},
		},
		{Type: document.BlockTable, Rows: [][]string{{"a1", "b1"}, {"a2", "inner"}}},
		// The table whose only cell is empty produces no block.
		{Type: document.BlockCode, Text: "  BIP: 9\n  Layer: Consensus (soft fork)"},
		{Type: document.BlockQuote, Text: "Quoted text."},
		{Type: document.BlockHeading, Level: 3, Text: "Notes"},
		{Type: document.BlockParagraph, Text: "Last paragraph."},
	}
	for i := range max(len(got), len(want)) {
		var g, w any
		if i < len(got) {
			g = got[i]
		}
		if i < len(want) {
			w = want[i]
		}
		if !reflect.DeepEqual(g, w) {
			gotJSON, _ := json.Marshal(g)
			wantJSON, _ := json.Marshal(w)
			t.Errorf("block %d:\n got: %s\nwant: %s", i, gotJSON, wantJSON)
		}
	}
}

func TestBlocksDropsNoise(t *testing.T) {
	doc := loadFixture(t, "testdata/article.html")
	encoded, err := json.Marshal(Blocks(doc.Find("html")))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "SHOULD-NOT-APPEAR") {
		t.Errorf("noise leaked into blocks: %s", encoded)
	}
	if strings.Contains(string(encoded), "color: red") {
		t.Error("style content leaked into blocks")
	}
}

func TestBlocksDoesNotModifyInput(t *testing.T) {
	doc := loadFixture(t, "testdata/article.html")
	before, _ := doc.Html()
	Blocks(doc.Find("body"))
	after, _ := doc.Html()
	if before != after {
		t.Error("Blocks modified the input document")
	}
}

func TestBlocksProduceValidDocument(t *testing.T) {
	doc := loadFixture(t, "testdata/article.html")
	blocks := Blocks(doc.Find("body"))
	d := document.Document{Title: "Fixture", Blocks: blocks}
	if err := d.Validate(); err != nil {
		t.Errorf("cleaned blocks do not validate: %v", err)
	}
}

func TestIsAd(t *testing.T) {
	tests := map[string]bool{
		`<div class="ad">`:                true,
		`<div class="ads">`:               true,
		`<div class="ad-slot">`:           true,
		`<div id="ad_top">`:               true,
		`<div class="sidebar-ad">`:        true,
		`<div class="adsbygoogle">`:       true,
		`<div class="x Sponsored">`:       true,
		`<div class="add">`:               false,
		`<div class="header">`:            false,
		`<div class="loading">`:           false,
		`<div class="badge">`:             false,
		`<div class="prose-a:font-bold">`: false,
	}
	for markup, want := range tests {
		doc, err := goquery.NewDocumentFromReader(strings.NewReader(markup + "x</div>"))
		if err != nil {
			t.Fatal(err)
		}
		if got := isAd(0, doc.Find("div")); got != want {
			t.Errorf("isAd(%s) = %v, want %v", markup, got, want)
		}
	}
}

// TestBlocksFromAllRealBIPPages checks every saved bips.dev page cleans into a
// valid document with headings and code, and without script or style text.
func TestBlocksFromAllRealBIPPages(t *testing.T) {
	for _, name := range []string{"bip-0003", "bip-0009", "bip-0173"} {
		t.Run(name, func(t *testing.T) {
			doc := loadFixture(t, "../sites/bips/testdata/"+name+".html")
			blocks := Blocks(doc.Find("article"))
			counts := map[document.BlockType]int{}
			for _, b := range blocks {
				counts[b.Type]++
			}
			if counts[document.BlockHeading] == 0 || counts[document.BlockCode] == 0 {
				t.Errorf("block counts = %v, want headings and code", counts)
			}
			if err := (document.Document{Title: name, Blocks: blocks}).Validate(); err != nil {
				t.Errorf("cleaned page does not validate: %v", err)
			}
			encoded, _ := json.Marshal(blocks)
			for _, noise := range []string{"pagefind", "<script", "@media"} {
				if strings.Contains(string(encoded), noise) {
					t.Errorf("blocks contain %q", noise)
				}
			}
			t.Logf("%d blocks: %v", len(blocks), counts)
		})
	}
}

// TestBlocksFromRealBIPPage runs the generic cleaner on a saved bips.dev page
// (shared with the BIPs adapter tests) to check it handles real markup.
func TestBlocksFromRealBIPPage(t *testing.T) {
	doc := loadFixture(t, "../sites/bips/testdata/bip-0009.html")
	article := doc.Find("article")
	if article.Length() != 1 {
		t.Fatalf("fixture has %d <article> elements, want 1", article.Length())
	}
	blocks := Blocks(article)

	if len(blocks) == 0 || blocks[0].Type != document.BlockCode || !strings.Contains(blocks[0].Text, "BIP: 9") {
		t.Fatalf("first block = %+v, want the BIP preamble as code", blocks[0])
	}
	var tables []document.Block
	var headings []string
	for _, b := range blocks {
		switch b.Type {
		case document.BlockTable:
			tables = append(tables, b)
		case document.BlockHeading:
			headings = append(headings, b.Text)
		}
	}
	if len(tables) != 2 {
		t.Fatalf("tables = %d, want 2", len(tables))
	}
	wantHeader := []string{"Key", "Required", "Type", "Description"}
	if !reflect.DeepEqual(tables[0].Header, wantHeader) {
		t.Errorf("first table header = %q, want %q", tables[0].Header, wantHeader)
	}
	if len(tables[0].Rows) == 0 || tables[0].Rows[0][0] != "rules" {
		t.Errorf("first table rows = %q", tables[0].Rows)
	}
	if len(headings) == 0 || headings[0] != "Abstract" {
		t.Errorf("headings = %q, want first heading Abstract", headings)
	}
	if err := (document.Document{Title: "BIP 9", Blocks: blocks}).Validate(); err != nil {
		t.Errorf("cleaned BIP 9 does not validate: %v", err)
	}
}
