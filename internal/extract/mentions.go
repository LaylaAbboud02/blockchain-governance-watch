package extract

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Fold transliterates diacritics ("Hegotá" -> "Hegota", "Łukasz" ->
// "Lukasz") for the ontology's identity rules; case is left to the caller.
func Fold(s string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(s) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		if t, ok := foldExtra[r]; ok {
			b.WriteString(t)
			continue
		}
		b.WriteRune(r)
	}
	return norm.NFC.String(b.String())
}

// foldExtra are letters without a canonical decomposition.
var foldExtra = map[rune]string{'ß': "ss", 'ø': "o", 'Ø': "O", 'æ': "ae", 'Æ': "AE", 'œ': "oe", 'Œ': "OE", 'ł': "l", 'Ł': "L", 'đ': "d", 'Đ': "D", 'ı': "i"}

// mentionRe finds explicitly numbered proposals in text: a BIP, EIP or ERC
// prefix and a number ("BIP 341", "EIP-7805", "eip7805", "ERC #20"). Bare
// numbers, nicknames and lists after a single prefix are left to the model:
// whether they name a proposal depends on context (annotation rule 2.2).
var mentionRe = regexp.MustCompile(`(?i)\b(BIP|EIP|ERC)(?:[ \t]?[-_#:][ \t]?|[ \t])?0{0,4}([0-9]{1,4})\b`)

// MentionForms returns every explicitly numbered proposal as written.
func MentionForms(text string) []string {
	var out []string
	for _, m := range mentionMatches(text) {
		out = append(out, text[m[0]:m[1]])
	}
	return out
}

// mentionMatches are the submatch indexes of mentionRe in text, without the
// numbers joined to a timestamp. Forkcast summaries end some lines with a
// call timestamp glued to the last word ("future EIP00:18:25", "for
// EIP-80451:12:44"): which digits belong to the proposal cannot be known, so
// such a token names no proposal (nothing is guessed).
func mentionMatches(text string) [][]int {
	var out [][]int
	for _, m := range mentionRe.FindAllStringSubmatchIndex(text, -1) {
		if !timestampJoined(text, m[1]) {
			out = append(out, m)
		}
	}
	return out
}

// timestampJoined tells whether the number ending at text[end] continues
// as a clock time (":12" or ":12:44").
func timestampJoined(text string, end int) bool {
	return end+3 <= len(text) && text[end] == ':' && isDigit(text[end+1]) && isDigit(text[end+2])
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

// maxMentionEvidence bounds the supporting text of a mention (bytes).
const maxMentionEvidence = 300

// Mentions returns the DISCUSSES edges that explicitly numbered proposal
// mentions in a call or forum chunk state, without a model (D-100): one edge
// per proposal, with the number of mentions and, as evidence, the sentence of
// the first mention in the poster's or speaker's own text (or, when every
// mention lies inside forum quotations, of the first quoted one, and the
// edge is quoted only). A mention never creates any other relationship.
func Mentions(c Chunk) []Edge {
	src := docType(c.Site)
	if src == "Proposal" || c.DocKey == "" {
		return nil // specification text: its citations are typed by the model
	}
	type agg struct {
		edge          Edge
		count         int
		quotedOnly    bool
		order         int
		hasOwnMention bool
	}
	found := map[string]*agg{}
	for _, m := range mentionMatches(c.Evidence) {
		key, ok := ProposalKey(c.Evidence[m[2]:m[3]] + " " + c.Evidence[m[4]:m[5]])
		if !ok {
			continue
		}
		quoted := quoteCoverage(c.Evidence, m[0], m[1], c.QuoteRanges) == quoteAll
		a := found[key]
		if a == nil {
			a = &agg{order: len(found), quotedOnly: true}
			found[key] = a
		}
		a.count++
		if !quoted {
			a.quotedOnly = false
		}
		// Evidence: the first own-text mention, else the first quoted one.
		if a.edge.Evidence == "" || (!quoted && !a.hasOwnMention) {
			start, end := mentionSentence(c, m[0], m[1])
			a.edge = Edge{Type: Discusses, Source: Node{Type: src, Key: c.DocKey, Name: c.Title},
				Target:   Node{Type: "Proposal", Key: key, Name: strings.Replace(key, "-", " ", 1)},
				Evidence: c.Evidence[start:end], EvStart: start, EvEnd: end, SourceKind: c.Provenance, Method: MethodMention}
			a.hasOwnMention = !quoted
		}
	}
	out := make([]Edge, len(found))
	for _, a := range found {
		e := a.edge
		e.Mentions = a.count
		if a.quotedOnly {
			e.QuotedOnly, e.SourceKind = true, "forum_quote"
		}
		out[a.order] = e
	}
	return out
}

// mentionSentence returns the byte range of the sentence around the mention
// text[start:end]: bounded by sentence ends and line breaks, by the edge of
// the forum quotation (or own text) the mention lies in, and by
// maxMentionEvidence, cut at word boundaries and trimmed.
func mentionSentence(c Chunk, start, end int) (int, int) {
	text := c.Evidence
	lo, hi := 0, len(text)
	for _, q := range c.QuoteRanges {
		switch {
		case q[0] <= start && end <= q[1]:
			lo, hi = q[0], q[1]
		case q[1] <= start:
			lo = max(lo, q[1])
		case q[0] >= end:
			hi = min(hi, q[0])
		}
	}
	s := start
	for s > lo {
		r, n := utf8.DecodeLastRuneInString(text[:s])
		if r == '\n' || ((r == ' ' || r == '\t') && s-n > lo && strings.ContainsRune(".!?", rune(text[s-n-1]))) {
			break
		}
		s -= n
	}
	e := end
	for e < hi {
		r, n := utf8.DecodeRuneInString(text[e:])
		if r == '\n' {
			break
		}
		e += n
		if strings.ContainsRune(".!?", r) && (e == hi || text[e] == ' ' || text[e] == '\n') {
			break
		}
	}
	// Window around the mention when the sentence is too long.
	if e-s > maxMentionEvidence {
		half := (maxMentionEvidence - (end - start)) / 2
		ns, ne := max(s, start-half), min(e, end+half)
		for ns > s && ns < start && text[ns-1] != ' ' && text[ns-1] != '\t' && text[ns-1] != '\n' {
			ns++ // move forward to a word start (ASCII whitespace only: never inside a character)
		}
		for ne < e && ne > end && text[ne] != ' ' && text[ne] != '\t' && text[ne] != '\n' {
			ne-- // move back to a word end
		}
		for ns < start && !utf8.RuneStart(text[ns]) {
			ns++
		}
		for ne > end && ne < len(text) && !utf8.RuneStart(text[ne]) {
			ne--
		}
		s, e = ns, ne
	}
	// Trim whole runes: a byte of a multi-byte character (0xA0 of a
	// no-break space) must never be taken for a space on its own.
	for s < start {
		r, n := utf8.DecodeRuneInString(text[s:])
		if !unicode.IsSpace(r) {
			break
		}
		s += n
	}
	for e > end {
		r, n := utf8.DecodeLastRuneInString(text[:e])
		if !unicode.IsSpace(r) {
			break
		}
		e -= n
	}
	return s, e
}

// Evidence methods.
const (
	MethodStructured = "structured" // a stored metadata field
	MethodMention    = "mention"    // an explicitly numbered proposal in the text
	MethodModel      = "model"      // the extraction model
)

// Combine merges deterministic mention edges with validated model edges of
// the same chunk: one edge per canonical key, the deterministic one first
// (its evidence is the first own-text mention). A model edge adds nothing to
// a deterministic edge with the same key.
func Combine(det, model []Edge) []Edge {
	out := slices.Clone(det)
	seen := map[string]bool{}
	for _, e := range det {
		seen[e.CanonicalKey()] = true
	}
	for _, e := range model {
		if !seen[e.CanonicalKey()] {
			seen[e.CanonicalKey()] = true
			out = append(out, e)
		}
	}
	return out
}
