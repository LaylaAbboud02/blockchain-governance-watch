// Package index chunks and embeds document versions (D-95): only the latest
// non-removed version of each page of the production sites, one job per
// version, configuration and embedding space. Chunks are written once per
// (version, configuration, chunker version); embeddings are cached by
// embedding space and the hash of the exact input text, so unchanged text is
// never embedded twice, across versions and configurations.
package index

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/chunk"
)

// Sites are the production sites that are indexed; synthetic fixtures and
// test sites never are.
var Sites = []string{"bips", "bitcointalk", "forkcast"}

// JobKind is the AI job kind that indexes one version.
const JobKind = "index_version"

// Payload is the body of an indexing job.
type Payload struct {
	VersionID int64  `json:"version_id"`
	Config    string `json:"config"`
	Space     string `json:"space"`
	// Chunker is the chunker version the job was planned for; a worker
	// running another chunker refuses the job instead of indexing it with
	// different chunks and reporting success.
	Chunker int `json:"chunker_version"`
}

// Result is what one indexing job did.
type Result struct {
	Skipped      string  `json:"skipped,omitempty"` // "obsolete" when the version is no longer current
	Chunks       int     `json:"chunks"`
	NewChunks    int     `json:"new_chunks"`
	Embedded     int     `json:"embedded"`
	CacheHits    int     `json:"cache_hits"`
	Unembeddable int     `json:"unembeddable"`
	Bounded      int     `json:"bounded_inputs"` // inputs cut by ai.BoundEmbeddingInput
	InputTokens  int     `json:"input_tokens"`
	CostUSD      float64 `json:"cost_usd"`
}

// Indexer indexes versions.
type Indexer struct {
	Pool     *pgxpool.Pool
	Provider ai.Provider
	Ledger   *aijobs.Ledger
	Cfg      ai.Config
	Logger   *slog.Logger
	// ClaimWait is how long a job waits for texts another job is embedding
	// before it retries later (default 30 s).
	ClaimWait time.Duration
}

// Version is one stored document version with its page.
type Version struct {
	ID, PageID          int64
	Site, URL           string
	Latest, PageRemoved bool
	Doc                 chunk.Doc
}

func (ix *Indexer) loadVersion(ctx context.Context, id int64) (Version, error) {
	var v Version
	var blocks, fields []byte
	err := ix.Pool.QueryRow(ctx, `
		SELECT v.id, v.page_id, p.site, p.url, v.title, v.blocks, v.fields,
		       v.version = (SELECT max(version) FROM document_versions WHERE page_id = v.page_id),
		       p.removed_at IS NOT NULL
		FROM document_versions v JOIN pages p ON p.id = v.page_id WHERE v.id = $1`, id).
		Scan(&v.ID, &v.PageID, &v.Site, &v.URL, &v.Doc.Title, &blocks, &fields, &v.Latest, &v.PageRemoved)
	if err != nil {
		return v, fmt.Errorf("loading version %d: %w", id, err)
	}
	if err := json.Unmarshal(blocks, &v.Doc.Blocks); err != nil {
		return v, fmt.Errorf("decoding blocks of version %d: %w", id, err)
	}
	if err := json.Unmarshal(fields, &v.Doc.Fields); err != nil {
		return v, fmt.Errorf("decoding fields of version %d: %w", id, err)
	}
	v.Doc.Site, v.Doc.URL = v.Site, v.URL
	return v, nil
}

// Eligible returns the IDs of the latest version of every non-removed page
// of the given sites (DefaultSites when sites is empty).
func Eligible(ctx context.Context, pool *pgxpool.Pool, sites []string) ([]int64, error) {
	if len(sites) == 0 {
		var err error
		if sites, err = DefaultSites(ctx, pool); err != nil {
			return nil, err
		}
	}
	for _, s := range sites {
		if !Indexed(s) {
			return nil, fmt.Errorf("site %q is not indexed (production sites: %v)", s, Sites)
		}
		if s == DemoSite {
			if err := checkDemoDatabase(ctx, pool); err != nil {
				return nil, err
			}
		}
	}
	rows, err := pool.Query(ctx, `
		SELECT DISTINCT ON (p.id) v.id FROM pages p JOIN document_versions v ON v.page_id = p.id
		WHERE p.removed_at IS NULL AND p.site = ANY($1) ORDER BY p.id, v.version DESC`, sites)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

func isProductionSite(s string) bool {
	for _, x := range Sites {
		if x == s {
			return true
		}
	}
	return false
}

// writeChunks stores the chunks of a version once; it returns how many rows
// were new.
func (ix *Indexer) writeChunks(ctx context.Context, v Version, cfg chunk.Config, chunks []chunk.Chunk) (int, error) {
	n := 0
	err := pgx.BeginFunc(ctx, ix.Pool, func(tx pgx.Tx) error {
		for _, c := range chunks {
			spans, err := json.Marshal(c.Spans)
			if err != nil {
				return err
			}
			var bs, be *int
			if c.BlockStart >= 0 {
				bs, be = &c.BlockStart, &c.BlockEnd
			}
			flags := c.Flags
			if flags == nil {
				flags = []string{}
			}
			tag, err := tx.Exec(ctx, `INSERT INTO chunks (document_version_id, page_id, site, url, chunk_config, chunker_version,
				ord, kind, provenance, heading_path, block_start, block_end, source_spans, context_text, evidence_text,
				embedding_text, content_hash, embedding_hash, token_estimate, flags)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)
				ON CONFLICT (document_version_id, chunk_config, chunker_version, ord) DO NOTHING`,
				v.ID, v.PageID, v.Site, v.URL, cfg.Name, chunk.Version, c.Ord, c.Kind, c.Provenance, c.HeadingPath,
				bs, be, spans, c.Context, c.Evidence, c.Embedding, c.ContentHash(), c.EmbeddingHash(), c.Tokens, flags)
			if err != nil {
				return fmt.Errorf("storing chunk %d of version %d: %w", c.Ord, v.ID, err)
			}
			n += int(tag.RowsAffected())
		}
		return nil
	})
	return n, err
}

type pending struct {
	hash, text string
	tokens     int
}

// missingEmbeddings returns the distinct embedding inputs of a version's
// chunks that have no vector in space yet.
func (ix *Indexer) missingEmbeddings(ctx context.Context, versionID int64, cfg string, space string) (missing []pending, total int, err error) {
	rows, err := ix.Pool.Query(ctx, `
		SELECT c.embedding_hash, min(c.embedding_text), max(c.token_estimate), bool_or(e.text_hash IS NULL)
		FROM chunks c LEFT JOIN embeddings e ON e.space = $4 AND e.text_hash = c.embedding_hash
		WHERE c.document_version_id = $1 AND c.chunk_config = $2 AND c.chunker_version = $3
		GROUP BY c.embedding_hash ORDER BY min(c.ord)`, versionID, cfg, chunk.Version, space)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var p pending
		var miss bool
		if err := rows.Scan(&p.hash, &p.text, &p.tokens, &miss); err != nil {
			return nil, 0, err
		}
		total++
		if miss {
			missing = append(missing, p)
		}
	}
	return missing, total, rows.Err()
}

// IndexVersion chunks one version (if not yet chunked) and embeds its
// uncached chunk texts. It is idempotent.
func (ix *Indexer) IndexVersion(ctx context.Context, jobID int64, p Payload, prog *aijobs.Progress) (Result, error) {
	var res Result
	cfg, ok := chunk.ConfigByName(p.Config)
	if !ok {
		return res, &ai.Error{Class: ai.ClassInvalid, Message: fmt.Sprintf("unknown chunk configuration %q", p.Config)}
	}
	if p.Chunker != chunk.Version {
		return res, &ai.Error{Class: ai.ClassInvalid,
			Message: fmt.Sprintf("job is for chunker version %d, this worker runs version %d: deploy one version and resubmit", p.Chunker, chunk.Version)}
	}
	if p.Space != ix.Cfg.EmbeddingSpace() {
		return res, &ai.Error{Class: ai.ClassInvalid,
			Message: fmt.Sprintf("job is for embedding space %q, this worker embeds %q", p.Space, ix.Cfg.EmbeddingSpace())}
	}
	v, err := ix.loadVersion(ctx, p.VersionID)
	if err != nil {
		return res, err
	}
	if !v.Latest || v.PageRemoved || !Indexed(v.Site) {
		res.Skipped = "obsolete"
		return res, nil
	}
	chunks := chunk.Split(v.Doc, cfg)
	res.Chunks = len(chunks)
	if res.NewChunks, err = ix.writeChunks(ctx, v, cfg, chunks); err != nil {
		return res, err
	}
	emit(ctx, prog, "chunked", map[string]int{"chunks": res.Chunks, "new": res.NewChunks})

	missing, total, err := ix.missingEmbeddings(ctx, v.ID, cfg.Name, p.Space)
	if err != nil {
		return res, err
	}
	res.CacheHits = total - len(missing)
	var batch []pending
	batchTokens := 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		if prog != nil {
			if err := prog.CheckCanceled(ctx); err != nil {
				return err
			}
		}
		n, tokens, cost, err := ix.embedBatch(ctx, jobID, p.Space, batch)
		res.Embedded += n
		res.InputTokens += tokens
		res.CostUSD += cost
		batch, batchTokens = nil, 0
		if err != nil {
			return err
		}
		emit(ctx, prog, "embedded", map[string]int{"done": res.Embedded, "missing": len(missing)})
		return nil
	}
	for _, m := range missing {
		if m.tokens > ix.Cfg.EmbedMaxTokens*9/10 {
			res.Unembeddable++ // never sent: above the model's input limit
			ix.Logger.Warn("chunk above the embedding input limit", "version_id", v.ID, "tokens", m.tokens)
			continue
		}
		if text, cut := ai.BoundEmbeddingInput(m.text, ix.Cfg.EmbedMaxTokens*9/10); cut {
			res.Bounded++
			ix.Logger.Warn("dense embedding input bounded", "version_id", v.ID, "bytes", len(m.text), "sent_bytes", len(text))
			m.text, m.tokens = text, max(ai.EstimateTokens(text), len(text)/2) // the bound, for reservations
		}
		if len(batch) == ix.Cfg.EmbedBatch || batchTokens+m.tokens > 100_000 {
			if err := flush(); err != nil {
				return res, err
			}
		}
		batch = append(batch, m)
		batchTokens += m.tokens
	}
	if err := flush(); err != nil {
		return res, err
	}
	// Texts skipped because another job was embedding them: wait briefly,
	// then retry the job after the other job's claims expire at the latest
	// (a crashed job's claims block for at most claimTTL).
	wait := ix.ClaimWait
	if wait <= 0 {
		wait = 30 * time.Second
	}
	deadline := time.Now().Add(wait)
	for {
		left, _, err := ix.missingEmbeddings(ctx, v.ID, cfg.Name, p.Space)
		if err != nil {
			return res, err
		}
		var hashes []string
		for _, m := range left {
			if m.tokens <= ix.Cfg.EmbedMaxTokens*9/10 {
				hashes = append(hashes, m.hash)
			}
		}
		if len(hashes) == 0 {
			return res, nil
		}
		if time.Now().After(deadline) {
			var secs float64
			if err := ix.Pool.QueryRow(ctx, `SELECT coalesce(extract(epoch FROM max(claimed_until) - now()), 0)::float8
				FROM embedding_claims WHERE space = $1 AND text_hash = ANY($2)`, p.Space, hashes).Scan(&secs); err != nil {
				return res, err
			}
			remaining := time.Duration(secs * float64(time.Second))
			return res, &ai.Error{Class: ai.ClassRetryable, RetryAfter: max(remaining, 0) + time.Second,
				Message: fmt.Sprintf("%d texts are being embedded by another job (claims expire within %s)", len(hashes), remaining.Round(time.Second))}
		}
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// claimTTL bounds how long a claim blocks other jobs if its job crashed. It
// must exceed the longest provider call (openrouter.RequestTimeout, 2 min),
// so a live call never loses its claim; a test enforces it.
const claimTTL = 5 * time.Minute

// claim returns the texts of batch this job now holds: new claims and
// expired ones (a crashed job's).
func (ix *Indexer) claim(ctx context.Context, space string, batch []pending) ([]pending, error) {
	hashes := make([]string, len(batch))
	for i, b := range batch {
		hashes[i] = b.hash
	}
	rows, err := ix.Pool.Query(ctx, `
		INSERT INTO embedding_claims (space, text_hash, claimed_until)
		SELECT $1, h, now() + $3::interval FROM unnest($2::text[]) h
		ON CONFLICT (space, text_hash) DO UPDATE SET claimed_until = EXCLUDED.claimed_until
		WHERE embedding_claims.claimed_until < now()
		RETURNING text_hash`, space, hashes, claimTTL.String())
	if err != nil {
		return nil, err
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	mine := make(map[string]bool, len(got))
	for _, h := range got {
		mine[h] = true
	}
	out := batch[:0:0]
	for _, b := range batch {
		if mine[b.hash] {
			out = append(out, b)
		}
	}
	return out, nil
}

// release drops this job's claims (after the vectors were stored or the call failed).
func (ix *Indexer) release(ctx context.Context, space string, batch []pending) {
	hashes := make([]string, len(batch))
	for i, b := range batch {
		hashes[i] = b.hash
	}
	if _, err := ix.Pool.Exec(ctx, `DELETE FROM embedding_claims WHERE space = $1 AND text_hash = ANY($2)`, space, hashes); err != nil {
		ix.Logger.Warn("releasing embedding claims failed; they expire on their own", "error", err)
	}
}

func emit(ctx context.Context, prog *aijobs.Progress, kind string, data any) {
	if prog != nil {
		_ = prog.Emit(ctx, kind, data) // progress is best effort
	}
}

// embedBatch reserves the estimated cost, embeds a batch, validates and
// stores the vectors, and settles the usage.
func (ix *Indexer) embedBatch(ctx context.Context, jobID int64, space string, batch []pending) (n, tokens int, cost float64, err error) {
	// Claim the texts first (embedding_claims): a text another job is
	// embedding right now is skipped, and this job waits for it at the end.
	// After claiming, the cache is checked again, so concurrent jobs never
	// pay for the same text twice. No connection is held during the call.
	if batch, err = ix.claim(ctx, space, batch); err != nil || len(batch) == 0 {
		return 0, 0, 0, err
	}
	defer ix.release(context.WithoutCancel(ctx), space, batch)
	if batch, err = ix.stillMissing(ctx, space, batch); err != nil || len(batch) == 0 {
		return 0, 0, 0, err
	}
	inputs := make([]string, len(batch))
	est := 0
	for i, b := range batch {
		inputs[i] = b.text
		est += b.tokens
	}
	// 25% headroom over the token estimate until it is calibrated.
	estimate := ix.Cfg.Embed.CostUSD(est*5/4, 0)
	r, err := ix.Ledger.Reserve(ctx, jobID, "embed", ix.Provider.Name(), ix.Cfg.Embed.Model, estimate)
	if err != nil {
		return 0, 0, 0, err
	}
	resp, err := ix.Provider.Embed(ctx, ai.EmbedRequest{Model: ix.Cfg.Embed.Model, Route: ix.Cfg.Embed.Route, Inputs: inputs, Dimensions: ix.Cfg.EmbedDims})
	if err != nil {
		var e *ai.Error
		if errors.As(err, &e) && (e.Class == ai.ClassInvalid || e.Class == ai.ClassAuth || e.Class == ai.ClassBudget) && e.Status == 0 {
			_ = ix.Ledger.Release(context.WithoutCancel(ctx), r, aijobs.ReleaseNotSent) // rejected before sending
		} else {
			// Released only when certainly unbilled (HTTP 429); otherwise a
			// served but rejected response carries its usage, or the
			// estimate is kept.
			_ = ix.Ledger.SettleFailed(context.WithoutCancel(ctx), r, err, ix.Cfg.Embed)
		}
		return 0, 0, 0, err
	}
	if err := ix.Ledger.Settle(context.WithoutCancel(ctx), r, resp.Billed(ix.Cfg.Embed), 1); err != nil {
		return 0, 0, 0, err
	}
	cost = resp.Usage.CostUSD
	if !resp.Usage.CostReported {
		cost = estimate
	}
	if len(resp.Vectors) != len(batch) {
		return 0, resp.Usage.InputTokens, cost, &ai.Error{Class: ai.ClassBadResponse, Err: ai.ErrNoVectors}
	}
	err = pgx.BeginFunc(ctx, ix.Pool, func(tx pgx.Tx) error {
		for i, b := range batch {
			vec, err := ai.FormatVector(resp.Vectors[i], ix.Cfg.EmbedDims)
			if err != nil {
				return &ai.Error{Class: ai.ClassBadResponse, Err: err}
			}
			if _, err := tx.Exec(ctx, `INSERT INTO embeddings (space, text_hash, dims, embedding, input_tokens)
				VALUES ($1, $2, $3, $4::vector, $5) ON CONFLICT (space, text_hash) DO NOTHING`,
				space, b.hash, ix.Cfg.EmbedDims, vec, b.tokens); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, resp.Usage.InputTokens, cost, err
	}
	return len(batch), resp.Usage.InputTokens, cost, nil
}

// Handler is the aijobs handler of indexing jobs.
func (ix *Indexer) Handler() aijobs.Handler {
	return func(ctx context.Context, job aijobs.Job, prog *aijobs.Progress) (any, error) {
		var p Payload
		if err := json.Unmarshal(job.Payload, &p); err != nil {
			return nil, &ai.Error{Class: ai.ClassInvalid, Err: fmt.Errorf("decoding payload: %w", err)}
		}
		return ix.IndexVersion(ctx, job.ID, p, prog)
	}
}

// DedupeKey identifies one indexing job.
func DedupeKey(p Payload) string {
	return fmt.Sprintf("%s:v%d:%s:c%d:%s", JobKind, p.VersionID, p.Config, chunk.Version, p.Space)
}

// stillMissing drops the texts that now have a vector in space.
func (ix *Indexer) stillMissing(ctx context.Context, space string, batch []pending) ([]pending, error) {
	hashes := make([]string, len(batch))
	for i, b := range batch {
		hashes[i] = b.hash
	}
	rows, err := ix.Pool.Query(ctx, `SELECT text_hash FROM embeddings WHERE space = $1 AND text_hash = ANY($2)`, space, hashes)
	if err != nil {
		return nil, err
	}
	have, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	done := make(map[string]bool, len(have))
	for _, h := range have {
		done[h] = true
	}
	out := batch[:0:0]
	for _, b := range batch {
		if !done[b.hash] {
			out = append(out, b)
		}
	}
	return out, nil
}
