package rag

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
)

// quoteRegion is a forum quotation inside a chunk's evidence: consecutive
// spans the chunker marked forum_quote (the "Quote from:" header and the
// quoted text), by byte offsets in the evidence.
type quoteRegion struct {
	start, end int
	authors    []string // the quoted user, then users it quotes in turn
}

// quoteRegions returns a chunk's forum quotations from its stored spans.
func quoteRegions(h Hit) []quoteRegion {
	var out []quoteRegion
	for _, sp := range h.Spans {
		if sp.Kind != "forum_quote" || sp.EvStart < 0 || sp.EvEnd > len(h.Evidence) || sp.EvStart >= sp.EvEnd {
			continue
		}
		// Spans are joined by one newline: a span right after the previous
		// quotation continues it.
		if n := len(out); n > 0 && sp.EvStart <= out[n-1].end+1 {
			out[n-1].end = max(out[n-1].end, sp.EvEnd)
			continue
		}
		out = append(out, quoteRegion{start: sp.EvStart, end: sp.EvEnd})
	}
	for i := range out {
		out[i].authors = quotedAuthors(h.Evidence[out[i].start:out[i].end])
	}
	return out
}

// quotedAuthors reads the users named by "Quote from: NAME on DATE"
// headers, in order (a nested quotation repeats the header inside).
func quotedAuthors(text string) []string {
	var out []string
	const marker = "Quote from: "
	for {
		i := strings.Index(text, marker)
		if i < 0 {
			return out
		}
		text = text[i+len(marker):]
		name, _, ok := strings.Cut(text, " on ")
		if name = strings.TrimSpace(name); ok && name != "" && !strings.Contains(name, "\n") {
			out = append(out, name)
		}
	}
}

// postAuthor reads NAME from a forum post heading "Post N by NAME, date".
func postAuthor(line string) (string, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(line), "Post ")
	if !ok {
		return "", false
	}
	num, rest, ok := strings.Cut(rest, " by ")
	if !ok || num == "" || strings.TrimFunc(num, unicode.IsDigit) != "" {
		return "", false
	}
	name, _, _ := strings.Cut(rest, ", ")
	name = strings.TrimSpace(name)
	return name, name != ""
}

// speakerAt returns who wrote the evidence at byte offset off of a forum
// chunk: the quoted user inside a quotation, otherwise the author of the
// post the offset belongs to (from the post heading before it, or the
// chunk's heading path when the chunk starts inside a post).
func speakerAt(h Hit, regions []quoteRegion, off int) (speaker string, quoted bool) {
	for _, r := range regions {
		if off >= r.start && off < r.end {
			if len(r.authors) > 0 {
				return r.authors[0], true
			}
			return "", true
		}
	}
	for i := len(h.HeadingPath) - 1; i >= 0 && speaker == ""; i-- {
		speaker, _ = postAuthor(h.HeadingPath[i])
	}
	pos := 0
	for _, line := range strings.SplitAfter(h.Evidence, "\n") {
		if pos > off {
			break
		}
		if name, ok := postAuthor(line); ok {
			speaker = name
		}
		pos += len(line)
	}
	return speaker, false
}

// renderEvidence is a chunk's evidence as the answer model sees it,
// redacted, with each forum quotation wrapped in <quoted_text> naming the
// quoted user, so quoted words are never attributed to the quoting poster
// (the pilot's DEV06 misattribution).
func renderEvidence(h Hit) string {
	if h.Fact != "" {
		return graphFactPrefix + ai.Redact(h.Fact) + "\n" + supportingPrefix + "\n" + ai.Redact(h.Evidence)
	}
	regions := quoteRegions(h)
	if len(regions) == 0 {
		return ai.Redact(h.Evidence)
	}
	var b strings.Builder
	pos := 0
	for _, r := range regions {
		b.WriteString(ai.Redact(h.Evidence[pos:r.start]))
		attr := "unknown"
		if len(r.authors) > 0 {
			attr = r.authors[0]
		}
		fmt.Fprintf(&b, "<quoted_text quoted_author=%q", ai.Redact(attr))
		if len(r.authors) > 1 {
			fmt.Fprintf(&b, " nested_quotes_from=%q", ai.Redact(strings.Join(r.authors[1:], ", ")))
		}
		b.WriteString(">\n")
		b.WriteString(ai.Redact(strings.TrimSuffix(h.Evidence[r.start:r.end], "\n")))
		b.WriteString("\n</quoted_text>")
		pos = r.end
	}
	b.WriteString(ai.Redact(h.Evidence[pos:]))
	return b.String()
}

// minExcerptRunes is the shortest excerpt shown as is; a shorter verified
// match ("2048") is widened to its sentence, which says what it supports.
const minExcerptRunes = 40

// verifyExcerpt locates the model's excerpt for a claim in the cited
// chunk's stored evidence, ignoring case, whitespace, double quotation
// marks and typographic apostrophes and dashes. Pieces separated by "..." must occur in order. A verified
// excerpt is returned as the stored text it matched; otherwise the chunk's
// sentence sharing the most words with the claim is returned unverified.
func verifyExcerpt(h Hit, excerpt, claim string) Support {
	regions := quoteRegions(h)
	start, end, ok := locate(h.Evidence, excerpt)
	if !ok {
		s := Support{Excerpt: supportingSnippet(h.Evidence, claim)}
		if i := strings.Index(h.Evidence, strings.TrimSuffix(s.Excerpt, "…")); i >= 0 && h.Site == "bitcointalk" {
			s.Speaker, s.Quoted = speakerAt(h, regions, i)
		}
		return s
	}
	if utf8.RuneCountInString(h.Evidence[start:end]) < minExcerptRunes {
		start, end = sentenceAround(h.Evidence, start, end)
	}
	s := Support{Excerpt: snippet(h.Evidence[start:end], 400), Verified: true}
	if h.Site == "bitcointalk" {
		s.Speaker, s.Quoted = speakerAt(h, regions, start)
	}
	return s
}

// locate finds excerpt in evidence (see verifyExcerpt) and returns the byte
// range of evidence it covers.
func locate(evidence, excerpt string) (int, int, bool) {
	hay, offs := fold(evidence)
	var pieces []string
	for _, p := range strings.FieldsFunc(strings.ReplaceAll(excerpt, "...", "…"), func(r rune) bool { return r == '…' }) {
		if f, _ := fold(p); strings.Trim(f, ` "'.,;:`) != "" {
			pieces = append(pieces, strings.Trim(f, ` "'`))
		}
	}
	if len(pieces) == 0 {
		return 0, 0, false
	}
	start, end, from := -1, 0, 0
	for _, p := range pieces {
		i := strings.Index(hay[from:], p)
		if i < 0 {
			return 0, 0, false
		}
		i += from
		if start < 0 {
			start = offs[i]
		}
		from = i + len(p)
		end = offs[from-1]
	}
	// end is the offset of the last matched rune; include all of it.
	_, size := utf8.DecodeRuneInString(evidence[end:])
	return start, end + size, true
}

// fold lowercases s, collapses whitespace to one space, drops double
// quotation marks and maps typographic apostrophes and dashes to ASCII;
// offs[i] is the byte offset in s
// of the rune that produced byte i of the result.
func fold(s string) (string, []int) {
	var b strings.Builder
	var offs []int
	space := true // drops leading whitespace
	for i, r := range s {
		switch {
		case unicode.IsSpace(r):
			if space {
				continue
			}
			r, space = ' ', true
		case r == '‘' || r == '’' || r == '′':
			r, space = '\'', false
		case r == '"' || r == '“' || r == '”' || r == '″':
			continue // quotation marks around a term do not change the words
		case r == '–' || r == '—' || r == '‐' || r == '‑':
			r, space = '-', false
		default:
			r, space = unicode.ToLower(r), false
		}
		n := b.Len()
		b.WriteRune(r)
		for range b.Len() - n {
			offs = append(offs, i)
		}
	}
	out := b.String()
	for strings.HasSuffix(out, " ") {
		out, offs = out[:len(out)-1], offs[:len(offs)-1]
	}
	return out, offs
}

// sentenceAround widens [start, end) to the sentence(s) of its line that
// contain it.
func sentenceAround(s string, start, end int) (int, int) {
	ls := strings.LastIndexByte(s[:start], '\n') + 1
	le := len(s)
	if i := strings.IndexByte(s[end:], '\n'); i >= 0 {
		le = end + i
	}
	a, z := ls, le
	for i := start - 1; i > ls; i-- {
		if (s[i-1] == '.' || s[i-1] == '!' || s[i-1] == '?') && s[i] == ' ' {
			a = i + 1
			break
		}
	}
	for i := end; i < le; i++ {
		if (s[i] == '.' || s[i] == '!' || s[i] == '?') && (i+1 == le || s[i+1] == ' ') {
			z = i + 1
			break
		}
	}
	return a, z
}
