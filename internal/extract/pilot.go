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
	Truncated     bool        `json:"truncated,omitempty"` // the response hit MaxOutputTokens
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
	out.DocKey = DocumentKey(s.site, s.url, s.fields)
	return out, out.DocKey, nil
}

// MaxOutputTokens bounds one extraction response. The pilot's 800 truncated
// a dense chunk (XA09); a truncated response is recorded, never parsed.
const MaxOutputTokens = 2000

// Request is the chat request of one extraction. The synthetic endpoint
// probe (aictl probe) sends exactly this shape.
func Request(cfg ai.Config, msgs []ai.Message) ai.ChatRequest {
	temp := 0.0 // dropped for models that do not accept it (cfg.Extract.Params)
	return ai.ChatRequest{Model: cfg.Extract.Model, Route: cfg.Extract.Route, Params: cfg.Extract.Params, Messages: msgs, Schema: Schema(),
		Reasoning: cfg.Extract.Reasoning, MaxTokens: MaxOutputTokens, Temperature: &temp}
}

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
	r, err := p.Ledger.Reserve(ctx, jobID, "extract", p.Provider.Name(), p.Cfg.Extract.Model, p.Cfg.Extract.CostUSD(in*5/4, MaxOutputTokens))
	if err != nil {
		return res, err
	}
	start := time.Now()
	resp, err := p.Provider.Chat(ctx, Request(p.Cfg, msgs))
	res.LatencyMS = time.Since(start).Milliseconds()
	if err != nil {
		_ = p.Ledger.SettleFailed(context.WithoutCancel(ctx), r, err, p.Cfg.Extract)
		return res, err
	}
	if err := p.Ledger.Settle(context.WithoutCancel(ctx), r, resp.Billed(p.Cfg.Extract), 1); err != nil {
		return res, err
	}
	res.Usage = resp.Usage
	if resp.FinishReason == "length" {
		res.Truncated, res.SchemaError = true, fmt.Sprintf("response truncated at %d output tokens", MaxOutputTokens)
		return res, nil
	}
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

// DedupeKey identifies one pilot extraction (chunk, model and prompt
// version): results of an earlier prompt version stay in their own jobs.
func DedupeKey(ref ChunkRef, model, promptVersion string) string {
	return fmt.Sprintf("%s:v%d:%s:c%d:o%d:%s:%s:%s", JobKind, ref.VersionID, ref.Config, ref.Chunker, ref.Ord, ref.ContentHash[:12], model, promptVersion)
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
	// TargetAliases are other acceptable names of the target (for example
	// a concept's synonyms); a model edge naming any of them matches.
	TargetAliases []string `json:"target_aliases,omitempty"`
	// Evidence is the exact quote from the chunk that states the edge.
	Evidence string `json:"evidence"`
	// EvidenceSource is where the evidence lies: the chunk's provenance, or
	// forum_quote inside a forum quotation (filled in by CheckSample).
	EvidenceSource string `json:"evidence_source,omitempty"`
	// Optional marks an ambiguous edge: whether the model finds it or not,
	// it counts as neither a hit, a miss nor a false positive.
	Optional bool `json:"optional,omitempty"`
	// Review says why a person should check this edge.
	Review string `json:"review,omitempty"`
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
	Review      string         `json:"review,omitempty"` // why a person should check this chunk's annotation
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

// expectedKeys normalizes an expected edge like a model edge: one key for
// the target name and one for each alias.
func expectedKeys(e ExpectedEdge, item SampleItem, docKey string) ([]string, error) {
	var src Node
	var reason string
	if e.Type == Discusses {
		src = Node{Key: docKey}
	} else if src, reason = normalize(e.Source.Type, e.Source.Name, item.Site); reason != "" {
		return nil, fmt.Errorf("%s: expected source: %s", item.ID, reason)
	}
	var keys []string
	for _, name := range append([]string{e.Target.Name}, e.TargetAliases...) {
		dst, reason := normalize(e.Target.Type, name, item.Site)
		if reason != "" {
			return nil, fmt.Errorf("%s: expected target: %s", item.ID, reason)
		}
		k := Edge{Type: e.Type, Source: src, Target: dst, Stage: e.Stage, State: e.State, Role: e.Role}.CanonicalKey()
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	return keys, nil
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
	// Optional (ambiguous) expected edges are excluded from TP, FP, FN,
	// precision and recall, and reported here on their own.
	OptionalExpected, OptionalMatched int
	OptionalByType                    map[string]*OptionalScore
	MissedChunks                      []string // chunks with required expected edges and no correct edge
	Details                           []ItemDetail
	LatencyP50MS                      int64
	CostUSD                           float64
	InputTokens, OutputTokens         int
}

// OptionalScore counts optional expected edges and the model edges matching them.
type OptionalScore struct{ Expected, Matched int }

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
	sc := Score{RejectedByReason: map[string]int{}, ByType: map[string]*TypeScore{}, OptionalByType: map[string]*OptionalScore{}}
	opt := func(t string) *OptionalScore {
		if sc.OptionalByType[t] == nil {
			sc.OptionalByType[t] = &OptionalScore{}
		}
		return sc.OptionalByType[t]
	}
	var lat []int64
	bump := func(t string) *TypeScore {
		if sc.ByType[t] == nil {
			sc.ByType[t] = &TypeScore{}
		}
		return sc.ByType[t]
	}
	for _, item := range s.Items {
		sc.Chunks++
		for _, e := range item.Expected {
			if e.Optional {
				sc.OptionalExpected++
				opt(e.Type).Expected++
			}
		}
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
		is, err := scoreItem(item, docKey, r.Edges)
		if err != nil {
			return sc, err
		}
		for t, x := range is.byType {
			b := bump(t)
			b.TP, b.FP, b.FN = b.TP+x.TP, b.FP+x.FP, b.FN+x.FN
			sc.Total.TP, sc.Total.FP, sc.Total.FN = sc.Total.TP+x.TP, sc.Total.FP+x.FP, sc.Total.FN+x.FN
		}
		for t, n := range is.optionalByType {
			sc.OptionalMatched += n
			opt(t).Matched += n
		}
		if is.required > 0 && is.hits == 0 {
			sc.MissedChunks = append(sc.MissedChunks, item.ID)
		}
		sc.Details = append(sc.Details, is.detail)
	}
	slices.Sort(lat)
	if len(lat) > 0 {
		sc.LatencyP50MS = lat[len(lat)/2]
	}
	sort.Strings(sc.MissedChunks)
	return sc, nil
}

// itemScore is one chunk's comparison.
type itemScore struct {
	byType         map[string]TypeScore
	required, hits int            // required expected edges; of them, found
	optionalByType map[string]int // model edges matching an optional expected edge, by type
	detail         ItemDetail
}

// ItemDetail lists one chunk's matches and discrepancies by canonical key,
// for review.
type ItemDetail struct {
	ID              string   `json:"id"`
	Hits            []string `json:"hits"`             // required expected edges found
	Missed          []string `json:"missed"`           // required expected edges not found (FN)
	Extra           []string `json:"extra"`            // model edges matching no expected edge (FP)
	OptionalMatched []string `json:"optional_matched"` // model edges matching an optional expected edge
	OptionalMissed  []string `json:"optional_missed"`  // optional expected edges not returned
}

// scoreItem compares the accepted model edges of one chunk with its expected
// edges. A model edge matches an expected edge when its canonical key equals
// the key of the target name or of an alias. Required edges count as hits or
// misses; optional (ambiguous) ones count as neither, and a model edge
// matching one is not a false positive. A second model edge matching an
// already matched expected edge (for example under another alias) is a false
// positive: it would create a duplicate node.
func scoreItem(item SampleItem, docKey string, got []Edge) (itemScore, error) {
	is := itemScore{byType: map[string]TypeScore{}, optionalByType: map[string]int{},
		detail: ItemDetail{ID: item.ID, Hits: []string{}, Missed: []string{}, Extra: []string{}, OptionalMatched: []string{}, OptionalMissed: []string{}}}
	type want struct {
		keys              []string
		typ               string
		optional, matched bool
	}
	var wants []*want
	for _, e := range item.Expected {
		keys, err := expectedKeys(e, item, docKey)
		if err != nil {
			return is, err
		}
		wants = append(wants, &want{keys: keys, typ: e.Type, optional: e.Optional})
		if !e.Optional {
			is.required++
		}
	}
	gotKeys := map[string]string{}
	for _, e := range got {
		gotKeys[e.CanonicalKey()] = e.Type
	}
	keys := make([]string, 0, len(gotKeys))
	for k := range gotKeys {
		keys = append(keys, k)
	}
	sort.Strings(keys) // deterministic matching when aliases overlap
	add := func(t string, f func(*TypeScore)) {
		x := is.byType[t]
		f(&x)
		is.byType[t] = x
	}
	for _, k := range keys {
		var hit *want
		for _, w := range wants {
			if !w.matched && slices.Contains(w.keys, k) {
				hit = w
				break
			}
		}
		switch {
		case hit == nil:
			add(gotKeys[k], func(x *TypeScore) { x.FP++ })
			is.detail.Extra = append(is.detail.Extra, k)
		case hit.optional:
			hit.matched = true
			is.optionalByType[hit.typ]++
			is.detail.OptionalMatched = append(is.detail.OptionalMatched, k)
		default:
			hit.matched = true
			is.hits++
			add(hit.typ, func(x *TypeScore) { x.TP++ })
			is.detail.Hits = append(is.detail.Hits, k)
		}
	}
	for _, w := range wants {
		switch {
		case !w.optional && !w.matched:
			add(w.typ, func(x *TypeScore) { x.FN++ })
			is.detail.Missed = append(is.detail.Missed, w.keys[0])
		case w.optional && !w.matched:
			is.detail.OptionalMissed = append(is.detail.OptionalMissed, w.keys[0])
		}
	}
	return is, nil
}
