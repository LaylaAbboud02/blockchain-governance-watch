package graph

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/chunk"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/extract"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/index"
)

// JobKind is the AI job that extracts one document version into the graph.
const JobKind = "graph_extract"

// Config is the chunking configuration the graph is extracted from (D-99).
const Config = "B"

// Payload is the body of an extraction job. Model, prompt and chunker are
// fixed when the job is planned; a worker running another refuses the job.
type Payload struct {
	VersionID int64  `json:"version_id"`
	Config    string `json:"config"`
	Chunker   int    `json:"chunker_version"`
	Model     string `json:"model"`
	Prompt    string `json:"prompt_version"`
	// Policy is the production filtering policy of model edges (D-102).
	Policy string `json:"policy,omitempty"`
	// Deterministic writes only structured and mention edges, without any
	// model response (no call, no cache lookup); it never replaces a
	// version's graph that already holds model evidence.
	Deterministic bool `json:"deterministic,omitempty"`
}

// DedupeKey identifies one extraction job.
func DedupeKey(p Payload) string {
	if p.Deterministic {
		return fmt.Sprintf("%s:v%d:%s:c%d:deterministic", JobKind, p.VersionID, p.Config, p.Chunker)
	}
	return fmt.Sprintf("%s:v%d:%s:c%d:%s:%s:%s", JobKind, p.VersionID, p.Config, p.Chunker, p.Model, p.Prompt, p.Policy)
}

// Result is what one extraction job did.
type Result struct {
	Skipped       string `json:"skipped,omitempty"` // "obsolete" (no longer current) or "enriched" (deterministic pass over model evidence)
	Deterministic bool   `json:"deterministic,omitempty"`
	Policy        string `json:"policy,omitempty"`
	// PolicyDropped counts validated model edges the policy left out, by reason.
	PolicyDropped map[string]int `json:"policy_dropped,omitempty"`
	Chunks        int            `json:"content_chunks"`
	ModelCalls    int            `json:"model_calls"`
	CacheHits     int            `json:"cache_hits"`
	Truncated     int            `json:"truncated"`      // responses cut at the output cap (no edges used)
	SchemaInvalid int            `json:"schema_invalid"` // responses that are not valid JSON for the schema
	Rejected      int            `json:"rejected_edges"` // model edges rejected by validation
	Structured    int            `json:"structured_edges"`
	Mentions      int            `json:"mention_edges"`
	ModelEdges    int            `json:"model_edges"`
	InputTokens   int            `json:"input_tokens"`
	OutputTokens  int            `json:"output_tokens"`
	CostUSD       float64        `json:"cost_usd"`
	Write         WriteStats     `json:"write"`
}

// Extractor runs extraction jobs.
type Extractor struct {
	Pool     *pgxpool.Pool
	Provider ai.Provider
	Ledger   *aijobs.Ledger
	Cfg      ai.Config
	Logger   *slog.Logger
	// CacheOnly makes a missing cached response an error (ErrCacheMiss)
	// instead of a model call: identity rebuilds never spend.
	CacheOnly bool
}

// Handler is the aijobs handler of extraction jobs.
func (x *Extractor) Handler() aijobs.Handler {
	return func(ctx context.Context, job aijobs.Job, prog *aijobs.Progress) (any, error) {
		var p Payload
		if err := json.Unmarshal(job.Payload, &p); err != nil {
			return nil, &ai.Error{Class: ai.ClassInvalid, Err: fmt.Errorf("decoding payload: %w", err)}
		}
		return x.ExtractVersion(ctx, job.ID, p, prog)
	}
}

// storedChunk is a chunk row of the version.
type storedChunk struct {
	id          int64
	kind        string
	provenance  string
	headingPath []string
	evidence    string
	contentHash string
	spans       []chunk.Span
}

// ExtractVersion extracts one version: structured edges from its fields,
// numbered-proposal mentions and model edges from its stored chunks; each
// model response is cached by its exact input before the next call, so a
// retried job pays only for the chunks it had not finished. The graph is
// written once, at the end, in one transaction.
func (x *Extractor) ExtractVersion(ctx context.Context, jobID int64, p Payload, prog *aijobs.Progress) (Result, error) {
	var res Result
	switch {
	case p.Config != Config:
		return res, &ai.Error{Class: ai.ClassInvalid, Message: fmt.Sprintf("the graph is extracted from configuration %s, not %q", Config, p.Config)}
	case p.Chunker != chunk.Version:
		return res, &ai.Error{Class: ai.ClassInvalid, Message: fmt.Sprintf("job is for chunker %d, this worker runs %d", p.Chunker, chunk.Version)}
	case !p.Deterministic && p.Policy != PolicyVersion:
		return res, &ai.Error{Class: ai.ClassInvalid, Message: fmt.Sprintf("job is for policy %q, this worker applies %s", p.Policy, PolicyVersion)}
	case !p.Deterministic && (p.Model != x.Cfg.Extract.Model || p.Prompt != extract.PromptVersion):
		return res, &ai.Error{Class: ai.ClassInvalid, Message: fmt.Sprintf("job is for %s/%s, this worker extracts with %s/%s",
			p.Model, p.Prompt, x.Cfg.Extract.Model, extract.PromptVersion)}
	}
	v, err := loadVersion(ctx, x.Pool, p.VersionID)
	if err != nil {
		return res, err
	}
	if !v.latest || v.removed || !productionSite(v.site) {
		res.Skipped = "obsolete"
		return res, nil
	}
	chunks, err := loadChunks(ctx, x.Pool, v.id, p.Config)
	if err != nil {
		return res, err
	}
	if len(chunks) == 0 {
		return res, &ai.Error{Class: ai.ClassInvalid, Message: fmt.Sprintf("version %d has no stored configuration-%s chunks: index it first", v.id, p.Config)}
	}
	var pol Policy
	if p.Deterministic {
		res.Deterministic = true
	} else {
		if pol, err = LoadPolicy(ctx, x.Pool); err != nil {
			return res, err
		}
		res.Policy, res.PolicyDropped = pol.Version, map[string]int{}
	}
	docKey := extract.DocumentKey(v.site, v.url, v.fields)
	g := VersionGraph{PageID: v.pageID, VersionID: v.id, URL: v.url, DeterministicOnly: p.Deterministic}
	g.Doc, g.DocProps = DocNode(v.site, docKey, v.title, v.fields)
	docDate := documentDate(v.site, v.fields)

	for _, e := range extract.FromDocument(v.site, v.url, v.title, v.fields, v.blocks) {
		g.Evidence = append(g.Evidence, Evidence{Edge: e, Date: structuredDate(v, e, docDate)})
		res.Structured++
	}
	for _, sc := range chunks {
		if sc.kind != "content" {
			continue // metadata chunks restate the fields: structured edges cover them
		}
		res.Chunks++
		c := extract.Chunk{Site: v.site, URL: v.url, Title: v.title, HeadingPath: sc.headingPath, Provenance: sc.provenance,
			Evidence: sc.evidence, DocKey: docKey}
		for _, sp := range sc.spans {
			if sp.Kind == "forum_quote" {
				c.QuoteRanges = append(c.QuoteRanges, [2]int{sp.EvStart, sp.EvEnd})
			}
		}
		date := chunkDate(v.site, sc.headingPath, docDate)
		mentions := extract.Mentions(c)
		res.Mentions += len(mentions)
		if prog != nil {
			if err := prog.CheckCanceled(ctx); err != nil {
				return res, err
			}
		}
		if p.Deterministic {
			for _, e := range mentions {
				g.Evidence = append(g.Evidence, Evidence{Edge: e, ChunkID: sc.id, Date: date})
			}
			continue
		}
		cached, err := x.response(ctx, jobID, c, sc, &res)
		if err != nil {
			return res, err
		}
		var model, aliased []extract.Edge
		switch cached.finish {
		case "length":
			res.Truncated++
		default:
			r, err := extract.Validate(cached.response, c, docKey)
			if err != nil {
				res.SchemaInvalid++
				x.Logger.Warn("extraction response rejected", "version_id", v.id, "chunk_id", sc.id, "error", err)
				break
			}
			res.Rejected += len(r.Rejected)
			for _, rej := range r.Rejected {
				x.Logger.Info("extracted edge rejected", "version_id", v.id, "chunk_id", sc.id, "reason", rej.Reason)
			}
			var dropped map[string]int
			model, dropped = pol.Filter(r.Edges, v.site)
			for k, n := range dropped {
				res.PolicyDropped[k] += n
			}
			// Edges merged only by a reviewed upgrade alias keep their
			// evidence on the merged model edge (as before the alias).
			aliased, _ = pol.Filter(r.Aliased, v.site)
		}
		combined := extract.Combine(mentions, model)
		modelKeys := map[string]bool{}
		for _, e := range combined {
			if e.Method == extract.MethodModel {
				modelKeys[e.CanonicalKey()] = true
			}
		}
		for _, e := range aliased {
			if modelKeys[e.CanonicalKey()] {
				combined = append(combined, e)
			}
		}
		for _, e := range combined {
			ev := Evidence{Edge: e, ChunkID: sc.id, Date: date}
			if e.Method == extract.MethodModel {
				ev.ExtractionID, ev.Model, ev.Prompt = cached.id, p.Model, p.Prompt
				res.ModelEdges++
			}
			g.Evidence = append(g.Evidence, ev)
		}
	}
	res.Write, err = Write(ctx, x.Pool, g)
	if errors.Is(err, ErrObsolete) {
		res.Skipped = "obsolete"
		return res, nil
	}
	if errors.Is(err, ErrEnriched) {
		res.Skipped = "enriched"
		return res, nil
	}
	if err == nil && prog != nil {
		_ = prog.Emit(ctx, "written", res.Write)
	}
	return res, err
}

type cachedResponse struct {
	id       int64
	response string
	finish   string
}

// InputHash identifies a model input: the exact request messages.
func InputHash(msgs []ai.Message) string {
	h := sha256.New()
	for _, m := range msgs {
		_, _ = h.Write([]byte(m.Role + "\x00" + m.Content + "\x00")) // hash.Hash.Write never fails
	}
	return hex.EncodeToString(h.Sum(nil))
}

// response returns the cached model response for the chunk's exact input,
// calling the model (budgeted, paced by the provider wrapper) and caching
// the response on a miss.
func (x *Extractor) response(ctx context.Context, jobID int64, c extract.Chunk, sc storedChunk, res *Result) (cachedResponse, error) {
	msgs := extract.BuildMessages(c)
	hash := InputHash(msgs)
	model, prompt := x.Cfg.Extract.Model, extract.PromptVersion
	var r cachedResponse
	err := x.Pool.QueryRow(ctx, `SELECT id, response, finish_reason FROM graph_extractions WHERE input_hash = $1 AND model = $2 AND prompt_version = $3`,
		hash, model, prompt).Scan(&r.id, &r.response, &r.finish)
	if err == nil {
		res.CacheHits++
		return r, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return r, err
	}
	if x.CacheOnly {
		return r, fmt.Errorf("chunk %d: %w", sc.id, ErrCacheMiss)
	}
	in := 0
	for _, m := range msgs {
		in += ai.EstimateTokens(m.Content)
	}
	resv, err := x.Ledger.Reserve(ctx, jobID, "extract", x.Provider.Name(), model, x.Cfg.Extract.CostUSD(in*5/4, extract.MaxOutputTokens))
	if err != nil {
		return r, err
	}
	resp, err := x.Provider.Chat(ctx, extract.Request(x.Cfg, msgs))
	if err != nil {
		_ = x.Ledger.SettleFailed(context.WithoutCancel(ctx), resv, err, x.Cfg.Extract)
		return r, err
	}
	billed := resp.Billed(x.Cfg.Extract)
	if err := x.Ledger.Settle(context.WithoutCancel(ctx), resv, billed, 1); err != nil {
		return r, err
	}
	res.ModelCalls++
	res.InputTokens += resp.Usage.InputTokens
	res.OutputTokens += resp.Usage.OutputTokens
	res.CostUSD += billed.Usage.CostUSD
	finish := resp.FinishReason
	if finish == "" {
		finish = "unknown"
	}
	// A concurrent job may have cached the same input: keep the first row.
	if err := x.Pool.QueryRow(context.WithoutCancel(ctx), `
		WITH ins AS (INSERT INTO graph_extractions (input_hash, model, prompt_version, content_hash, response, finish_reason,
			input_tokens, output_tokens, cost_usd, job_id) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,nullif($10::bigint, 0))
			ON CONFLICT (input_hash, model, prompt_version) DO NOTHING RETURNING id, response, finish_reason)
		SELECT id, response, finish_reason FROM ins
		UNION ALL SELECT id, response, finish_reason FROM graph_extractions WHERE input_hash = $1 AND model = $2 AND prompt_version = $3
		LIMIT 1`, hash, model, prompt, sc.contentHash, resp.Content, finish, resp.Usage.InputTokens, resp.Usage.OutputTokens,
		billed.Usage.CostUSD, jobID).Scan(&r.id, &r.response, &r.finish); err != nil {
		return r, fmt.Errorf("caching the extraction of chunk %d: %w", sc.id, err)
	}
	return r, nil
}

type version struct {
	id, pageID       int64
	site, url, title string
	latest, removed  bool
	fields           map[string]any
	blocks           []document.Block
}

func loadVersion(ctx context.Context, pool *pgxpool.Pool, id int64) (version, error) {
	var v version
	var blocks, fields []byte
	err := pool.QueryRow(ctx, `
		SELECT v.id, v.page_id, p.site, p.url, v.title, v.blocks, v.fields,
		       v.version = (SELECT max(version) FROM document_versions WHERE page_id = v.page_id), p.removed_at IS NOT NULL
		FROM document_versions v JOIN pages p ON p.id = v.page_id WHERE v.id = $1`, id).
		Scan(&v.id, &v.pageID, &v.site, &v.url, &v.title, &blocks, &fields, &v.latest, &v.removed)
	if err != nil {
		return v, fmt.Errorf("loading version %d: %w", id, err)
	}
	if err := json.Unmarshal(blocks, &v.blocks); err != nil {
		return v, fmt.Errorf("decoding blocks of version %d: %w", id, err)
	}
	if err := json.Unmarshal(fields, &v.fields); err != nil {
		return v, fmt.Errorf("decoding fields of version %d: %w", id, err)
	}
	return v, nil
}

func loadChunks(ctx context.Context, pool *pgxpool.Pool, versionID int64, cfg string) ([]storedChunk, error) {
	rows, err := pool.Query(ctx, `SELECT id, kind, provenance, heading_path, evidence_text, content_hash, source_spans FROM chunks
		WHERE document_version_id = $1 AND chunk_config = $2 AND chunker_version = $3 ORDER BY ord`, versionID, cfg, chunk.Version)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []storedChunk
	for rows.Next() {
		var c storedChunk
		var spans []byte
		if err := rows.Scan(&c.id, &c.kind, &c.provenance, &c.headingPath, &c.evidence, &c.contentHash, &spans); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(spans, &c.spans); err != nil {
			return nil, fmt.Errorf("decoding spans of chunk %d: %w", c.id, err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func productionSite(s string) bool {
	for _, x := range index.Sites {
		if x == s {
			return true
		}
	}
	return false
}

// DocNode is a document's own node with its properties from stored fields.
func DocNode(site, key, title string, f map[string]any) (extract.Node, map[string]any) {
	get := func(k string) any { return f[k] }
	switch site {
	case "forkcast":
		_, rest, _ := strings.Cut(key, ":")
		series, _, _ := strings.Cut(rest, "/")
		return extract.Node{Type: "DeveloperCall", Key: key, Name: title}, map[string]any{"series": series, "series_name": get("series_name"),
			"number": get("call_number"), "date": get("call_date"), "agenda_url": get("agenda_url"), "ecosystem": "ethereum"}
	case "bitcointalk":
		var started any
		if d, ok := f["post_dates"].([]any); ok && len(d) > 0 {
			started = d[0]
		}
		return extract.Node{Type: "ForumThread", Key: key, Name: title}, map[string]any{"topic_id": get("topic_id"), "title": title,
			"board": get("board_name"), "started": started, "thread_complete": get("thread_complete"), "ecosystem": "bitcoin"}
	}
	_, number, _ := strings.Cut(key, "-")
	return extract.Node{Type: "Proposal", Key: key, Name: strings.Replace(key, "-", " ", 1)}, map[string]any{"ecosystem": "bitcoin",
		"number": number, "title": get("title"), "status": get("status"), "type": get("type"), "layer": get("layer"), "has_document": true}
}

// parseDate reads an RFC 3339 time, an ISO date (possibly followed by a
// time) or a "January 2, 2006" date.
func parseDate(v any) *time.Time {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return &t
	}
	if len(s) >= 10 {
		if t, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return &t
		}
	}
	for _, l := range []string{"January 2, 2006", "Jan 2, 2006"} {
		if t, err := time.Parse(l, s); err == nil {
			return &t
		}
	}
	return nil
}

// documentDate is the call date or the BIP's assigned date.
func documentDate(site string, f map[string]any) *time.Time {
	switch site {
	case "forkcast":
		return parseDate(f["call_date"])
	case "bips", "bips-fixtures":
		return parseDate(f["assigned"])
	}
	return nil
}

var postDateRe = regexp.MustCompile(`^Post \d+ by .+?, ([A-Z][a-z]+ \d{1,2}, \d{4})`)

// chunkDate is a forum post's date from the chunk's heading path, or the
// document's date.
func chunkDate(site string, headings []string, doc *time.Time) *time.Time {
	if site == "bitcointalk" {
		for i := len(headings) - 1; i >= 0; i-- {
			if m := postDateRe.FindStringSubmatch(headings[i]); m != nil {
				return parseDate(m[1])
			}
		}
	}
	return doc
}

// structuredDate dates a structured edge: a poster's post date, else the
// document's date.
func structuredDate(v version, e extract.Edge, doc *time.Time) *time.Time {
	if v.site == "bitcointalk" {
		if m := postDateRe.FindStringSubmatch(e.Evidence); m != nil {
			return parseDate(m[1])
		}
	}
	return doc
}
