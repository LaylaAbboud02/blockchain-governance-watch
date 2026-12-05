// Package chunk splits a stored document version into retrieval chunks
// (D-94): one deterministic, structure-aware recursive engine with thin
// site policies. It is pure: no database, no provider, no randomness, so the
// same version and configuration always give the same chunks.
//
// A chunk keeps its evidence (faithful stored text, mapped back to blocks,
// list items, table rows or fields by Spans) separate from its embedding
// text (title and heading context, cleaned timestamps, continuation
// prefixes, redactions). Nothing generated is ever evidence.
package chunk

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
)

// Version changes whenever the chunking of an existing document changes.
const Version = 2 // 2: overlap between chunks within one source boundary

// Config sizes chunks in estimated tokens (ai.EstimateTokens).
type Config struct {
	Name    string // "A" or "B"
	Target  int    // preferred chunk size
	Max     int    // normal upper limit
	Overlap int    // overlap between the pieces of one split text unit
	// HardMax is the largest evidence that still fits the embedding model
	// with its context and an estimation margin; an atomic unit (code
	// block, table row) up to HardMax is kept whole.
	HardMax int
}

// The two approved configurations (D-94).
var (
	ConfigA = Config{Name: "A", Target: 400, Max: 600, Overlap: 50, HardMax: 6000}
	ConfigB = Config{Name: "B", Target: 800, Max: 1200, Overlap: 100, HardMax: 6000}
)

// ConfigByName returns ConfigA or ConfigB.
func ConfigByName(name string) (Config, bool) {
	switch name {
	case "A":
		return ConfigA, true
	case "B":
		return ConfigB, true
	}
	return Config{}, false
}

// Doc is one stored document version.
type Doc struct {
	Site   string
	URL    string
	Title  string
	Blocks []document.Block
	Fields map[string]any
}

// Span maps a range of a chunk's evidence (EvStart:EvEnd, byte offsets) to
// the stored source: a block's text, list item, table header or row (Part,
// Block, Index; Start:End are byte offsets in that text, or in the row as
// rendered "cell | cell"), the title, or a field value (Field, e.g.
// "requires[0]").
type Span struct {
	Part    string `json:"part"` // text, item, header, row, title, field
	Block   int    `json:"block"`
	Index   int    `json:"index,omitempty"`
	Field   string `json:"field,omitempty"`
	Start   int    `json:"start"`
	End     int    `json:"end"`
	EvStart int    `json:"ev_start"`
	EvEnd   int    `json:"ev_end"`
	Kind    string `json:"kind,omitempty"` // forum_quote for quoted text
}

// Chunk flags.
const (
	FlagForcedSplit     = "forced_split"     // split at words: no sentence or line boundary was small enough
	FlagOversizedAtomic = "oversized_atomic" // an atomic unit above Max kept whole (fits the model)
	FlagUnembeddable    = "unembeddable"     // larger than HardMax and not splittable without slicing
	FlagHeaderRepeated  = "header_repeated"  // a table header repeated for a group of rows
	FlagPrefixRepeated  = "prefix_repeated"  // a speaker prefix repeated in the embedding text only
	FlagSplitUnit       = "split_unit"       // one piece of a split block
	FlagOverlap         = "overlap"          // starts with the end of the previous chunk (same source boundary)
)

// Chunk is one retrieval unit.
type Chunk struct {
	Ord         int
	Kind        string // content or metadata
	Provenance  string // spec_text, forum_post, forum_quote, transcript_machine, editorial_ai, structured_metadata
	HeadingPath []string
	BlockStart  int // -1 for metadata chunks
	BlockEnd    int
	Spans       []Span
	Context     string
	Evidence    string
	Embedding   string
	Tokens      int
	Flags       []string
}

// ContentHash is the hash of the evidence; EmbeddingHash of the exact
// embedding input (the embedding cache key within one space).
func (c Chunk) ContentHash() string   { return hash(c.Evidence) }
func (c Chunk) EmbeddingHash() string { return hash(c.Embedding) }

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// segment is one piece of evidence with its source mapping.
type segment struct {
	text string
	span Span // without the evidence offsets
}

// unit is the smallest thing the packer moves: a block, a bound quote
// header and quote, or one piece of a split block.
type unit struct {
	segs       []segment
	path       []string // heading path at the unit (a heading's own path includes it)
	heading    bool
	code       bool
	provenance string
	first      int // first and last block
	last       int
	flags      []string
	prefix     string // embedding-only prefix (repeated speaker)
	boundary   bool   // a hard boundary before this unit
}

func (u unit) evidence() string {
	parts := make([]string, len(u.segs))
	for i, s := range u.segs {
		parts[i] = s.text
	}
	return strings.Join(parts, "\n")
}

func (u unit) tokens() int { return ai.EstimateTokens(u.prefix + u.evidence()) }

// Split returns the chunks of a document version: the metadata chunk (ord
// 0) followed by the content chunks in reading order.
func Split(d Doc, cfg Config) []Chunk {
	p := policyFor(d.Site)
	var out []Chunk
	if m, ok := metadataChunk(d, p); ok {
		out = append(out, m)
	}
	units := buildUnits(d, p)
	var sized []unit
	for _, u := range units {
		sized = append(sized, splitUnit(u, cfg, p)...)
	}
	for _, group := range pack(sized, cfg, p) {
		out = append(out, makeChunk(d, p, group))
	}
	for i := range out {
		out[i].Ord = i
	}
	return out
}

// buildUnits turns blocks into units with heading paths and provenance.
func buildUnits(d Doc, p policy) []unit {
	type level struct {
		n    int
		text string
	}
	var stack []level
	path := func() []string {
		out := make([]string, len(stack))
		for i, l := range stack {
			out[i] = l.text
		}
		return out
	}
	var units []unit
	for i := 0; i < len(d.Blocks); i++ {
		b := d.Blocks[i]
		if b.Type == document.BlockHeading {
			for len(stack) > 0 && stack[len(stack)-1].n >= b.Level {
				stack = stack[:len(stack)-1]
			}
			stack = append(stack, level{b.Level, b.Text})
		}
		u := unit{segs: blockSegments(i, b), path: path(), heading: b.Type == document.BlockHeading,
			code: b.Type == document.BlockCode, first: i, last: i}
		// A forum quote header binds to the quotation after it.
		if p.bindQuoteHeader(d.Blocks, i) {
			u.segs = append(u.segs, blockSegments(i+1, d.Blocks[i+1])...)
			for k := range u.segs { // the "Quote from:" header belongs to the quotation
				u.segs[k].span.Kind = "forum_quote"
			}
			u.last = i + 1
			i++
		} else if b.Type == document.BlockQuote && p.quotesAreForum {
			for k := range u.segs {
				u.segs[k].span.Kind = "forum_quote"
			}
		}
		u.provenance = p.provenance(u.path)
		u.boundary = p.hardBoundary(b)
		if len(u.segs) > 0 {
			units = append(units, u)
		}
	}
	return units
}

// blockSegments renders one block as evidence segments.
func blockSegments(i int, b document.Block) []segment {
	switch b.Type {
	case document.BlockList:
		var segs []segment
		for k, item := range b.Items {
			if item != "" {
				segs = append(segs, segment{item, Span{Part: "item", Block: i, Index: k, End: len(item)}})
			}
		}
		return segs
	case document.BlockTable:
		var segs []segment
		if len(b.Header) > 0 {
			h := strings.Join(b.Header, " | ")
			segs = append(segs, segment{h, Span{Part: "header", Block: i, End: len(h)}})
		}
		for k, row := range b.Rows {
			r := strings.Join(row, " | ")
			segs = append(segs, segment{r, Span{Part: "row", Block: i, Index: k, End: len(r)}})
		}
		return segs
	default:
		if b.Text == "" {
			return nil
		}
		return []segment{{b.Text, Span{Part: "text", Block: i, End: len(b.Text)}}}
	}
}

// pack groups consecutive units into chunks: up to Target, or up to Max
// while the chunk is still small; never across a hard boundary or a
// provenance change; sibling sections only when they share the parent of
// the section the chunk started in. A chunk never ends with a heading
// whose content went to the next chunk. When a chunk ends only because of
// its size inside one section (or one transcript, or one post), the next
// chunk starts with an overlap of the previous one's last whole units
// (turns, paragraphs, items) or, failing that, its last sentences.
func pack(units []unit, cfg Config, p policy) [][]unit {
	var groups [][]unit
	var cur []unit
	tokens := 0
	flush := func() {
		if len(cur) > 0 {
			groups = append(groups, cur)
		}
		cur, tokens = nil, 0
	}
	for _, u := range units {
		t := u.tokens()
		if len(cur) > 0 {
			fits := tokens+t <= cfg.Target || (tokens < cfg.Target/2 && tokens+t <= cfg.Max)
			last := cur[len(cur)-1]
			split := slices.Contains(u.flags, FlagSplitUnit) || slices.Contains(last.flags, FlagSplitUnit)
			if u.boundary || !fits || split || u.provenance != cur[0].provenance || !siblingOK(cur[0].path, u.path) {
				// Overlap only when the chunk ends for its size within one
				// source boundary: same section, same provenance.
				overlap := !fits && !u.boundary && !split && !u.heading && !last.heading &&
					u.provenance == last.provenance && slices.Equal(u.path, last.path)
				// Move trailing headings to the next chunk with their content.
				var carry []unit
				for len(cur) > 0 && cur[len(cur)-1].heading {
					carry = append([]unit{cur[len(cur)-1]}, carry...)
					cur = cur[:len(cur)-1]
				}
				if len(carry) > 0 && (u.boundary || u.provenance != carry[0].provenance) {
					cur = append(cur, carry...) // never carry across a hard boundary
					carry = nil
				}
				flush()
				for _, c := range carry {
					cur = append(cur, c)
					tokens += c.tokens()
				}
				if overlap && len(carry) == 0 && cfg.Overlap > 0 {
					for _, o := range overlapTail(groups[len(groups)-1], cfg, p) {
						cur = append(cur, o)
						tokens += o.tokens()
					}
				}
			}
		}
		cur = append(cur, u)
		tokens += t
	}
	flush()
	return groups
}

// overlapTail is the overlap a chunk passes to the next: its last whole
// units up to cfg.Overlap tokens, or else the last sentences of its last
// text unit (a transcript turn's speaker prefix is then repeated in the
// embedding text only). Headings, code, tables and split pieces are never
// repeated. The repeated text is the stored text, mapped to its source.
func overlapTail(prev []unit, cfg Config, p policy) []unit {
	budget := cfg.Overlap
	var out []unit
	for i := len(prev) - 1; i >= 0; i-- {
		x := prev[i]
		if x.heading || x.code || x.prefix != "" || slices.Contains(x.flags, FlagSplitUnit) || slices.Contains(x.flags, FlagOverlap) {
			break
		}
		if t := x.tokens(); t <= budget {
			o := x
			o.flags = append(append([]string(nil), x.flags...), FlagOverlap)
			o.boundary = false
			out = append([]unit{o}, out...)
			budget -= t
			continue
		}
		if len(out) == 0 && len(x.segs) == 1 && x.segs[0].span.Part == "text" {
			seg := x.segs[0]
			ranges := sentenceRanges(seg.text)
			start := -1
			for k := len(ranges) - 1; k > 0; k-- { // never the whole unit (it did not fit)
				if ai.EstimateTokens(seg.text[ranges[k][0]:ranges[len(ranges)-1][1]]) > budget {
					break
				}
				start = k
			}
			if start > 0 {
				o := x
				o.segs = []segment{subSegment(seg, ranges[start][0], ranges[len(ranges)-1][1])}
				o.flags = append(append([]string(nil), x.flags...), FlagOverlap)
				o.boundary = false
				if o.prefix = p.continuationPrefix(x); o.prefix != "" {
					o.flags = append(o.flags, FlagPrefixRepeated)
				}
				out = []unit{o}
			}
		}
		break
	}
	return out
}

// siblingOK reports whether a unit at path may join a chunk that started at
// start: it must be inside the parent section of start.
func siblingOK(start, path []string) bool {
	if len(start) == 0 {
		return true
	}
	parent := start[:len(start)-1]
	return len(path) >= len(parent) && slices.Equal(path[:len(parent)], parent)
}

// makeChunk assembles a chunk from units.
func makeChunk(d Doc, p policy, units []unit) Chunk {
	c := Chunk{Kind: "content", Provenance: units[0].provenance, BlockStart: units[0].first, BlockEnd: units[len(units)-1].last}
	c.HeadingPath = commonPath(units)
	var ev strings.Builder
	quoted, own := 0, 0
	for ui, u := range units {
		for si, s := range u.segs {
			if ui > 0 || si > 0 {
				ev.WriteByte('\n')
			}
			sp := s.span
			sp.EvStart = ev.Len()
			ev.WriteString(s.text)
			sp.EvEnd = ev.Len()
			c.Spans = append(c.Spans, sp)
			if !u.heading {
				if sp.Kind == "forum_quote" {
					quoted++
				} else {
					own++
				}
			}
		}
		for _, f := range u.flags {
			if !slices.Contains(c.Flags, f) {
				c.Flags = append(c.Flags, f)
			}
		}
	}
	if p.quotesAreForum && quoted > 0 && own == 0 {
		c.Provenance = "forum_quote"
	}
	c.Evidence = ev.String()
	c.Context = contextLine(d.Title, c.HeadingPath)
	prefix := ""
	if len(units) > 0 {
		prefix = units[0].prefix
	}
	c.Embedding = ai.Redact(c.Context + "\n\n" + prefix + p.cleanForEmbedding(c.Evidence))
	c.Tokens = ai.EstimateTokens(c.Embedding)
	slices.Sort(c.Flags)
	return c
}

func contextLine(title string, path []string) string {
	parts := append([]string{title}, path...)
	return strings.Join(parts, " > ")
}

// commonPath is the longest heading path shared by every unit.
func commonPath(units []unit) []string {
	p := units[0].path
	for _, u := range units[1:] {
		n := 0
		for n < len(p) && n < len(u.path) && p[n] == u.path[n] {
			n++
		}
		p = p[:n]
	}
	return slices.Clone(p)
}
