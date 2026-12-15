package rag

import (
	"context"
	_ "embed"
	"slices"
	"strings"
	"time"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/graph"
)

// GraphRAG (mode graph, P2-GR-6, D-101): the question's entities are
// matched in the knowledge graph, their neighbourhood is walked (default 2
// hops, at most 3) over current evidence, and the best-ranked facts, each
// with its stored supporting text, join the hybrid-retrieved chunks inside
// the same answer context budget. The answer model, its configuration and
// the citation rules are those of mode rag; a graph fact is cited like a
// chunk, with an excerpt verified against its supporting text.

// GraphPromptVersion identifies the graph-mode answer prompt: answer_v2 with
// one rule on graph facts.
const GraphPromptVersion = "answer_graph_v1"

//go:embed prompts/answer_graph_v1.md
var graphInstructions string

// Graph context bounds: graph facts take at most GraphContextTokens of the
// DefaultContextTokens answer context (chunks get the rest) and at most
// MaxGraphFacts items; a fact's supporting text is shown up to
// maxFactEvidence bytes (stored text, cut at a word boundary).
const (
	GraphContextTokens = 1500
	MaxGraphFacts      = 20
	maxFactEvidence    = 600
)

const (
	graphFactPrefix  = "Graph fact: "
	supportingPrefix = "Supporting text:"
)

// GraphContext is the graph part of a mode graph answer: the matched
// entities, the traversal depth, and the supporting subgraph (the edges
// given to the model as facts, each flagged when the answer cites it).
type GraphContext struct {
	Entities       []graph.Match  `json:"entities"`
	Depth          int            `json:"depth"`
	Reachable      int            `json:"reachable_edges"`
	FactsInContext int            `json:"facts_in_context"`
	FactTokens     int            `json:"fact_tokens"`
	CitedEdges     []int64        `json:"cited_edges"`
	Subgraph       graph.Subgraph `json:"subgraph"`
}

// factHits turns facts into context items within the token budget, in rank
// order.
func factHits(facts []graph.Fact, budget int) ([]Hit, int) {
	var hits []Hit
	used := 0
	for _, f := range facts {
		if len(hits) == MaxGraphFacts {
			break
		}
		text := f.Evidence.Text
		if len(text) > maxFactEvidence {
			text = strings.TrimSuffix(snippet(text, maxFactEvidence), "…")
		}
		h := Hit{ChunkID: f.Evidence.ChunkID, VersionID: f.Evidence.VersionID, PageID: f.Evidence.DocumentID, Version: f.Evidence.Version,
			URL: f.Evidence.URL, Site: f.Evidence.Site, Title: f.Evidence.Title, Kind: "graph_fact", Provenance: f.Evidence.SourceKind,
			Evidence: text, Snippet: snippet(text, 240), Fact: f.Statement, EdgeID: f.EdgeID, InContext: true}
		h.Tokens = ai.EstimateTokens(graphFactPrefix + f.Statement + "\n" + supportingPrefix + "\n" + text)
		if used+h.Tokens > budget {
			continue // a shorter later fact may still fit
		}
		used += h.Tokens
		hits = append(hits, h)
	}
	return hits, used
}

func (s *Service) askGraph(ctx context.Context, job aijobs.Job, p *aijobs.Progress, req Request) (any, error) {
	depth, err := graph.ClampDepth(req.Depth)
	if err != nil {
		return nil, &ai.Error{Class: ai.ClassInvalid, Message: err.Error()}
	}
	out := AskResult{Question: req.Query, Config: req.Config, Space: s.Cfg.EmbeddingSpace(), Model: s.Cfg.Answer.Model,
		Graph: &GraphContext{Depth: depth, Entities: []graph.Match{}, CitedEdges: []int64{}}}
	start := time.Now()
	_ = p.Emit(ctx, "matching_entities", nil)
	gr := graph.Reader{Pool: s.Pool}
	matches, err := gr.Match(ctx, req.Query)
	if err != nil {
		return nil, err
	}
	out.Graph.Entities = matches
	seeds := make([]int64, len(matches))
	for i, m := range matches {
		seeds[i] = m.Node.ID
	}
	_ = p.Emit(ctx, "traversing", map[string]int{"entities": len(seeds), "depth": depth})
	sg, err := gr.Traverse(ctx, seeds, depth, graph.DefaultMaxEdges)
	if err != nil {
		return nil, err
	}
	facts, factTokens := factHits(sg.Facts(), GraphContextTokens)
	out.Graph.Reachable, out.Graph.FactsInContext, out.Graph.FactTokens = len(sg.Edges), len(facts), factTokens
	var edges []int64
	for _, h := range facts {
		edges = append(edges, h.EdgeID)
	}
	out.Graph.Subgraph = sg.Restrict(edges)

	_ = p.Emit(ctx, "retrieving", nil)
	res, err := s.retrieve(ctx, job.ID, req, &out.Usage, DefaultContextTokens-factTokens)
	if err != nil {
		return nil, err
	}
	out.Retrieval = res
	out.Timings.RetrievalMS = time.Since(start).Milliseconds()
	ctxHits := append(facts, res.Context()...)
	_ = p.Emit(ctx, "retrieved", map[string]int{"candidates": len(res.Hits), "context_chunks": len(ctxHits) - len(facts),
		"graph_facts": len(facts), "context_tokens": res.ContextTokens + factTokens})
	if len(ctxHits) == 0 {
		out.Answer = Answer{Mode: "graph", Reason: "no indexed source or graph fact matches the question", PromptVersion: GraphPromptVersion, ValidationVersion: ValidationVersion}
		out.Answer.finish()
		return out, nil
	}
	start = time.Now()
	answer, err := s.generate(ctx, job.ID, buildMessages(graphInstructions, req.Query, ctxHits), req.Query, ctxHits, p, &out.Usage)
	out.Timings.GenerationMS = time.Since(start).Milliseconds()
	if err != nil {
		return nil, err
	}
	answer.Mode, answer.PromptVersion = "graph", GraphPromptVersion
	_ = p.Emit(ctx, "validating", nil)
	if err := s.recheckEligibility(ctx, &answer); err != nil {
		return nil, err
	}
	for _, c := range answer.Citations {
		if c.EdgeID > 0 && !slices.Contains(out.Graph.CitedEdges, c.EdgeID) {
			out.Graph.CitedEdges = append(out.Graph.CitedEdges, c.EdgeID)
		}
	}
	out.Answer = answer
	return out, nil
}
