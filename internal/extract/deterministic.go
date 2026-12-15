package extract

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
)

// ContributorKey is a namespaced contributor key (bip-author, bitcointalk or
// forkcast-speaker): case-folded, diacritics transliterated, whitespace
// collapsed, and a parenthetical affiliation removed only when at least two
// full name words (not initials) remain. Names are never merged across namespaces (D-96) and
// never by first name alone.
func ContributorKey(namespace, name string) string {
	return namespace + ":" + ContributorName(name)
}

// ContributorName is the normalized name part of a contributor key. A
// parenthetical suffix ("Łukasz Rozmej (Nethermind)") is removed only when
// the name before it has two or more words; a single-word label keeps it
// ("alex (ultra sound)" stays apart from "alex"), because removing it would
// leave a first name, which is not an identity (owner decision, M2 Batch B).
// Case differences alone still merge ("Emma" and "emma"). An initial
// ("t.", "k") is not a full name word: "Karim T. (matkt)" keeps its
// affiliation, because "Karim T." alone does not show that the labels name
// the same person (ER26, owner decision 2026-12-08).
func ContributorName(name string) string {
	if i := strings.IndexByte(name, '('); i > 0 {
		if base := normName(name[:i]); fullNameWords(base) >= 2 {
			return base
		}
	}
	return normName(name)
}

// fullNameWords counts the words of a normalized name that are not an
// initial (one letter, with or without a period).
func fullNameWords(name string) int {
	n := 0
	for _, w := range strings.Fields(name) {
		if len([]rune(strings.TrimSuffix(w, "."))) > 1 {
			n++
		}
	}
	return n
}

func normName(s string) string { return strings.Join(strings.Fields(strings.ToLower(Fold(s))), " ") }

var (
	postHeading = regexp.MustCompile(`^Post (\d+) by (.+?), [A-Z][a-z]+ \d{1,2}, \d{4}`)
	speakerTurn = regexp.MustCompile(`^\[\d{1,2}:\d{2}:\d{2}\] ([^:\n]{1,80}): `)
)

// FromDocument extracts the relationships the stored structure states,
// without a model: BIP authors, requires, replaces and proposed
// replacements; Forkcast speakers; BitcoinTalk posters and the thread
// starter. Evidence is the field path or the stored block.
func FromDocument(site, url, title string, fields map[string]any, blocks []document.Block) []Edge {
	doc := DocumentKey(site, url, fields)
	var out []Edge
	seen := map[string]bool{}
	add := func(e Edge) {
		e.SourceKind, e.Method = "structured_metadata", MethodStructured
		if k := e.CanonicalKey(); !seen[k] {
			seen[k] = true
			out = append(out, e)
		}
	}
	list := func(name string) []string {
		var vals []string
		switch v := fields[name].(type) {
		case []any:
			for _, x := range v {
				vals = append(vals, num(x))
			}
		case nil:
		default:
			vals = append(vals, num(v))
		}
		return vals
	}
	switch site {
	case "bips", "bips-fixtures", "bench-fixtures": // bench-fixtures: the changed-page demonstration's Site A copy (D-105)
		self := Node{Type: "Proposal", Key: doc, Name: strings.Replace(doc, "-", " ", 1)}
		for i, a := range list("authors") {
			add(Edge{Type: Authored, Source: Node{Type: "Contributor", Key: ContributorKey("bip-author", a), Name: a},
				Target: self, Field: fmt.Sprintf("authors[%d]", i), Evidence: a, EvStart: -1, EvEnd: -1})
		}
		proposal := func(n string) (Node, bool) {
			k, ok := ProposalKey("BIP " + n)
			return Node{Type: "Proposal", Key: k, Name: "BIP " + n}, ok
		}
		for i, r := range list("requires") {
			if n, ok := proposal(r); ok {
				add(Edge{Type: DependsOn, Source: self, Target: n, Field: fmt.Sprintf("requires[%d]", i), Evidence: r, EvStart: -1, EvEnd: -1})
			}
		}
		for i, r := range list("replaces") {
			if n, ok := proposal(r); ok {
				add(Edge{Type: Supersedes, State: "confirmed", Source: self, Target: n, Field: fmt.Sprintf("replaces[%d]", i), Evidence: r, EvStart: -1, EvEnd: -1})
			}
		}
		for i, r := range list("proposed_replacement") {
			if n, ok := proposal(r); ok {
				add(Edge{Type: Supersedes, State: "proposed", Source: n, Target: self, Field: fmt.Sprintf("proposed_replacement[%d]", i), Evidence: r, EvStart: -1, EvEnd: -1})
			}
		}
	case "forkcast":
		call := Node{Type: "DeveloperCall", Key: doc, Name: title}
		for i, b := range blocks {
			if b.Type != document.BlockParagraph {
				continue
			}
			if m := speakerTurn.FindStringSubmatch(b.Text); m != nil {
				add(Edge{Type: ParticipatedIn, Role: "speaker", Source: Node{Type: "Contributor", Key: ContributorKey("forkcast-speaker", m[1]), Name: m[1]},
					Target: call, Field: fmt.Sprintf("blocks[%d]", i), Evidence: strings.TrimSuffix(m[0], " "), EvStart: -1, EvEnd: -1})
			}
		}
	case "bitcointalk":
		thread := Node{Type: "ForumThread", Key: doc, Name: title}
		for i, b := range blocks {
			if b.Type != document.BlockHeading {
				continue
			}
			if m := postHeading.FindStringSubmatch(b.Text); m != nil {
				role := "poster"
				if m[1] == "1" {
					role = "thread_starter"
				}
				add(Edge{Type: ParticipatedIn, Role: role, Source: Node{Type: "Contributor", Key: ContributorKey("bitcointalk", m[2]), Name: m[2]},
					Target: thread, Field: fmt.Sprintf("blocks[%d]", i), Evidence: b.Text, EvStart: -1, EvEnd: -1})
			}
		}
	}
	return out
}
