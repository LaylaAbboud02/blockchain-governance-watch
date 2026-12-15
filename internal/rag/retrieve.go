// Package rag answers questions from the indexed chunks: hybrid retrieval
// (chunk-level full-text search and exact cosine similarity, fused with
// reciprocal rank fusion), context selection, grounded answer generation
// with strict JSON output, and citation validation (D-95).
package rag

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/chunk"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/index"
)

// Defaults (approved; configurable per request).
const (
	DefaultKeywordK      = 20
	DefaultVectorK       = 20
	DefaultRRFK          = 60
	DefaultFinalK        = 10
	DefaultContextTokens = 6000
)

// Query is one hybrid retrieval.
type Query struct {
	Text   string
	Vector []float32 // the query embedding in Space (nil: keyword branch only)
	Space  string
	Dims   int
	Config string // chunk configuration, "A" or "B"
	Sites  []string
	// KeywordK and VectorK candidates per branch, fused with constant RRFK;
	// FinalK chunks at most within ContextTokens.
	KeywordK, VectorK, RRFK, FinalK, ContextTokens int
}

func (q *Query) defaults() {
	if q.KeywordK <= 0 {
		q.KeywordK = DefaultKeywordK
	}
	if q.VectorK <= 0 {
		q.VectorK = DefaultVectorK
	}
	if q.RRFK <= 0 {
		q.RRFK = DefaultRRFK
	}
	if q.FinalK <= 0 {
		q.FinalK = DefaultFinalK
	}
	if q.ContextTokens <= 0 {
		q.ContextTokens = DefaultContextTokens
	}
}

// Hit is one retrieved chunk with its diagnostics.
type Hit struct {
	ChunkID      int64        `json:"chunk_id"`
	VersionID    int64        `json:"document_version_id"`
	PageID       int64        `json:"document_id"`
	Version      int          `json:"version"`
	URL          string       `json:"url"`
	Site         string       `json:"site"`
	Title        string       `json:"title"`
	HeadingPath  []string     `json:"heading_path"`
	Kind         string       `json:"kind"`
	Provenance   string       `json:"provenance"`
	Evidence     string       `json:"-"`
	Spans        []chunk.Span `json:"-"` // source mapping of Evidence (forum quotations)
	Snippet      string       `json:"snippet"`
	Tokens       int          `json:"token_estimate"`
	ContentHash  string       `json:"-"`
	KeywordRank  int          `json:"keyword_rank,omitempty"` // 1-based; 0: not in the keyword candidates
	KeywordScore float64      `json:"keyword_score,omitempty"`
	VectorRank   int          `json:"vector_rank,omitempty"`
	VectorScore  float64      `json:"vector_score,omitempty"` // cosine similarity
	FusedScore   float64      `json:"fused_score"`
	InContext    bool         `json:"in_context"`
	// Fact states the graph relationship this evidence supports (mode
	// graph); Evidence is then the edge's stored supporting text.
	Fact   string `json:"fact,omitempty"`
	EdgeID int64  `json:"edge_id,omitempty"`
}

// Result is a ranked retrieval.
type Result struct {
	Hits          []Hit `json:"hits"`
	KeywordCount  int   `json:"keyword_candidates"`
	VectorCount   int   `json:"vector_candidates"`
	ContextTokens int   `json:"context_tokens"`
	Deduplicated  int   `json:"deduplicated"`
}

// eligibleSQL is the WHERE clause every branch shares: chunks of the
// latest version of a non-removed page, of one chunk configuration and the
// current chunker, on the requested sites. Filters apply before ranking, so
// an obsolete or removed document can never be fused or cited.
const eligibleSQL = `
	c.chunk_config = $1 AND c.chunker_version = $2 AND c.site = ANY($3)
	AND p.removed_at IS NULL
	AND dv.version = (SELECT max(v2.version) FROM document_versions v2 WHERE v2.page_id = c.page_id)`

// keywordQuerySQL turns the question ($4) into a full-text query that
// matches any of its lexemes. websearch_to_tsquery AND-s every word, so a
// natural-language question ("how many … iterations turn a mnemonic … into
// a seed") matched almost no chunk: in the pilot, none of the 320 retrieved
// results had a keyword rank. plainto_tsquery normalizes the words (stop
// words dropped, stems, hyphenated words kept as phrases) and ignores any
// operator syntax in the question; its " & " joins become " | ", so a chunk
// matches on any term and ts_rank_cd ranks chunks covering more of them
// higher. A question of stop words only gives an empty query, which matches
// nothing.
const keywordQuerySQL = `(SELECT replace(plainto_tsquery('english', $4)::text, ' & ', ' | ')::tsquery AS q) kq`

const hitColumns = `c.id, c.document_version_id, c.page_id, dv.version, c.url, c.site, dv.title, c.heading_path,
	c.kind, c.provenance, c.evidence_text, c.source_spans, c.token_estimate, c.content_hash`

// Retrieve runs both branches and fuses them.
func Retrieve(ctx context.Context, pool *pgxpool.Pool, q Query) (Result, error) {
	q.defaults()
	sites := q.Sites
	if len(sites) == 0 {
		var err error
		if sites, err = index.DefaultSites(ctx, pool); err != nil {
			return Result{}, err
		}
	}
	byID := map[int64]*Hit{}
	var res Result
	// Keyword branch: Phase 1's english configuration at chunk level, with
	// the question's lexemes OR-ed (keywordQuerySQL).
	rows, err := pool.Query(ctx, `
		SELECT `+hitColumns+`, ts_rank_cd(c.search_vector, kq.q) AS score
		FROM chunks c JOIN pages p ON p.id = c.page_id JOIN document_versions dv ON dv.id = c.document_version_id,
		     `+keywordQuerySQL+`
		WHERE `+eligibleSQL+` AND c.search_vector @@ kq.q
		ORDER BY score DESC, c.id LIMIT $5`, q.Config, chunk.Version, sites, q.Text, q.KeywordK)
	if err != nil {
		return res, fmt.Errorf("keyword retrieval: %w", err)
	}
	if err := collect(rows, byID, func(h *Hit, rank int, score float64) { h.KeywordRank, h.KeywordScore = rank, score }); err != nil {
		return res, err
	}
	res.KeywordCount = len(byID)
	// Vector branch: exact cosine distance in PostgreSQL, same space only.
	if q.Vector != nil {
		vec, err := ai.FormatVector(q.Vector, q.Dims)
		if err != nil {
			return res, err
		}
		rows, err := pool.Query(ctx, `
			SELECT `+hitColumns+`, 1 - (e.embedding <=> $4::vector) AS score
			FROM chunks c JOIN pages p ON p.id = c.page_id JOIN document_versions dv ON dv.id = c.document_version_id
			JOIN embeddings e ON e.space = $5 AND e.text_hash = c.embedding_hash AND e.dims = $6
			WHERE `+eligibleSQL+`
			ORDER BY e.embedding <=> $4::vector, c.id LIMIT $7`, q.Config, chunk.Version, sites, vec, q.Space, q.Dims, q.VectorK)
		if err != nil {
			return res, fmt.Errorf("vector retrieval: %w", err)
		}
		if err := collect(rows, byID, func(h *Hit, rank int, score float64) { h.VectorRank, h.VectorScore = rank, score }); err != nil {
			return res, err
		}
		for _, h := range byID {
			if h.VectorRank > 0 {
				res.VectorCount++
			}
		}
	}
	for _, h := range byID {
		if h.KeywordRank > 0 {
			h.FusedScore += 1 / float64(q.RRFK+h.KeywordRank)
		}
		if h.VectorRank > 0 {
			h.FusedScore += 1 / float64(q.RRFK+h.VectorRank)
		}
		res.Hits = append(res.Hits, *h)
	}
	sort.Slice(res.Hits, func(i, j int) bool {
		a, b := res.Hits[i], res.Hits[j]
		if a.FusedScore != b.FusedScore {
			return a.FusedScore > b.FusedScore
		}
		return a.ChunkID < b.ChunkID
	})
	selectContext(&res, q)
	return res, nil
}

func collect(rows pgx.Rows, byID map[int64]*Hit, set func(h *Hit, rank int, score float64)) error {
	defer rows.Close()
	rank := 0
	for rows.Next() {
		var h Hit
		var score float64
		if err := rows.Scan(&h.ChunkID, &h.VersionID, &h.PageID, &h.Version, &h.URL, &h.Site, &h.Title, &h.HeadingPath,
			&h.Kind, &h.Provenance, &h.Evidence, &h.Spans, &h.Tokens, &h.ContentHash, &score); err != nil {
			return err
		}
		rank++
		if prev, ok := byID[h.ChunkID]; ok {
			set(prev, rank, score)
			continue
		}
		h.Snippet = snippet(h.Evidence, 240)
		set(&h, rank, score)
		byID[h.ChunkID] = &h
	}
	return rows.Err()
}

// selectContext marks the chunks given to the answer model: in fused order,
// at most FinalK within the token budget, skipping evidence already
// contained in a selected chunk (overlapping split pieces and repeated
// quotations add nothing).
func selectContext(res *Result, q Query) {
	var chosen []*Hit
	for i := range res.Hits {
		h := &res.Hits[i]
		if len(chosen) == q.FinalK {
			break
		}
		dup := false
		for _, c := range chosen {
			if c.ContentHash == h.ContentHash || strings.Contains(c.Evidence, h.Evidence) {
				dup = true
				break
			}
		}
		if dup {
			res.Deduplicated++
			continue
		}
		if res.ContextTokens+h.Tokens > q.ContextTokens && len(chosen) > 0 {
			continue // a smaller later chunk may still fit
		}
		h.InContext = true
		res.ContextTokens += h.Tokens
		chosen = append(chosen, h)
	}
}

// Context returns the chunks selected for the answer, in fused order.
func (r Result) Context() []Hit {
	var out []Hit
	for _, h := range r.Hits {
		if h.InContext {
			out = append(out, h)
		}
	}
	return out
}

// snippet shortens text to at most n bytes at a word boundary.
func snippet(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	if i := strings.LastIndexByte(s[:cut], ' '); i > n/2 {
		cut = i
	}
	return s[:cut] + "…"
}
