package chunk

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
)

func h(level int, text string) document.Block {
	return document.Block{Type: document.BlockHeading, Level: level, Text: text}
}
func para(text string) document.Block {
	return document.Block{Type: document.BlockParagraph, Text: text}
}

// sentences returns n distinct sentences of about 12 tokens each.
func sentences(prefix string, n int) string {
	var b strings.Builder
	for i := range n {
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "%s sentence %d explains one detail of the soft fork deployment rules.", prefix, i)
	}
	return b.String()
}

func mustVerify(t *testing.T, d Doc, chunks []Chunk) {
	t.Helper()
	for _, c := range chunks {
		if err := Verify(d, c); err != nil {
			t.Fatalf("chunk %d: %v", c.Ord, err)
		}
	}
}

func content(chunks []Chunk) []Chunk {
	var out []Chunk
	for _, c := range chunks {
		if c.Kind == "content" {
			out = append(out, c)
		}
	}
	return out
}

func bip() Doc {
	return Doc{Site: "bips", URL: "https://bips.dev/341/", Title: "BIP 341: Taproot",
		Fields: map[string]any{"bip": float64(341), "status": "Final", "authors": []any{"Pieter Wuille", "Jonas Nick"},
			"requires": []any{"340"}, "discussion": []any{"contact: someone@example.org"}, "license_code": "ignored"},
		Blocks: []document.Block{
			h(2, "Abstract"), para("Taproot improves privacy."),
			h(2, "Copyright"), para("BSD-2-Clause."),
			h(2, "Specification"), para(sentences("Spec", 80)),
			h(3, "Script validation"), para("Validation rules follow."),
		}}
}

func TestMetadataChunkIsFaithful(t *testing.T) {
	d := bip()
	chunks := Split(d, ConfigA)
	mustVerify(t, d, chunks)
	m := chunks[0]
	if m.Kind != "metadata" || m.Provenance != "structured_metadata" || !reflect.DeepEqual(m.HeadingPath, []string{"Metadata"}) {
		t.Fatalf("metadata chunk %+v", m)
	}
	want := "title: BIP 341: Taproot\nbip: 341\nstatus: Final\nauthors: Pieter Wuille, Jonas Nick\nrequires: 340\ndiscussion: contact: someone@example.org"
	if m.Evidence != want {
		t.Errorf("metadata evidence\n%q\nwant\n%q", m.Evidence, want)
	}
	var paths []string
	for _, sp := range m.Spans {
		paths = append(paths, sp.Field)
	}
	if !slices.Contains(paths, "requires[0]") || !slices.Contains(paths, "authors[1]") || slices.Contains(paths, "license_code") {
		t.Errorf("field paths %v", paths)
	}
	// The e-mail address stays in the stored evidence but never in model input.
	if strings.Contains(m.Embedding, "someone@example.org") || !strings.Contains(m.Embedding, "[email]") {
		t.Errorf("embedding not redacted: %q", m.Embedding)
	}
}

func TestSectionsPackAndSplit(t *testing.T) {
	d := bip()
	chunks := content(Split(d, ConfigA))
	mustVerify(t, d, chunks)
	// Small sibling sections share a chunk, with both headings in the evidence.
	if !strings.HasPrefix(chunks[0].Evidence, "Abstract\nTaproot improves privacy.\nCopyright\nBSD-2-Clause.") {
		t.Errorf("first chunk %q", chunks[0].Evidence)
	}
	// The long specification paragraph is split at sentences, each piece in its section.
	var spec []Chunk
	for _, c := range chunks {
		if slices.Contains(c.Flags, FlagSplitUnit) {
			spec = append(spec, c)
			if !reflect.DeepEqual(c.HeadingPath, []string{"Specification"}) {
				t.Errorf("split piece heading path %v", c.HeadingPath)
			}
			if c.Tokens > ConfigA.Max+60 {
				t.Errorf("piece of %d tokens", c.Tokens)
			}
		}
	}
	if len(spec) < 2 {
		t.Fatalf("specification not split: %d pieces", len(spec))
	}
	// Overlap: the next piece starts with the last sentence(s) of the previous one.
	// Overlap: the previous piece's tail, from the next piece's first
	// sentence on, is exactly how the next piece begins (sentence-aligned).
	prev, next := spec[0].Evidence, spec[1].Evidence
	first := next[:strings.Index(next, ".")+1]
	i := strings.LastIndex(prev, first)
	if i < 0 || !strings.HasPrefix(next, prev[i:]) || prev[i:] == prev {
		t.Errorf("no sentence-aligned overlap between pieces:\n...%q\n%q...", prev[len(prev)-80:], next[:80])
	}
	// The subsection stays with its parent context.
	end := chunks[len(chunks)-1]
	if !strings.Contains(end.Evidence, "Script validation") || end.Context != "BIP 341: Taproot > Specification" && end.Context != "BIP 341: Taproot > Specification > Script validation" {
		t.Errorf("last chunk %q context %q", end.Evidence, end.Context)
	}
	if !reflect.DeepEqual(Split(d, ConfigA), Split(d, ConfigA)) {
		t.Error("chunking is not deterministic")
	}
	if len(content(Split(d, ConfigB))) >= len(chunks) {
		t.Error("config B should produce fewer, larger chunks")
	}
}

func TestTablesSplitOnlyBetweenRowsWithTheHeader(t *testing.T) {
	var rows [][]string
	for i := range 120 {
		rows = append(rows, []string{fmt.Sprintf("deployment-%d", i), fmt.Sprintf("bit %d", i%29), "timeout 2027-01-01 with activation height"})
	}
	d := Doc{Site: "bips", Title: "BIP 9", Blocks: []document.Block{h(2, "Deployments"),
		{Type: document.BlockTable, Header: []string{"Name", "Bit", "Timeout"}, Rows: rows}}}
	chunks := content(Split(d, ConfigA))
	mustVerify(t, d, chunks)
	if len(chunks) < 3 {
		t.Fatalf("%d chunks", len(chunks))
	}
	seen := 0
	for i, c := range chunks {
		if !strings.Contains(c.Evidence, "Name | Bit | Timeout") {
			t.Errorf("chunk %d lacks the header", i)
		}
		if i > 0 && !slices.Contains(c.Flags, FlagHeaderRepeated) {
			t.Errorf("chunk %d not flagged header_repeated", i)
		}
		for _, sp := range c.Spans {
			if sp.Part == "row" {
				if sp.Index != seen || sp.Start != 0 || sp.End != len(strings.Join(rows[sp.Index], " | ")) {
					t.Fatalf("row span %+v (want row %d, whole)", sp, seen)
				}
				seen++
			}
		}
	}
	if seen != len(rows) {
		t.Errorf("%d rows in chunks, want %d", seen, len(rows))
	}
}

func TestCodeIsAtomicUntilTheModelLimit(t *testing.T) {
	line := "OP_DUP OP_HASH160 <pubkeyhash> OP_EQUALVERIFY OP_CHECKSIG // standard pay-to-pubkey-hash"
	mid := strings.Repeat(line+"\n", 60)    // above Max, below HardMax
	huge := strings.Repeat(line+"\n", 1200) // above HardMax
	d := Doc{Site: "bips", Title: "Scripts", Blocks: []document.Block{h(2, "Mid"), {Type: document.BlockCode, Text: mid},
		h(2, "Huge"), {Type: document.BlockCode, Text: huge}}}
	chunks := content(Split(d, ConfigA))
	mustVerify(t, d, chunks)
	var atomic, pieces int
	for _, c := range chunks {
		if slices.Contains(c.Flags, FlagOversizedAtomic) {
			atomic++
		}
		if slices.Contains(c.HeadingPath, "Huge") && slices.Contains(c.Flags, FlagSplitUnit) {
			pieces++
			if slices.Contains(c.Flags, FlagForcedSplit) {
				t.Error("code split at lines must not be flagged forced")
			}
		}
	}
	if atomic != 1 || pieces < 10 {
		t.Errorf("atomic %d, huge pieces %d", atomic, pieces)
	}
}

func TestWordFallbackIsFlagged(t *testing.T) {
	long := strings.Repeat("unpunctuated words without any sentence end ", 200)
	d := Doc{Site: "bips", Title: "T", Blocks: []document.Block{para(long)}}
	chunks := content(Split(d, ConfigA))
	mustVerify(t, d, chunks)
	if len(chunks) < 2 || !slices.Contains(chunks[0].Flags, FlagForcedSplit) {
		t.Errorf("%d chunks, flags %v", len(chunks), chunks[0].Flags)
	}
}

func forkcast() Doc {
	turn := "[00:08:45] Parithosh Jayanthi: " + sentences("Devnet", 70)
	return Doc{Site: "forkcast", Title: "ACDC #166", Fields: map[string]any{"call_number": float64(166), "series_name": "AllCoreDevs - Consensus"},
		Blocks: []document.Block{
			h(2, "Summary (AI-generated by Forkcast)"),
			h(3, "Decisions"), {Type: document.BlockList, Items: []string{"FOCIL moved to SFI for Glamsterdam00:27:56"}},
			h(2, "Transcript"),
			para("[00:07:52] stokes: Okay, everyone."), para(turn), para("[00:12:01] stokes: Thanks."),
		}}
}

func TestForkcastKeepsEditorialAndTranscriptApart(t *testing.T) {
	d := forkcast()
	chunks := content(Split(d, ConfigA))
	mustVerify(t, d, chunks)
	for _, c := range chunks {
		editorial := strings.Contains(c.Evidence, "FOCIL")
		transcript := strings.Contains(c.Evidence, "stokes")
		if editorial && transcript {
			t.Fatal("a chunk mixes the AI summary and the transcript")
		}
		if editorial && c.Provenance != "editorial_ai" || transcript && c.Provenance != "transcript_machine" {
			t.Errorf("provenance %s for %q", c.Provenance, c.Evidence[:30])
		}
	}
	sum := chunks[0]
	// The glued timestamp is cleaned in the embedding text only.
	if !strings.Contains(sum.Evidence, "Glamsterdam00:27:56") || !strings.Contains(sum.Embedding, "Glamsterdam (00:27:56)") {
		t.Errorf("timestamp cleanup: evidence %q embedding %q", sum.Evidence, sum.Embedding)
	}
	// The long turn is split; continuation pieces repeat the speaker in the
	// embedding text but never in the evidence.
	var cont []Chunk
	for _, c := range chunks {
		if slices.Contains(c.Flags, FlagPrefixRepeated) {
			cont = append(cont, c)
		}
	}
	if len(cont) == 0 {
		t.Fatal("no continuation piece")
	}
	for _, c := range cont {
		if !strings.Contains(c.Embedding, "[00:08:45] Parithosh Jayanthi (continued): ") || strings.Contains(c.Evidence, "(continued)") {
			t.Errorf("continuation: evidence %q embedding %q", c.Evidence[:40], c.Embedding[:80])
		}
	}
}

func TestBitcoinTalkPostsAndQuotes(t *testing.T) {
	d := Doc{Site: "bitcointalk", Title: "ECC calculator", Fields: map[string]any{"topic_id": float64(5202064), "thread_complete": false},
		Blocks: []document.Block{
			h(2, "Post 1 by MixMAx123, November 16, 2019"), para("Here is my calculator."),
			h(2, "Post 2 by bytcoin, February 15, 2020"), para("Quote from: MixMAx123 on November 16, 2019"),
			{Type: document.BlockQuote, Text: "Here is my calculator."}, para("I used it."),
			h(2, "Post 3 by charlie, February 16, 2020"), para("Quote"), {Type: document.BlockQuote, Text: "I used it."},
		}}
	chunks := Split(d, ConfigB)
	mustVerify(t, d, chunks)
	if !strings.Contains(chunks[0].Evidence, "thread_complete: false") {
		t.Errorf("metadata lacks the first-page-only marker: %q", chunks[0].Evidence)
	}
	posts := content(chunks)
	if len(posts) != 3 {
		t.Fatalf("%d chunks; every post must be its own chunk", len(posts))
	}
	if !strings.HasPrefix(posts[1].Evidence, "Post 2 by bytcoin") || posts[1].Provenance != "forum_post" {
		t.Errorf("post 2 %+v", posts[1])
	}
	quoted := 0
	for _, sp := range posts[1].Spans {
		if sp.Kind == "forum_quote" {
			quoted++
		}
	}
	if quoted != 2 { // the quote header and the quotation
		t.Errorf("post 2 quote spans %d", quoted)
	}
	if posts[2].Provenance != "forum_quote" {
		t.Errorf("a post that only quotes has provenance %s", posts[2].Provenance)
	}
}

func TestTranscriptChunksOverlapByWholeTurns(t *testing.T) {
	d := Doc{Site: "forkcast", Title: "ACDE #200", Blocks: []document.Block{h(2, "Transcript")}}
	for i := range 150 {
		speaker := []string{"Tim Beiko", "Ansgar", "lightclient"}[i%3]
		d.Blocks = append(d.Blocks, para(fmt.Sprintf("[00:%02d:%02d] %s: Point %d about the fork.", i/60, i%60, speaker, i)))
	}
	chunks := content(Split(d, ConfigA))
	mustVerify(t, d, chunks)
	if len(chunks) < 3 {
		t.Fatalf("%d chunks", len(chunks))
	}
	for i := 1; i < len(chunks); i++ {
		prev, cur := chunks[i-1].Evidence, chunks[i].Evidence
		first := cur[:strings.IndexByte(cur, '\n')]
		if !slices.Contains(chunks[i].Flags, FlagOverlap) || !strings.HasSuffix(prev, first) && !strings.Contains(prev, first+"\n") {
			t.Errorf("chunk %d does not start with a whole turn of chunk %d: %q", i, i-1, first)
		}
		if !strings.HasPrefix(first, "[00:") {
			t.Errorf("overlap is not a whole turn: %q", first)
		}
	}
}

func TestLongTurnsOverlapBySentencesWithTheSpeakerInTheEmbeddingOnly(t *testing.T) {
	d := Doc{Site: "forkcast", Title: "ACDE #200", Blocks: []document.Block{h(2, "Transcript")}}
	for i := range 12 {
		d.Blocks = append(d.Blocks, para(fmt.Sprintf("[00:%02d:00] Speaker %d: ", i, i)+sentences(fmt.Sprintf("Turn%d", i), 6)))
	}
	chunks := content(Split(d, ConfigA))
	mustVerify(t, d, chunks)
	var partial int
	for _, c := range chunks {
		if slices.Contains(c.Flags, FlagOverlap) && slices.Contains(c.Flags, FlagPrefixRepeated) {
			partial++
			if strings.HasPrefix(c.Evidence, "[00:") || !strings.Contains(c.Embedding, "(continued): ") {
				t.Errorf("partial-turn overlap: evidence %q embedding %q", c.Evidence[:30], c.Embedding[:60])
			}
		}
	}
	if partial == 0 {
		t.Error("no sentence-level overlap of a long turn")
	}
}

func TestNoOverlapAcrossPostsOrSections(t *testing.T) {
	d := Doc{Site: "bips", Title: "T", Blocks: []document.Block{h(2, "One"), para(sentences("One", 40)), h(2, "Two"), para("Short second section.")}}
	for _, c := range content(Split(d, ConfigA)) {
		if slices.Contains(c.HeadingPath, "Two") && slices.Contains(c.Flags, FlagOverlap) {
			t.Errorf("overlap into another section: %q", c.Evidence)
		}
	}
}
