package index

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/chunk"
)

// Scope selects what to plan.
type Scope struct {
	Sites      []string // empty: all production sites
	Configs    []string // "A", "B"
	VersionIDs []int64  // empty: every eligible version; else only these (still eligible ones)
	Limit      int      // at most this many versions per site (0: no limit)
	// Sample picks the Limit versions per site in a deterministic,
	// URL-hash order instead of page order: a spread, reproducible subset.
	Sample bool
}

// PlanRow sums one site and configuration.
type PlanRow struct {
	Site, Config    string
	Documents       int
	ToIndex         int // versions with missing chunks or embeddings
	Chunks          int
	ChunkTokens     int
	UncachedTexts   int // distinct embedding inputs with no vector yet
	UncachedTokens  int
	EstimatedUSD    float64
	Flags           map[string]int
	Unembeddable    int
	MaxChunkTokens  int
	MetadataChunks  int
	ContentChunks   int
	ProvenanceCount map[string]int
}

// Plan is a dry run: counts, token estimates and cost, and the jobs that
// executing it would submit. Nothing is written.
type Plan struct {
	Space    string
	Rows     []PlanRow
	Total    PlanRow
	Payloads []Payload
}

// BuildPlan chunks the selected versions in memory and compares them with
// the stored chunks and the embedding cache.
func BuildPlan(ctx context.Context, pool *pgxpool.Pool, cfg ai.Config, s Scope) (Plan, error) {
	plan := Plan{Space: cfg.EmbeddingSpace()}
	var configs []chunk.Config
	for _, name := range s.Configs {
		c, ok := chunk.ConfigByName(name)
		if !ok {
			return plan, fmt.Errorf("unknown chunk configuration %q (A or B)", name)
		}
		configs = append(configs, c)
	}
	ids, err := Eligible(ctx, pool, s.Sites)
	if err != nil {
		return plan, err
	}
	if len(s.VersionIDs) > 0 {
		want := map[int64]bool{}
		for _, id := range s.VersionIDs {
			want[id] = true
		}
		var kept []int64
		for _, id := range ids {
			if want[id] {
				kept = append(kept, id)
			}
		}
		if len(kept) != len(s.VersionIDs) {
			return plan, fmt.Errorf("%d of %d requested versions are not eligible (latest, not removed, production site)", len(s.VersionIDs)-len(kept), len(s.VersionIDs))
		}
		ids = kept
	}
	cached, err := cachedHashes(ctx, pool, plan.Space)
	if err != nil {
		return plan, err
	}
	stored, err := storedVersions(ctx, pool)
	if err != nil {
		return plan, err
	}
	rows, err := pool.Query(ctx, `SELECT v.id, p.site, p.url, v.title, v.blocks, v.fields
		FROM document_versions v JOIN pages p ON p.id = v.page_id WHERE v.id = ANY($1)
		ORDER BY p.site, CASE WHEN $2 THEN md5(p.url) END, p.id`, ids, s.Sample)
	if err != nil {
		return plan, err
	}
	defer rows.Close()
	bySite := map[string]map[string]*PlanRow{}
	perSite := map[string]int{}
	seen := map[string]bool{} // embedding hashes already counted as uncached
	for rows.Next() {
		var id int64
		var d chunk.Doc
		var blocks, fields []byte
		if err := rows.Scan(&id, &d.Site, &d.URL, &d.Title, &blocks, &fields); err != nil {
			return plan, err
		}
		if s.Limit > 0 && perSite[d.Site] >= s.Limit {
			continue
		}
		perSite[d.Site]++
		if err := json.Unmarshal(blocks, &d.Blocks); err != nil {
			return plan, err
		}
		if err := json.Unmarshal(fields, &d.Fields); err != nil {
			return plan, err
		}
		for _, c := range configs {
			if bySite[d.Site] == nil {
				bySite[d.Site] = map[string]*PlanRow{}
			}
			r := bySite[d.Site][c.Name]
			if r == nil {
				r = &PlanRow{Site: d.Site, Config: c.Name, Flags: map[string]int{}, ProvenanceCount: map[string]int{}}
				bySite[d.Site][c.Name] = r
			}
			r.Documents++
			needs := !stored[fmt.Sprintf("%d/%s", id, c.Name)]
			for _, ch := range chunk.Split(d, c) {
				r.Chunks++
				r.ChunkTokens += ch.Tokens
				r.MaxChunkTokens = max(r.MaxChunkTokens, ch.Tokens)
				r.ProvenanceCount[ch.Provenance]++
				if ch.Kind == "metadata" {
					r.MetadataChunks++
				} else {
					r.ContentChunks++
				}
				for _, f := range ch.Flags {
					r.Flags[f]++
				}
				if ch.Tokens > cfg.EmbedMaxTokens*9/10 {
					r.Unembeddable++
					continue
				}
				h := ch.EmbeddingHash()
				if cached[h] {
					continue
				}
				needs = true
				if !seen[h] {
					seen[h] = true
					r.UncachedTexts++
					r.UncachedTokens += ch.Tokens
				}
			}
			if needs {
				r.ToIndex++
				plan.Payloads = append(plan.Payloads, Payload{VersionID: id, Config: c.Name, Space: plan.Space, Chunker: chunk.Version})
			}
		}
	}
	if err := rows.Err(); err != nil {
		return plan, err
	}
	plan.Total = PlanRow{Site: "total", Flags: map[string]int{}, ProvenanceCount: map[string]int{}}
	for _, m := range bySite {
		for _, r := range m {
			r.EstimatedUSD = cfg.Embed.CostUSD(r.UncachedTokens, 0)
			plan.Rows = append(plan.Rows, *r)
			t := &plan.Total
			t.Documents += r.Documents
			t.ToIndex += r.ToIndex
			t.Chunks += r.Chunks
			t.ChunkTokens += r.ChunkTokens
			t.UncachedTexts += r.UncachedTexts
			t.UncachedTokens += r.UncachedTokens
			t.EstimatedUSD += r.EstimatedUSD
			t.Unembeddable += r.Unembeddable
			t.MetadataChunks += r.MetadataChunks
			t.ContentChunks += r.ContentChunks
			t.MaxChunkTokens = max(t.MaxChunkTokens, r.MaxChunkTokens)
			for k, v := range r.Flags {
				t.Flags[k] += v
			}
			for k, v := range r.ProvenanceCount {
				t.ProvenanceCount[k] += v
			}
		}
	}
	// All jobs of one configuration first: jobs of both configurations for
	// the same version, run concurrently, would embed their shared texts
	// twice before either is cached.
	sort.SliceStable(plan.Payloads, func(i, j int) bool { return plan.Payloads[i].Config < plan.Payloads[j].Config })
	sort.Slice(plan.Rows, func(i, j int) bool {
		if plan.Rows[i].Config != plan.Rows[j].Config {
			return plan.Rows[i].Config < plan.Rows[j].Config
		}
		return plan.Rows[i].Site < plan.Rows[j].Site
	})
	return plan, nil
}

func cachedHashes(ctx context.Context, pool *pgxpool.Pool, space string) (map[string]bool, error) {
	rows, err := pool.Query(ctx, `SELECT text_hash FROM embeddings WHERE space = $1`, space)
	if err != nil {
		return nil, err
	}
	hashes, err := pgx.CollectRows(rows, pgx.RowTo[string])
	out := make(map[string]bool, len(hashes))
	for _, h := range hashes {
		out[h] = true
	}
	return out, err
}

func storedVersions(ctx context.Context, pool *pgxpool.Pool) (map[string]bool, error) {
	rows, err := pool.Query(ctx, `SELECT DISTINCT document_version_id || '/' || chunk_config FROM chunks WHERE chunker_version = $1`, chunk.Version)
	if err != nil {
		return nil, err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	out := make(map[string]bool, len(keys))
	for _, k := range keys {
		out[k] = true
	}
	return out, err
}

// Submit submits one indexing job per payload (idempotent by dedupe key). A
// previously failed or canceled job for the same work is reset and queued
// again. It returns how many jobs were created and how many were reset.
func Submit(ctx context.Context, r *aijobs.Runner, payloads []Payload, maxAttempts int, by string) (created, reset int, err error) {
	for _, p := range payloads {
		id, isNew, err := r.Submit(ctx, aijobs.NewJob{Kind: JobKind, Queue: aijobs.QueueIndex, Payload: p,
			MaxAttempts: maxAttempts, DedupeKey: DedupeKey(p), CreatedBy: by})
		if err != nil {
			return created, reset, err
		}
		if isNew {
			created++
			continue
		}
		ok, err := r.Store.Reset(ctx, id)
		if err != nil {
			return created, reset, err
		}
		if ok {
			// The old task may still be archived under the same task ID, which
			// would make the new enqueue a silent no-op.
			if err := r.Inspector.DeleteTask(aijobs.QueueIndex, aijobs.TaskID(id)); err != nil &&
				!errors.Is(err, asynq.ErrTaskNotFound) && !errors.Is(err, asynq.ErrQueueNotFound) {
				return created, reset, fmt.Errorf("removing the old task of job %d: %w", id, err)
			}
			j, err := r.Store.Get(ctx, id)
			if err != nil {
				return created, reset, err
			}
			if err := r.Enqueue(ctx, j); err != nil {
				return created, reset, err
			}
			reset++
		}
	}
	return created, reset, nil
}
