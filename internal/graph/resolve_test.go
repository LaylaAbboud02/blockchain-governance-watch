package graph

import (
	"strings"
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/extract"
)

func TestEntityResolutionIsConservative(t *testing.T) {
	o := NewObservations()
	o.Add("https://bips.dev/1/", extract.FromDocument("bips", "https://bips.dev/1/", "BIP 1", map[string]any{"bip": 1.0,
		"authors": []any{"Łukasz Rozmej", "Alex Stokes (EF)", "emma"}}, nil))
	o.Add("https://bips.dev/2/", extract.FromDocument("bips", "https://bips.dev/2/", "BIP 2", map[string]any{"bip": 2.0,
		"authors": []any{"Lukasz  Rozmej", "alex stokes", "Alex", "emma (reth)", "Emma"}}, nil))
	o.Add("https://forkcast.org/calls/acdc/1/", extract.FromDocument("forkcast", "u", "ACDC 1", map[string]any{"series": "acdc", "call_number": 1.0},
		[]document.Block{{Type: document.BlockParagraph, Text: "[00:00:01] Alex Stokes: hi"}}))
	call := extract.Chunk{Site: "forkcast", Evidence: "EIP-7805 and eip 07805 and ERC-7805 and BIP 7805.", DocKey: "forkcast:acdc/1"}
	o.Add("https://forkcast.org/calls/acdc/1/", extract.Mentions(call))
	o.AddMentionForms(call.Evidence)
	o.Add("u", []extract.Edge{
		{Type: extract.Discusses, Source: extract.Node{Type: "DeveloperCall", Key: "forkcast:acdc/1"}, Target: extract.Node{Type: "Upgrade", Key: "ethereum:hegota", Name: "Hegotá"}},
		{Type: extract.Discusses, Source: extract.Node{Type: "DeveloperCall", Key: "forkcast:acdc/1"}, Target: extract.Node{Type: "Upgrade", Key: "ethereum:hegota", Name: "Hegota"}},
		{Type: extract.Discusses, Source: extract.Node{Type: "DeveloperCall", Key: "forkcast:acdc/1"}, Target: extract.Node{Type: "Upgrade", Key: "ethereum:glamsterdam", Name: "Glamsterdam"}},
		{Type: extract.Discusses, Source: extract.Node{Type: "DeveloperCall", Key: "forkcast:acdc/1"}, Target: extract.Node{Type: "Upgrade", Key: "ethereum:amsterdam", Name: "Amsterdam"}},
	})
	cases := o.Cases()
	got := map[string]Case{}
	for _, c := range cases {
		got[c.Decision+" "+strings.Join(c.Keys, ",")] = c
	}
	for k, cat := range map[string]string{
		"merged bip-author:lukasz rozmej":                              "contributor-diacritics",
		"merged bip-author:alex stokes":                                "contributor-affiliation",
		"merged EIP-7805":                                              "proposal-number-format",
		"merged ethereum:hegota":                                       "upgrade-diacritics",
		"separate bip-author:alex,bip-author:alex stokes":              "contributor-first-name",
		"separate bip-author:alex stokes,forkcast-speaker:alex stokes": "contributor-cross-namespace",
		"separate EIP-7805,ERC-7805":                                   "proposal-scheme",
		"merged bip-author:emma":                                       "contributor-case-space",
		"separate bip-author:emma,bip-author:emma (reth)":              "contributor-affiliation-kept",
		"separate ethereum:amsterdam,ethereum:glamsterdam":             "upgrade-containment",
	} {
		if got[k].Category != cat {
			t.Errorf("%s: category %q, want %q (cases %+v)", k, got[k].Category, cat, cases)
		}
	}
	if c := got["merged EIP-7805"]; strings.Join(c.Names, "|") != "EIP-7805|eip 07805" {
		t.Errorf("spellings %v", c.Names)
	}
	sel := SelectReview(cases, 6, 3)
	sep := 0
	for _, c := range sel {
		if c.Decision == "separate" {
			sep++
		}
	}
	if len(sel) != 6 || sep < 3 || sel[0].ID != "ER01" {
		t.Errorf("selection %+v", sel)
	}
}
