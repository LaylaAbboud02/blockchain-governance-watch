package extract

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/chunk"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
)

// JobKind is the isolated extraction pilot job (ai-index queue): its result
// stays in the job record; nothing is written to graph tables.
const JobKind = "extract_pilot"

// ChunkRef identifies one chunk independently of the chunks table: the
// version, configuration, chunker version, position and content hash. The
// job re-chunks the stored version and refuses a different chunk.
type ChunkRef struct {
	VersionID   int64  `json:"version_id"`
	Config      string `json:"config"`
	Chunker     int    `json:"chunker_version"`
	Ord         int    `json:"ord"`
	ContentHash string `json:"content_hash"`
}

// PilotResult is the recorded outcome of one pilot job.
type PilotResult struct {
	Ref           ChunkRef    `json:"ref"`
	Model         string      `json:"model"`
	PromptVersion string      `json:"prompt_version"`
	SchemaValid   bool        `json:"schema_valid"`
	SchemaError   string      `json:"schema_error,omitempty"`
	Edges         []Edge      `json:"edges"`
	Rejected      []Rejection `json:"rejected"`
	Usage         ai.Usage    `json:"usage"`
	LatencyMS     int64       `json:"latency_ms"`
}

// Pilot runs pilot jobs.
type Pilot struct {
	Pool     *pgxpool.Pool
	Provider ai.Provider
	Ledger   *aijobs.Ledger
	Cfg      ai.Config
}

type stored struct {
	site, url, title string
	fields           map[string]any
	blocks           []document.Block
}

func loadVersion(ctx context.Context, pool *pgxpool.Pool, id int64) (stored, error) {
	var s stored
	var blocks, fields []byte
	if err := pool.QueryRow(ctx, `SELECT p.site, p.url, v.title, v.blocks, v.fields FROM document_versions v JOIN pages p ON p.id = v.page_id
		WHERE v.id = $1`, id).Scan(&s.site, &s.url, &s.title, &blocks, &fields); err != nil {
		return s, fmt.Errorf("loading version %d: %w", id, err)
	}
	if err := json.Unmarshal(blocks, &s.blocks); err != nil {
		return s, err
	}
	return s, json.Unmarshal(fields, &s.fields)
}

// Resolve re-chunks the referenced version and returns the chunk, checking
// that it is still exactly the referenced one.
func Resolve(ctx context.Context, pool *pgxpool.Pool, ref ChunkRef) (Chunk, string, error) {
	cfg, ok := chunk.ConfigByName(ref.Config)
	if !ok || ref.Chunker != chunk.Version {
		return Chunk{}, "", &ai.Error{Class: ai.ClassInvalid, Message: fmt.Sprintf("chunk reference for configuration %q and chunker %d; this build runs chunker %d", ref.Config, ref.Chunker, chunk.Version)}
	}
	s, err := loadVersion(ctx, pool, ref.VersionID)
	if err != nil {
		return Chunk{}, "", err
	}
	chunks := chunk.Split(chunk.Doc{Site: s.site, URL: s.url, Title: s.title, Blocks: s.blocks, Fields: s.fields}, cfg)
	if ref.Ord < 0 || ref.Ord >= len(chunks) || chunks[ref.Ord].ContentHash() != ref.ContentHash {
		return Chunk{}, "", &ai.Error{Class: ai.ClassInvalid, Message: "the referenced chunk no longer exists or changed"}
	}
	c := chunks[ref.Ord]
	if c.Kind != "content" {
		return Chunk{}, "", &ai.Error{Class: ai.ClassInvalid, Message: "metadata chunks are extracted deterministically, never by the model"}
	}
	out := Chunk{Site: s.site, URL: s.url, Title: s.title, HeadingPath: c.HeadingPath, Provenance: c.Provenance, Evidence: c.Evidence}
	for _, sp := range c.Spans {
		if sp.Kind == "forum_quote" {
			out.QuoteRanges = append(out.QuoteRanges, [2]int{sp.EvStart, sp.EvEnd})
		}
	}
	return out, DocumentKey(s.site, s.url, s.fields), nil
}

// maxOutputTokens bounds one extraction response.
const maxOutputTokens = 800

// Run extracts one chunk (the pilot job handler's work).
func (p *Pilot) Run(ctx context.Context, jobID int64, ref ChunkRef) (PilotResult, error) {
	res := PilotResult{Ref: ref, Model: p.Cfg.Extract.Model, PromptVersion: PromptVersion, Edges: []Edge{}, Rejected: []Rejection{}}
	c, docKey, err := Resolve(ctx, p.Pool, ref)
	if err != nil {
		return res, err
	}
	msgs := BuildMessages(c)
	in := 0
	for _, m := range msgs {
		in += ai.EstimateTokens(m.Content)
	}
	r, err := p.Ledger.Reserve(ctx, jobID, "extract", p.Provider.Name(), p.Cfg.Extract.Model, p.Cfg.Extract.CostUSD(in*5/4, maxOutputTokens))
	if err != nil {
		return res, err
	}
	temp := 0.0
	start := time.Now()
	resp, err := p.Provider.Chat(ctx, ai.ChatRequest{Model: p.Cfg.Extract.Model, Route: p.Cfg.Extract.Route, Messages: msgs, Schema: Schema(),
		Reasoning: p.Cfg.Extract.Reasoning, MaxTokens: maxOutputTokens, Temperature: &temp})
	res.LatencyMS = time.Since(start).Milliseconds()
	if err != nil {
		_ = p.Ledger.Settle(context.WithoutCancel(ctx), r, ai.Usage{}, 1)
		return res, err
	}
	if err := p.Ledger.Settle(context.WithoutCancel(ctx), r, resp.Usage, 1); err != nil {
		return res, err
	}
	res.Usage = resp.Usage
	v, err := Validate(resp.Content, c, docKey)
	if err != nil {
		res.SchemaError = err.Error() // recorded and counted, not retried: schema validity is a pilot metric
		return res, nil
	}
	res.SchemaValid, res.Edges, res.Rejected = true, v.Edges, v.Rejected
	return res, nil
}

// Handler is the aijobs handler of pilot jobs.
func (p *Pilot) Handler() aijobs.Handler {
	return func(ctx context.Context, job aijobs.Job, _ *aijobs.Progress) (any, error) {
		var ref ChunkRef
		if err := json.Unmarshal(job.Payload, &ref); err != nil {
			return nil, &ai.Error{Class: ai.ClassInvalid, Err: err}
		}
		return p.Run(ctx, job.ID, ref)
	}
}

// DedupeKey identifies one pilot extraction (chunk, model and prompt).
func DedupeKey(ref ChunkRef, model string) string {
	return fmt.Sprintf("%s:v%d:%s:c%d:o%d:%s:%s:%s", JobKind, ref.VersionID, ref.Config, ref.Chunker, ref.Ord, ref.ContentHash[:12], model, PromptVersion)
}

// ExpectedEdge is a hand-written expected relationship.
type ExpectedEdge struct {
	Type   string `json:"type"`
	Source struct {
		Type string `json:"type"`
		Name string `json:"name"`
	} `json:"source"`
	Target struct {
		Type string `json:"type"`
		Name string `json:"name"`
	} `json:"target"`
	Stage string `json:"stage"`
	State string `json:"state"`
	Role  string `json:"role"`
}

// SampleItem is one chunk of the reviewable pilot sample.
type SampleItem struct {
	ID          string         `json:"id"`
	Ref         ChunkRef       `json:"ref"`
	URL         string         `json:"url"`
	Site        string         `json:"site"`
	Provenance  string         `json:"provenance"`
	HeadingPath []string       `json:"heading_path"`
	Tokens      int            `json:"token_estimate"`
	Evidence    string         `json:"evidence"`
	Expected    []ExpectedEdge `json:"expected"`
	Notes       string         `json:"notes"`
}

// Sample is the reviewable extraction sample.
type Sample struct {
	Status string       `json:"status"`
	Items  []SampleItem `json:"items"`
}

// LoadSample reads a sample file.
func LoadSample(path string) (Sample, error) {
	var s Sample
	data, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(data, &s)
}

// expectedKey normalizes an expected edge like a model edge.
func expectedKey(e ExpectedEdge, item SampleItem, docKey string) (string, error) {
	var src, dst Node
	var reason string
	if e.Type == Discusses {
		src = Node{Key: docKey}
	} else if src, reason = normalize(e.Source.Type, e.Source.Name, item.Site); reason != "" {
		return "", fmt.Errorf("%s: expected source: %s", item.ID, reason)
	}
	if dst, reason = normalize(e.Target.Type, e.Target.Name, item.Site); reason != "" {
		return "", fmt.Errorf("%s: expected target: %s", item.ID, reason)
	}
	return Edge{Type: e.Type, Source: src, Target: dst, Stage: e.Stage, State: e.State, Role: e.Role}.CanonicalKey(), nil
}

// TypeScore counts true positives, false positives and false negatives.
type TypeScore struct{ TP, FP, FN int }

// Score is the pilot report.
type Score struct {
	Chunks, Responses, SchemaValid int
	Proposed, Accepted             int // edges proposed by the model; accepted after validation
	RejectedByReason               map[string]int
	ByType                         map[string]*TypeScore
	Total                          TypeScore
	MissedChunks                   []string // chunks with expected edges and no correct edge
	LatencyP50MS                   int64
	CostUSD                        float64
	InputTokens, OutputTokens      int
}

// Precision and Recall of the accepted edges against the expected ones.
func (s Score) Precision() float64 { return ratio(s.Total.TP, s.Total.TP+s.Total.FP) }
func (s Score) Recall() float64    { return ratio(s.Total.TP, s.Total.TP+s.Total.FN) }

func ratio(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return float64(a) / float64(b)
}

// ScoreSample compares pilot results (by sample item ID) with the expected edges.
func ScoreSample(ctx context.Context, pool *pgxpool.Pool, s Sample, results map[string]PilotResult) (Score, error) {
	sc := Score{RejectedByReason: map[string]int{}, ByType: map[string]*TypeScore{}}
	var lat []int64
	bump := func(t string) *TypeScore {
		if sc.ByType[t] == nil {
			sc.ByType[t] = &TypeScore{}
		}
		return sc.ByType[t]
	}
	for _, item := range s.Items {
		sc.Chunks++
		r, ok := results[item.ID]
		if !ok {
			continue
		}
		sc.Responses++
		lat = append(lat, r.LatencyMS)
		sc.InputTokens += r.Usage.InputTokens
		sc.OutputTokens += r.Usage.OutputTokens
		sc.CostUSD += r.Usage.CostUSD
		if r.SchemaValid {
			sc.SchemaValid++
		}
		sc.Proposed += len(r.Edges) + len(r.Rejected)
		sc.Accepted += len(r.Edges)
		for _, rej := range r.Rejected {
			reason := rej.Reason
			if i := strings.Index(reason, ": "); i > 0 && !strings.HasPrefix(reason, "edge type") {
				reason = reason[:i]
			}
			sc.RejectedByReason[reason]++
		}
		s2, err := loadVersion(ctx, pool, item.Ref.VersionID)
		if err != nil {
			return sc, err
		}
		docKey := DocumentKey(s2.site, s2.url, s2.fields)
		want := map[string]string{}
		for _, e := range item.Expected {
			k, err := expectedKey(e, item, docKey)
			if err != nil {
				return sc, err
			}
			want[k] = e.Type
		}
		got := map[string]string{}
		for _, e := range r.Edges {
			got[e.CanonicalKey()] = e.Type
		}
		hit := 0
		for k, t := range got {
			if _, ok := want[k]; ok {
				bump(t).TP++
				sc.Total.TP++
				hit++
			} else {
				bump(t).FP++
				sc.Total.FP++
			}
		}
		for k, t := range want {
			if _, ok := got[k]; !ok {
				bump(t).FN++
				sc.Total.FN++
			}
		}
		if len(want) > 0 && hit == 0 {
			sc.MissedChunks = append(sc.MissedChunks, item.ID)
		}
	}
	slices.Sort(lat)
	if len(lat) > 0 {
		sc.LatencyP50MS = lat[len(lat)/2]
	}
	sort.Strings(sc.MissedChunks)
	return sc, nil
}
