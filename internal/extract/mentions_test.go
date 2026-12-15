package extract

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestMentionsFindNumberedProposals(t *testing.T) {
	ev := "Decisions\nFOCIL (EIP-7805) moved to SFI. eip7805 again, and ERC #20 is unrelated. EIP 7732 was discussed.\n" +
		"BIPs 9 and 8 are not prefixed numbers; EIP-0042a is not a mention.\nAlso see EIP-7805."
	c := Chunk{Site: "forkcast", Title: "ACDC #166", Provenance: "editorial_ai", Evidence: ev, DocKey: "forkcast:acdc/166"}
	got := Mentions(c)
	want := []struct {
		key, evidence string
		n             int
	}{
		{"EIP-7805", "FOCIL (EIP-7805) moved to SFI.", 3},
		{"ERC-20", "eip7805 again, and ERC #20 is unrelated.", 1},
		{"EIP-7732", "EIP 7732 was discussed.", 1},
	}
	if len(got) != len(want) {
		t.Fatalf("mentions %+v", got)
	}
	for i, w := range want {
		e := got[i]
		if e.Type != Discusses || e.Source.Key != c.DocKey || e.Target.Key != w.key || e.Evidence != w.evidence || e.Mentions != w.n ||
			e.Method != MethodMention || e.QuotedOnly || e.SourceKind != "editorial_ai" || ev[e.EvStart:e.EvEnd] != e.Evidence {
			t.Errorf("mention %d: %+v, want %+v", i, e, w)
		}
	}
	// A mention edge validates like a model edge: its evidence is chunk text.
	if _, _, ok := findEvidence(ev, got[0].Evidence); !ok {
		t.Error("mention evidence not found in the chunk")
	}
	// Specification text: citations are typed by the model, never as mentions.
	if m := Mentions(Chunk{Site: "bips", Evidence: "This builds on BIP 340.", DocKey: "BIP-341"}); m != nil {
		t.Errorf("spec mentions %+v", m)
	}
}

func TestMentionsKeepQuoteAttribution(t *testing.T) {
	ev := "Quote from: alice on May 1, 2024\nBIP 119 is better. BIP 118 too.\nI disagree about BIP 118. Fine."
	q := strings.Index(ev, "\nI disagree")
	c := Chunk{Site: "bitcointalk", Title: "Covenants", Provenance: "forum_post", Evidence: ev, DocKey: "bitcointalk:5", QuoteRanges: [][2]int{{0, q}}}
	got := Mentions(c)
	if len(got) != 2 {
		t.Fatalf("mentions %+v", got)
	}
	quoted, own := got[0], got[1]
	if quoted.Target.Key != "BIP-119" || !quoted.QuotedOnly || quoted.SourceKind != "forum_quote" || quoted.Evidence != "BIP 119 is better." {
		t.Errorf("quoted-only mention %+v", quoted)
	}
	// Mentioned in the quotation first and in the poster's own text later:
	// not quoted only, evidence from the poster's own words.
	if own.Target.Key != "BIP-118" || own.QuotedOnly || own.SourceKind != "forum_post" || own.Evidence != "I disagree about BIP 118." || own.Mentions != 2 {
		t.Errorf("own-text mention %+v", own)
	}
	if quoteCoverage(ev, own.EvStart, own.EvEnd, c.QuoteRanges) != quoteNone || quoteCoverage(ev, quoted.EvStart, quoted.EvEnd, c.QuoteRanges) != quoteAll {
		t.Error("evidence crosses a quotation boundary")
	}
}

func TestMentionEvidenceIsBounded(t *testing.T) {
	long := strings.Repeat("word ", 100) + "EIP-4844 " + strings.Repeat("more ", 100)
	c := Chunk{Site: "forkcast", Provenance: "transcript_machine", Evidence: long, DocKey: "forkcast:acde/1"}
	got := Mentions(c)
	if len(got) != 1 || len(got[0].Evidence) > maxMentionEvidence || !strings.Contains(got[0].Evidence, "EIP-4844") ||
		strings.HasPrefix(got[0].Evidence, " ") || long[got[0].EvStart:got[0].EvEnd] != got[0].Evidence {
		t.Errorf("bounded evidence %q", got[0].Evidence)
	}
}

func TestCombinePrefersDeterministicEdges(t *testing.T) {
	det := []Edge{{Type: Discusses, Source: Node{Key: "d"}, Target: Node{Key: "EIP-1"}, Method: MethodMention}}
	model := []Edge{
		{Type: Discusses, Source: Node{Key: "d"}, Target: Node{Key: "EIP-1"}, Method: MethodModel},
		{Type: Targets, Source: Node{Key: "EIP-1"}, Target: Node{Key: "ethereum:x"}, Stage: "scheduled", Method: MethodModel},
	}
	got := Combine(det, model)
	if len(got) != 2 || got[0].Method != MethodMention || got[1].Type != Targets {
		t.Errorf("combined %+v", got)
	}
}

func TestIdentityFoldsDiacritics(t *testing.T) {
	a, _ := normalize("Upgrade", "Hegotá", "forkcast")
	b, _ := normalize("Upgrade", "hegota", "forkcast")
	if a.Key != "ethereum:hegota" || a.Key != b.Key || a.Name != "Hegotá" {
		t.Errorf("upgrade keys %+v %+v", a, b)
	}
	if k := ContributorKey("forkcast-speaker", "Łukasz Rozmej (Nethermind)"); k != "forkcast-speaker:lukasz rozmej" {
		t.Errorf("contributor key %q", k)
	}
	if ContributorKey("bitcointalk", "Łukasz") == ContributorKey("forkcast-speaker", "Łukasz") {
		t.Error("contributors merged across namespaces")
	}
	// A single-word label keeps its affiliation: removing it would leave a
	// first name. Case alone still merges.
	for name, want := range map[string]string{
		"alex (ultra sound)": "alex (ultra sound)",
		"emma (reth)":        "emma (reth)",
		"Emma":               "emma",
		"emma":               "emma",
		"Alex Stokes (EF)":   "alex stokes",
		"(anon)":             "(anon)",
		// A surname initial is not a full name word (ER26, owner
		// decision 2026-12-08): the affiliation stays.
		"Karim T. (matkt)":           "karim t. (matkt)",
		"Karim T.":                   "karim t.",
		"Greg K (geth)":              "greg k (geth)",
		"J. Smith (EF)":              "j. smith (ef)",
		"Jeffrey C. Garzik (bitpay)": "jeffrey c. garzik",
	} {
		if got := ContributorName(name); got != want {
			t.Errorf("ContributorName(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestBuildMessagesMarksQuotationsAndStripsMarkersFromEvidence(t *testing.T) {
	ev := "Quote from: alice on May 1, 2024\nBIP 119 is better.\nI agree."
	q := strings.Index(ev, "\nI agree")
	c := Chunk{Site: "bitcointalk", Title: "T", Provenance: "forum_post", Evidence: ev, QuoteRanges: [][2]int{{0, q}}, DocKey: "bitcointalk:5"}
	user := BuildMessages(c)[1].Content
	if !strings.Contains(user, "<quoted_text>Quote from: alice on May 1, 2024\nBIP 119 is better.</quoted_text>\nI agree.") ||
		!strings.Contains(user, "This document: ForumThread") {
		t.Errorf("user message %q", user)
	}
	raw := `{"edges":[` + edge("DISCUSSES", "ForumThread", "this", "Proposal", "BIP 119", "", "", "", "<quoted_text>Quote from: alice on May 1, 2024 BIP 119 is better.</quoted_text>") + `]}`
	res, err := Validate(raw, c, c.DocKey)
	if err != nil || len(res.Edges) != 1 || !res.Edges[0].QuotedOnly || strings.Contains(res.Edges[0].Evidence, "quoted_text") {
		t.Errorf("validated %+v %v", res, err)
	}
	spec := BuildMessages(Chunk{Site: "bips", Title: "BIP 341", Evidence: "x", DocKey: "BIP-341"})[1].Content
	if !strings.Contains(spec, "This document: BIP 341 (a Proposal") {
		t.Errorf("spec message %q", spec)
	}
}

// Forkcast summaries glue a line's timestamp to its last word: such a token
// names no proposal, and no number is guessed.
func TestMentionsIgnoreNumbersJoinedToTimestamps(t *testing.T) {
	c := Chunk{Site: "forkcast", Title: "ACDT #102", Provenance: "editorial_ai", DocKey: "forkcast:acdt/102",
		Evidence: "Vet lookahead across forks for EIP-80451:12:44\nforced-exit split into separate future EIP00:18:25\nneeds paragraph in EIP1:17:50\nEIP-7688 at 0:41:07 and EIP-8045."}
	var got []string
	for _, e := range Mentions(c) {
		got = append(got, e.Target.Key)
	}
	if strings.Join(got, ",") != "EIP-7688,EIP-8045" {
		t.Errorf("mentions %v", got)
	}
	if f := MentionForms(c.Evidence); strings.Join(f, ",") != "EIP-7688,EIP-8045" {
		t.Errorf("forms %v", f)
	}
}

// Population of the corpus stopped on BitcoinTalk text where a no-break
// space (C2 A0) followed a mention: trimming bytes left a lone C2.
func TestMentionEvidenceNeverSplitsACharacter(t *testing.T) {
	for _, ev := range []string{
		"BIP 30\u00a0",
		"\u00a0BIP 30 is old\u00a0\u00a0",
		"See BIP 30\u2003and more",
		strings.Repeat("ä", 200) + " BIP 30 " + strings.Repeat("\u00a0x", 200),
	} {
		c := Chunk{Site: "bitcointalk", Title: "T", Provenance: "forum_post", Evidence: ev, DocKey: "bitcointalk:1"}
		for _, e := range Mentions(c) {
			if !utf8.ValidString(e.Evidence) || ev[e.EvStart:e.EvEnd] != e.Evidence || !strings.Contains(e.Evidence, "BIP 30") {
				t.Errorf("%q: evidence %q [%d:%d]", ev, e.Evidence, e.EvStart, e.EvEnd)
			}
		}
	}
}

// Five-digit tokens are malformed in this corpus (highest number EIP-8483):
// mistranscriptions name no proposal; zero-padded BIPs still do.
func TestFiveDigitNumbersAreNotProposals(t *testing.T) {
	c := Chunk{Site: "forkcast", Title: "ACDE #239", Provenance: "transcript_machine", DocKey: "forkcast:acde/239",
		Evidence: "feedback on both EIP18105, which is encrypted, and an alternative EIP47923. Also BIP 00111 and EIP-8483."}
	var got []string
	for _, e := range Mentions(c) {
		got = append(got, e.Target.Key)
	}
	if strings.Join(got, ",") != "BIP-111,EIP-8483" {
		t.Errorf("mentions %v", got)
	}
	if _, ok := ProposalKey("EIP 18105"); ok {
		t.Error("a five-digit number normalized")
	}
	if k, ok := ProposalKey("bip-00111"); !ok || k != "BIP-111" {
		t.Errorf("padded BIP %q %v", k, ok)
	}
}
