package rag

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/chunk"
)

// Job kinds on the ai-query queue.
const (
	KindSearch = "search"
	KindAsk    = "ask"
)

// MaxQuestionLen bounds a question or search query (bytes).
const MaxQuestionLen = 1000

// Request is the payload of a search or ask job.
type Request struct {
	Query  string   `json:"query"`
	Mode   string   `json:"mode,omitempty"` // "rag" or "graph" (GraphRAG, D-101)
	Sites  []string `json:"sites,omitempty"`
	Config string   `json:"config"`
	// Depth is the graph traversal depth of mode graph (0: the default 2).
	Depth int `json:"depth,omitempty"`
}

// Usage sums what a query job consumed.
type Usage struct {
	InputTokens     int     `json:"input_tokens"`
	OutputTokens    int     `json:"output_tokens"`
	ReasoningTokens int     `json:"reasoning_tokens"`
	CostUSD         float64 `json:"cost_usd"`
	EmbeddingCached bool    `json:"query_embedding_cached"`
}

// SearchResult is the result of a search job.
type SearchResult struct {
	Query     string `json:"query"`
	Config    string `json:"config"`
	Space     string `json:"embedding_space"`
	Retrieval Result `json:"retrieval"`
	Usage     Usage  `json:"usage"`
	Millis    int64  `json:"duration_ms"`
}

// AskResult is the result of an ask job.
type AskResult struct {
	Question  string `json:"question"`
	Config    string `json:"config"`
	Space     string `json:"embedding_space"`
	Model     string `json:"model"`
	Answer    Answer `json:"answer"`
	Retrieval Result `json:"retrieval"`
	Usage     Usage  `json:"usage"`
	// Graph is the graph part of a mode graph answer.
	Graph   *GraphContext `json:"graph,omitempty"`
	Timings struct {
		RetrievalMS  int64 `json:"retrieval"`
		GenerationMS int64 `json:"generation"`
	} `json:"timings_ms"`
}

// Service runs query jobs.
type Service struct {
	Pool     *pgxpool.Pool
	Provider ai.Provider
	Ledger   *aijobs.Ledger
	Cfg      ai.Config
	// MaxAttempts bounds answer generations (validation failures included).
	MaxAttempts int
}

// Register adds the search and ask handlers to a runner.
func (s *Service) Register(r *aijobs.Runner) {
	r.Register(KindSearch, s.searchHandler)
	r.Register(KindAsk, s.askHandler)
}

func decode(job aijobs.Job) (Request, error) {
	var req Request
	if err := json.Unmarshal(job.Payload, &req); err != nil {
		return req, &ai.Error{Class: ai.ClassInvalid, Err: err}
	}
	if strings.TrimSpace(req.Query) == "" || len(req.Query) > MaxQuestionLen {
		return req, &ai.Error{Class: ai.ClassInvalid, Message: "query is empty or too long"}
	}
	if _, ok := chunk.ConfigByName(req.Config); !ok {
		return req, &ai.Error{Class: ai.ClassInvalid, Message: "unknown chunk configuration " + req.Config}
	}
	return req, nil
}

// queryVector embeds a query through the cache (the same table as chunk
// embeddings, keyed by space and text hash): a repeated query costs nothing.
func (s *Service) queryVector(ctx context.Context, jobID int64, text string, u *Usage) ([]float32, error) {
	input := ai.Redact(strings.TrimSpace(text))
	sum := sha256.Sum256([]byte(input))
	hash := hex.EncodeToString(sum[:])
	space := s.Cfg.EmbeddingSpace()
	var cached string
	err := s.Pool.QueryRow(ctx, `SELECT embedding::text FROM embeddings WHERE space = $1 AND text_hash = $2`, space, hash).Scan(&cached)
	if err == nil {
		u.EmbeddingCached = true
		return parseVector(cached, s.Cfg.EmbedDims)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	tokens := ai.EstimateTokens(input)
	r, err := s.Ledger.Reserve(ctx, jobID, "embed", s.Provider.Name(), s.Cfg.Embed.Model, s.Cfg.Embed.CostUSD(tokens*5/4+8, 0))
	if err != nil {
		return nil, err
	}
	resp, err := s.Provider.Embed(ctx, ai.EmbedRequest{Model: s.Cfg.Embed.Model, Route: s.Cfg.Embed.Route, Inputs: []string{input}, Dimensions: s.Cfg.EmbedDims})
	if err != nil {
		_ = s.Ledger.SettleFailed(context.WithoutCancel(ctx), r, err, s.Cfg.Embed)
		return nil, err
	}
	if err := s.Ledger.Settle(context.WithoutCancel(ctx), r, resp.Billed(s.Cfg.Embed), 1); err != nil {
		return nil, err
	}
	u.add(resp.Usage, r.EstimateUSD)
	if len(resp.Vectors) != 1 {
		return nil, &ai.Error{Class: ai.ClassBadResponse, Err: ai.ErrNoVectors}
	}
	vec, err := ai.FormatVector(resp.Vectors[0], s.Cfg.EmbedDims)
	if err != nil {
		return nil, &ai.Error{Class: ai.ClassBadResponse, Err: err}
	}
	if _, err := s.Pool.Exec(ctx, `INSERT INTO embeddings (space, text_hash, dims, embedding, input_tokens)
		VALUES ($1, $2, $3, $4::vector, $5) ON CONFLICT DO NOTHING`, space, hash, s.Cfg.EmbedDims, vec, tokens); err != nil {
		return nil, err
	}
	return resp.Vectors[0], nil
}

func (u *Usage) add(x ai.Usage, estimate float64) {
	u.InputTokens += x.InputTokens
	u.OutputTokens += x.OutputTokens
	u.ReasoningTokens += x.ReasoningTokens
	if x.CostReported {
		u.CostUSD += x.CostUSD
	} else {
		u.CostUSD += estimate
	}
}

func parseVector(s string, dims int) ([]float32, error) {
	var v []float32
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return nil, fmt.Errorf("decoding a cached vector: %w", err)
	}
	if len(v) != dims {
		return nil, fmt.Errorf("cached vector has %d dimensions, want %d", len(v), dims)
	}
	return v, nil
}

// retrieve runs the hybrid retrieval; contextTokens (0: the default) is the
// chunk share of the answer context.
func (s *Service) retrieve(ctx context.Context, jobID int64, req Request, u *Usage, contextTokens int) (Result, error) {
	vec, err := s.queryVector(ctx, jobID, req.Query, u)
	if err != nil {
		return Result{}, err
	}
	return Retrieve(ctx, s.Pool, Query{Text: req.Query, Vector: vec, Space: s.Cfg.EmbeddingSpace(), Dims: s.Cfg.EmbedDims,
		Config: req.Config, Sites: req.Sites, ContextTokens: contextTokens})
}

func (s *Service) searchHandler(ctx context.Context, job aijobs.Job, p *aijobs.Progress) (any, error) {
	req, err := decode(job)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	_ = p.Emit(ctx, "retrieving", nil)
	var u Usage
	res, err := s.retrieve(ctx, job.ID, req, &u, 0)
	if err != nil {
		return nil, err
	}
	return SearchResult{Query: req.Query, Config: req.Config, Space: s.Cfg.EmbeddingSpace(), Retrieval: res, Usage: u,
		Millis: time.Since(start).Milliseconds()}, nil
}

func (s *Service) askHandler(ctx context.Context, job aijobs.Job, p *aijobs.Progress) (any, error) {
	req, err := decode(job)
	if err != nil {
		return nil, err
	}
	switch req.Mode {
	case "", "rag":
	case "graph":
		return s.askGraph(ctx, job, p, req)
	default:
		return nil, &ai.Error{Class: ai.ClassInvalid, Message: "unknown mode " + req.Mode}
	}
	out := AskResult{Question: req.Query, Config: req.Config, Space: s.Cfg.EmbeddingSpace(), Model: s.Cfg.Answer.Model}
	start := time.Now()
	_ = p.Emit(ctx, "retrieving", nil)
	res, err := s.retrieve(ctx, job.ID, req, &out.Usage, 0)
	if err != nil {
		return nil, err
	}
	out.Retrieval = res
	out.Timings.RetrievalMS = time.Since(start).Milliseconds()
	ctxHits := res.Context()
	_ = p.Emit(ctx, "retrieved", map[string]int{"candidates": len(res.Hits), "context_chunks": len(ctxHits), "context_tokens": res.ContextTokens})
	if len(ctxHits) == 0 {
		out.Answer = Answer{Mode: "rag", Reason: "no indexed source matches the question", PromptVersion: PromptVersion, ValidationVersion: ValidationVersion}
		out.Answer.finish()
		return out, nil
	}
	start = time.Now()
	answer, err := s.generate(ctx, job.ID, BuildMessages(req.Query, ctxHits), req.Query, ctxHits, p, &out.Usage)
	out.Timings.GenerationMS = time.Since(start).Milliseconds()
	if err != nil {
		return nil, err
	}
	_ = p.Emit(ctx, "validating", nil)
	if err := s.recheckEligibility(ctx, &answer); err != nil {
		return nil, err
	}
	out.Answer = answer
	return out, nil
}

// generate asks the model, validates the citations and regenerates within
// MaxAttempts when claims came back without valid citations or the JSON was
// invalid; remaining unsupported claims are dropped, and an answer left
// without claims becomes the insufficient-evidence refusal.
func (s *Service) generate(ctx context.Context, jobID int64, msgs []ai.Message, question string, hits []Hit, p *aijobs.Progress, u *Usage) (Answer, error) {
	attempts := max(s.MaxAttempts, 1)
	var last validation
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		if err := p.CheckCanceled(ctx); err != nil {
			return Answer{}, err
		}
		_ = p.Emit(ctx, "generating", map[string]int{"attempt": attempt})
		in := 0
		for _, m := range msgs {
			in += ai.EstimateTokens(m.Content)
		}
		r, err := s.Ledger.Reserve(ctx, jobID, "answer", s.Provider.Name(), s.Cfg.Answer.Model, s.Cfg.Answer.CostUSD(in*5/4, AnswerMaxTokens))
		if err != nil {
			return Answer{}, err
		}
		resp, err := s.Provider.Chat(ctx, AnswerRequest(s.Cfg, msgs))
		if err != nil {
			_ = s.Ledger.SettleFailed(context.WithoutCancel(ctx), r, err, s.Cfg.Answer)
			return Answer{}, err
		}
		if err := s.Ledger.Settle(context.WithoutCancel(ctx), r, resp.Billed(s.Cfg.Answer), 1); err != nil {
			return Answer{}, err
		}
		u.add(resp.Usage, r.EstimateUSD)
		v, err := Validate(resp.Content, question, hits)
		if err != nil {
			lastErr = err
			continue
		}
		v.answer.Attempts = attempt
		last, lastErr = v, nil
		if len(v.unsupported) == 0 {
			return v.answer, nil
		}
		msgs = append(msgs[:2:2], ai.Message{Role: "assistant", Content: resp.Content}, ai.Message{Role: "user", Content: fmt.Sprintf(
			"%d claim(s) cited no provided evidence ID or no excerpt that occurs in the cited evidence: %s. Answer again with only claims supported by the listed evidence IDs, each citation with an excerpt copied exactly from that evidence, and list unsupported parts of the question in missing.",
			len(v.unsupported), strings.Join(quoteAll(v.unsupported), "; "))})
	}
	if lastErr != nil {
		return Answer{}, lastErr
	}
	return last.answer, nil // unsupported claims were already dropped
}

func quoteAll(s []string) []string {
	out := make([]string, len(s))
	for i, x := range s {
		out[i] = fmt.Sprintf("%q", x)
	}
	return out
}

// recheckEligibility drops citations to chunks that stopped being current
// while the question was processed (a new version or a removed page), with
// the claims that relied only on them. Old information is never returned as
// current.
func (s *Service) recheckEligibility(ctx context.Context, a *Answer) error {
	if !a.Answerable || len(a.Citations) == 0 {
		return nil
	}
	// A citation is current when its document version is the latest one
	// of a page that is not removed (a chunk or a graph fact's evidence).
	ids := make([]int64, len(a.Citations))
	for i, c := range a.Citations {
		ids[i] = c.VersionID
	}
	rows, err := s.Pool.Query(ctx, `SELECT dv.id FROM document_versions dv JOIN pages p ON p.id = dv.page_id
		WHERE dv.id = ANY($1) AND p.removed_at IS NULL
		AND dv.version = (SELECT max(v2.version) FROM document_versions v2 WHERE v2.page_id = dv.page_id)`, ids)
	if err != nil {
		return err
	}
	current, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	ok := map[int]bool{}
	for _, c := range a.Citations {
		if slices.Contains(current, c.VersionID) {
			ok[c.N] = true
		}
	}
	if len(ok) == len(a.Citations) {
		return nil
	}
	var claims []Claim
	for _, c := range a.Claims {
		var kept []int
		for _, n := range c.Citations {
			if ok[n] {
				kept = append(kept, n)
			} else {
				a.RemovedCitations++
			}
		}
		if len(kept) > 0 {
			c.Citations = kept
			claims = append(claims, c)
		} else {
			a.UnsupportedClaims++
		}
	}
	// Renumber the remaining citations 1..n in order.
	renum := map[int]int{}
	var cites []Citation
	for _, c := range a.Citations {
		if ok[c.N] {
			renum[c.N] = len(cites) + 1
			c.N = len(cites) + 1
			cites = append(cites, c)
		}
	}
	for i := range claims {
		for j, n := range claims[i].Citations {
			claims[i].Citations[j] = renum[n]
		}
	}
	a.Claims, a.Citations = claims, cites
	if len(claims) == 0 {
		a.Answerable = false
		a.Reason = "the cited sources changed while the question was processed"
	}
	a.finish()
	return nil
}
