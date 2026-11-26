package document

import (
	"strings"
	"testing"
)

func validDocument() Document {
	return Document{
		Title: "BIP 9: Version bits with timeout and delay",
		Blocks: []Block{
			{Type: BlockHeading, Level: 2, Text: "Abstract"},
			{Type: BlockParagraph, Text: "This document specifies a proposed change."},
			{Type: BlockList, Ordered: true, Items: []string{"one", "two"}},
			{Type: BlockTable, Header: []string{"Key", "Type"}, Rows: [][]string{{"rules", "Array"}}},
			{Type: BlockCode, Text: "  BIP: 9\n  Layer: Consensus"},
			{Type: BlockQuote, Text: "quoted"},
		},
		Fields: map[string]any{"bip": 9, "status": "Deployed", "authors": []string{"A", "B"}, "draft": false},
	}
}

func TestValidateAcceptsValidDocument(t *testing.T) {
	if err := validDocument().Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
}

func TestValidateRejectsInvalidDocuments(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Document)
		wantErr string
	}{
		{"empty title", func(d *Document) { d.Title = "  " }, "title is empty"},
		{"long title", func(d *Document) { d.Title = strings.Repeat("x", MaxTitleLength+1) }, "title is longer"},
		{"no blocks", func(d *Document) { d.Blocks = nil }, "no content blocks"},
		{"heading level 0", func(d *Document) { d.Blocks[0].Level = 0 }, "heading level 0"},
		{"heading level 7", func(d *Document) { d.Blocks[0].Level = 7 }, "heading level 7"},
		{"empty paragraph", func(d *Document) { d.Blocks[1].Text = " \n" }, "text is empty"},
		{"empty list", func(d *Document) { d.Blocks[2].Items = nil }, "list has no items"},
		{"empty table", func(d *Document) { d.Blocks[3].Header, d.Blocks[3].Rows = nil, nil }, "table has no rows"},
		{"empty code", func(d *Document) { d.Blocks[4].Text = "\n\n" }, "code is empty"},
		{"unknown block type", func(d *Document) { d.Blocks[5].Type = "image" }, `unknown block type "image"`},
		{"empty field name", func(d *Document) { d.Fields[""] = "x" }, "field with empty name"},
		{"unsupported field type", func(d *Document) { d.Fields["ratio"] = 1.5 }, "unsupported type float64"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := validDocument()
			tt.mutate(&d)
			err := d.Validate()
			if err == nil {
				t.Fatal("Validate() error = nil, want an error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Validate() error = %q, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestValidateReportsAllProblems(t *testing.T) {
	d := Document{Title: "", Blocks: []Block{{Type: BlockParagraph}}}
	err := d.Validate()
	if err == nil {
		t.Fatal("Validate() error = nil")
	}
	for _, want := range []string{"title is empty", "block 0 (paragraph): text is empty"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q is missing %q", err, want)
		}
	}
}

func TestHashIsDeterministic(t *testing.T) {
	a, err := validDocument().Hash()
	if err != nil {
		t.Fatalf("Hash() error = %v", err)
	}
	// Build the same document with fields inserted in a different order.
	d := validDocument()
	d.Fields = map[string]any{"draft": false, "authors": []string{"A", "B"}, "status": "Deployed", "bip": 9}
	b, err := d.Hash()
	if err != nil {
		t.Fatalf("Hash() error = %v", err)
	}
	if a != b {
		t.Errorf("hash differs for identical content: %s vs %s", a, b)
	}
	if len(a) != 64 {
		t.Errorf("hash %q is not 64 hex characters", a)
	}
}

func TestHashTreatsNilAndEmptyFieldsTheSame(t *testing.T) {
	d := validDocument()
	d.Fields = nil
	withNil, _ := d.Hash()
	d.Fields = map[string]any{}
	withEmpty, _ := d.Hash()
	if withNil != withEmpty {
		t.Error("nil and empty Fields hash differently")
	}
}

// TestHashDetectsContentChanges covers change detection (T1-9): any change to
// the cleaned content must change the hash.
func TestHashDetectsContentChanges(t *testing.T) {
	base, _ := validDocument().Hash()
	changes := map[string]func(*Document){
		"title":           func(d *Document) { d.Title += "!" },
		"paragraph text":  func(d *Document) { d.Blocks[1].Text = "Changed." },
		"heading level":   func(d *Document) { d.Blocks[0].Level = 3 },
		"list ordering":   func(d *Document) { d.Blocks[2].Items = []string{"two", "one"} },
		"table cell":      func(d *Document) { d.Blocks[3].Rows[0][1] = "String" },
		"code whitespace": func(d *Document) { d.Blocks[4].Text = "BIP: 9\nLayer: Consensus" },
		"block order":     func(d *Document) { d.Blocks[0], d.Blocks[1] = d.Blocks[1], d.Blocks[0] },
		"field value":     func(d *Document) { d.Fields["status"] = "Final" },
		"new field":       func(d *Document) { d.Fields["layer"] = "Consensus" },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			d := validDocument()
			change(&d)
			got, err := d.Hash()
			if err != nil {
				t.Fatalf("Hash() error = %v", err)
			}
			if got == base {
				t.Errorf("hash did not change after changing the %s", name)
			}
		})
	}
}
