package chunk

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
)

// splitUnit splits a unit above cfg.Max at meaningful boundaries:
// sentences for prose and quotes, items for lists, row groups (with the
// header repeated) for tables, lines for code. Code blocks and single table
// rows are atomic up to cfg.HardMax. Words are the last resort (flagged);
// characters are never sliced.
func splitUnit(u unit, cfg Config, p policy) []unit {
	if u.heading || u.tokens() <= cfg.Max {
		return []unit{u}
	}
	if u.code {
		if u.tokens() <= cfg.HardMax {
			u.flags = append(u.flags, FlagOversizedAtomic)
			return []unit{u}
		}
		segs, forced := splitLines(u.segs[0], cfg)
		return pieces(flagged(u, forced, segs, cfg), segs, cfg, false, "")
	}
	var parts []segment
	var header *segment
	forced := false
	for _, s := range u.segs {
		switch {
		case s.span.Part == "header":
			h := s
			header = &h
		case s.span.Part == "row": // rows are never split
			parts = append(parts, s)
		case ai.EstimateTokens(s.text) > cfg.Max:
			segs, f := splitSentences(s, cfg)
			parts = append(parts, segs...)
			forced = forced || f
		default:
			parts = append(parts, s)
		}
	}
	u = flagged(u, forced, parts, cfg)
	if header != nil {
		return tableGroups(u, *header, parts, cfg)
	}
	return pieces(u, parts, cfg, true, p.continuationPrefix(u))
}

// flagged adds the forced-split and unembeddable flags of a split.
func flagged(u unit, forced bool, segs []segment, cfg Config) unit {
	u.flags = append([]string(nil), u.flags...)
	if forced {
		u.flags = append(u.flags, FlagForcedSplit)
	}
	for _, s := range segs {
		if ai.EstimateTokens(s.text) > cfg.HardMax {
			u.flags = append(u.flags, FlagUnembeddable)
			break
		}
	}
	return u
}

// pieces packs segments of one unit into split pieces of about cfg.Target.
// With overlap, each piece after the first starts with the trailing
// segments of the previous piece (sentence-aligned, at most cfg.Overlap
// tokens), inside this unit only. prefix is an embedding-only prefix for
// every piece after the first (a repeated speaker).
func pieces(u unit, segs []segment, cfg Config, overlap bool, prefix string) []unit {
	var out []unit
	var cur []segment
	tokens := 0
	emit := func() {
		piece := u
		piece.segs = cur
		piece.flags = append(append([]string(nil), u.flags...), FlagSplitUnit)
		if len(out) > 0 {
			piece.boundary = false
			if prefix != "" {
				piece.prefix = prefix
				piece.flags = append(piece.flags, FlagPrefixRepeated)
			}
		}
		out = append(out, piece)
	}
	for _, s := range segs {
		t := ai.EstimateTokens(s.text)
		if len(cur) > 0 && tokens+t > cfg.Target {
			emit()
			var tail []segment
			if overlap {
				ot := 0
				for k := len(cur) - 1; k > 0; k-- { // never the whole previous piece
					st := ai.EstimateTokens(cur[k].text)
					if ot+st > cfg.Overlap {
						break
					}
					tail = append([]segment{cur[k]}, tail...)
					ot += st
				}
			}
			cur, tokens = tail, 0
			for _, x := range tail {
				tokens += ai.EstimateTokens(x.text)
			}
		}
		cur = append(cur, s)
		tokens += t
	}
	if len(cur) > 0 {
		emit()
	}
	return out
}

// tableGroups splits a table into row groups, each with the header.
func tableGroups(u unit, header segment, rows []segment, cfg Config) []unit {
	ht := ai.EstimateTokens(header.text)
	var out []unit
	cur := []segment{header}
	tokens := ht
	add := func() {
		piece := u
		piece.segs = cur
		piece.flags = append(append([]string(nil), u.flags...), FlagSplitUnit)
		if len(out) > 0 {
			piece.flags = append(piece.flags, FlagHeaderRepeated)
			piece.boundary = false
		}
		out = append(out, piece)
	}
	for _, r := range rows {
		t := ai.EstimateTokens(r.text)
		if len(cur) > 1 && tokens+t > cfg.Target {
			add()
			cur, tokens = []segment{header}, ht
		}
		cur = append(cur, r)
		tokens += t
	}
	add()
	return out
}

// splitSentences splits a text segment at sentence ends (or line breaks),
// falling back to words for a sentence above cfg.Max.
func splitSentences(s segment, cfg Config) (out []segment, forced bool) {
	for _, r := range sentenceRanges(s.text) {
		sub := subSegment(s, r[0], r[1])
		if ai.EstimateTokens(sub.text) > cfg.Max {
			out = append(out, splitWords(sub, cfg)...)
			forced = true
			continue
		}
		out = append(out, sub)
	}
	return out, forced
}

// subSegment is the segment for s.text[from:to], with source offsets adjusted.
func subSegment(s segment, from, to int) segment {
	sp := s.span
	sp.Start, sp.End = s.span.Start+from, s.span.Start+to
	return segment{s.text[from:to], sp}
}

// sentenceRanges returns byte ranges of sentences: a sentence ends after
// '.', '!' or '?' followed by whitespace, or at a line break. Whitespace
// between sentences belongs to neither.
func sentenceRanges(t string) [][2]int {
	var out [][2]int
	start := skipSpace(t, 0)
	for i := start; i < len(t); {
		r, w := utf8.DecodeRuneInString(t[i:])
		end := -1
		switch {
		case r == '\n':
			end = i
		case (r == '.' || r == '!' || r == '?') && i+w < len(t):
			if nr, _ := utf8.DecodeRuneInString(t[i+w:]); unicode.IsSpace(nr) {
				end = i + w
			}
		}
		i += w
		if end >= 0 {
			if e := trimRight(t, start, end); e > start {
				out = append(out, [2]int{start, e})
			}
			start = skipSpace(t, i)
			i = start
		}
	}
	if e := trimRight(t, start, len(t)); e > start {
		out = append(out, [2]int{start, e})
	}
	return out
}

func skipSpace(t string, i int) int {
	for i < len(t) {
		r, w := utf8.DecodeRuneInString(t[i:])
		if !unicode.IsSpace(r) {
			break
		}
		i += w
	}
	return i
}

func trimRight(t string, start, end int) int {
	for end > start {
		r, w := utf8.DecodeLastRuneInString(t[start:end])
		if !unicode.IsSpace(r) {
			break
		}
		end -= w
	}
	return end
}

// splitWords splits at whitespace into pieces of about cfg.Target tokens.
// A single "word" is never sliced, even above HardMax (then flagged).
func splitWords(s segment, cfg Config) []segment {
	var out []segment
	start := skipSpace(s.text, 0)
	last := start // end of the last word in the current piece
	for i := start; i < len(s.text); {
		j := i
		for j < len(s.text) {
			r, w := utf8.DecodeRuneInString(s.text[j:])
			if unicode.IsSpace(r) {
				break
			}
			j += w
		}
		if last > start && ai.EstimateTokens(s.text[start:j]) > cfg.Target {
			out = append(out, subSegment(s, start, last))
			start = i
		}
		last = j
		i = skipSpace(s.text, j)
	}
	if last > start {
		out = append(out, subSegment(s, start, last))
	}
	return out
}

// splitLines splits code at line breaks into lines (packed by pieces); a
// line above cfg.HardMax falls back to words (forced).
func splitLines(s segment, cfg Config) (out []segment, forced bool) {
	for start := 0; start < len(s.text); {
		end := strings.IndexByte(s.text[start:], '\n')
		if end < 0 {
			end = len(s.text)
		} else {
			end += start
		}
		if e := trimRight(s.text, start, end); e > start {
			line := subSegment(s, start, e)
			if ai.EstimateTokens(line.text) > cfg.HardMax {
				out = append(out, splitWords(line, cfg)...)
				forced = true
			} else {
				out = append(out, line)
			}
		}
		start = end + 1
	}
	return out, forced
}
