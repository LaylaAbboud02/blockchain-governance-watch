package extract

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/chunk"
)

// Stratum is a share of the pilot sample.
type Stratum struct {
	Name, Site, Provenance string
	Quotes                 bool // only chunks containing a forum quotation
	Count                  int
}

// DefaultStrata per configuration: 20 chunks covering BIP text, Forkcast
// AI summaries and transcripts, forum posts and forum quotations.
var DefaultStrata = []Stratum{
	{Name: "bip-spec", Site: "bips", Provenance: "spec_text", Count: 6},
	{Name: "forkcast-summary", Site: "forkcast", Provenance: "editorial_ai", Count: 4},
	{Name: "forkcast-transcript", Site: "forkcast", Provenance: "transcript_machine", Count: 4},
	{Name: "forum-post", Site: "bitcointalk", Provenance: "forum_post", Count: 4},
	{Name: "forum-quote", Site: "bitcointalk", Quotes: true, Count: 2},
}

// SampleVersions returns the versions of the embedding pilot sample: per
// site, the first limit eligible versions in URL-hash order (as
// "aictl index -limit N -sample").
func SampleVersions(ctx context.Context, pool *pgxpool.Pool, limit int) ([]int64, error) {
	rows, err := pool.Query(ctx, `
		WITH latest AS (
			SELECT DISTINCT ON (p.id) v.id, p.site, p.url, p.id AS page_id FROM pages p JOIN document_versions v ON v.page_id = p.id
			WHERE p.removed_at IS NULL AND p.site IN ('bips', 'bitcointalk', 'forkcast') ORDER BY p.id, v.version DESC),
		ranked AS (SELECT id, row_number() OVER (PARTITION BY site ORDER BY md5(url), page_id) AS n FROM latest)
		SELECT id FROM ranked WHERE n <= $1 ORDER BY id`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// BuildSample picks a deterministic, stratified sample of content chunks of
// at most maxTokens from the given versions, for each configuration, with
// empty expected edges for hand annotation.
func BuildSample(ctx context.Context, pool *pgxpool.Pool, versions []int64, configs []string, strata []Stratum, maxTokens int) (Sample, error) {
	type cand struct {
		item SampleItem
		sort string
	}
	s := Sample{Status: "draft: expected edges to be written and reviewed by hand before the pilot"}
	seenText := map[string]bool{}
	for _, name := range configs {
		cfg, ok := chunk.ConfigByName(name)
		if !ok {
			return s, fmt.Errorf("unknown configuration %q", name)
		}
		byStratum := map[string][]cand{}
		for _, id := range versions {
			v, err := loadVersion(ctx, pool, id)
			if err != nil {
				return s, err
			}
			for _, c := range chunk.Split(chunk.Doc{Site: v.site, URL: v.url, Title: v.title, Blocks: v.blocks, Fields: v.fields}, cfg) {
				if c.Kind != "content" || c.Tokens > maxTokens {
					continue
				}
				quotes := slices.ContainsFunc(c.Spans, func(sp chunk.Span) bool { return sp.Kind == "forum_quote" })
				for _, st := range strata {
					if st.Site != v.site || (st.Provenance != "" && st.Provenance != c.Provenance) || (st.Quotes && !quotes) || (!st.Quotes && quotes && st.Site == "bitcointalk") {
						continue
					}
					h := sha256.Sum256([]byte(name + c.ContentHash()))
					byStratum[st.Name] = append(byStratum[st.Name], cand{sort: hex.EncodeToString(h[:]), item: SampleItem{
						Ref: ChunkRef{VersionID: id, Config: name, Chunker: chunk.Version, Ord: c.Ord, ContentHash: c.ContentHash()},
						URL: v.url, Site: v.site, Provenance: c.Provenance, HeadingPath: c.HeadingPath, Tokens: c.Tokens,
						Evidence: c.Evidence, Expected: []ExpectedEdge{}, Notes: st.Name}})
					break
				}
			}
		}
		for _, st := range strata {
			cs := byStratum[st.Name]
			sort.Slice(cs, func(i, j int) bool { return cs[i].sort < cs[j].sort })
			n := 0
			for _, c := range cs {
				if n == st.Count {
					break
				}
				if seenText[c.item.Evidence] {
					continue // the same text in both configurations is annotated once
				}
				seenText[c.item.Evidence] = true
				c.item.ID = fmt.Sprintf("X%s%02d", name, len(s.Items)+1)
				s.Items = append(s.Items, c.item)
				n++
			}
		}
	}
	return s, nil
}

// MarshalSample formats a sample for review.
func MarshalSample(s Sample) ([]byte, error) { return json.MarshalIndent(s, "", "  ") }
