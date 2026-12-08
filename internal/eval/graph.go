package eval

import (
	"encoding/json"
	"fmt"
	"slices"
)

// GraphRecord is the graph context of a mode graph answer as recorded for
// evaluation.
//
// The facts given to the answer model are exactly the edges of the
// returned supporting subgraph (the API restricts the traversal's subgraph
// to the fact edges), and each fact shows its edge's first evidence row.
// Facts are therefore taken from those edges and their first evidence
// only; Consistent reports whether the subgraph matches facts_in_context.
type GraphRecord struct {
	Entities []Entity `json:"entities"`
	Depth    int      `json:"depth"`
	// NeighborhoodEdges is the API's reachable_edges: the number of edges
	// the bounded traversal returned (at most graph.DefaultMaxEdges, 200),
	// not the number of edges reachable in the whole graph. Truncated is
	// set when the bound cut the traversal.
	NeighborhoodEdges int         `json:"neighborhood_edges"`
	Truncated         bool        `json:"truncated"`
	FactsInContext    int         `json:"facts_in_context"`
	FactTokens        int         `json:"fact_tokens"`
	Facts             []GraphFact `json:"facts"`
	CitedEdges        []int64     `json:"cited_edges"`
	// CitedOutsideFacts counts cited edges that are not among the facts.
	CitedOutsideFacts int    `json:"cited_outside_facts"`
	Consistent        bool   `json:"consistent"`
	Problem           string `json:"problem,omitempty"`
}

// Entity is one question entity matched in the graph.
type Entity struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
	Key  string `json:"key"`
	Name string `json:"name"`
	Via  string `json:"via"`
	Text string `json:"text"`
}

// GraphFact is one fact given to the model: its edge and the evidence row
// the prompt showed.
type GraphFact struct {
	EdgeID      int64  `json:"edge_id"`
	Type        string `json:"type"`
	Source      int64  `json:"source"`
	Target      int64  `json:"target"`
	EvidenceURL string `json:"evidence_url"`
	ChunkID     int64  `json:"chunk_id,omitempty"`
	VersionID   int64  `json:"document_version_id"`
	SourceKind  string `json:"source_kind"`
	Method      string `json:"method"`
}

// graphBlock is the API's graph context (rag.GraphContext).
type graphBlock struct {
	Entities []struct {
		Node struct {
			ID   int64  `json:"id"`
			Type string `json:"type"`
			Key  string `json:"key"`
			Name string `json:"name"`
		} `json:"node"`
		Text string `json:"text"`
		Via  string `json:"via"`
	} `json:"entities"`
	Depth          int     `json:"depth"`
	Reachable      int     `json:"reachable_edges"`
	FactsInContext int     `json:"facts_in_context"`
	FactTokens     int     `json:"fact_tokens"`
	CitedEdges     []int64 `json:"cited_edges"`
	Subgraph       struct {
		Truncated bool `json:"truncated"`
		Edges     []struct {
			ID       int64  `json:"id"`
			Type     string `json:"type"`
			Source   int64  `json:"source"`
			Target   int64  `json:"target"`
			Evidence []struct {
				URL        string `json:"url"`
				ChunkID    int64  `json:"chunk_id"`
				VersionID  int64  `json:"document_version_id"`
				SourceKind string `json:"source_kind"`
				Method     string `json:"method"`
			} `json:"evidence"`
		} `json:"edges"`
	} `json:"subgraph"`
}

func recordGraph(raw json.RawMessage, citations []Citation) (*GraphRecord, error) {
	var b graphBlock
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, fmt.Errorf("decoding the graph context: %w", err)
	}
	g := &GraphRecord{Entities: []Entity{}, Depth: b.Depth, NeighborhoodEdges: b.Reachable, Truncated: b.Subgraph.Truncated,
		FactsInContext: b.FactsInContext, FactTokens: b.FactTokens, Facts: []GraphFact{}, CitedEdges: b.CitedEdges, Consistent: true}
	if g.CitedEdges == nil {
		g.CitedEdges = []int64{}
	}
	for _, e := range b.Entities {
		g.Entities = append(g.Entities, Entity{ID: e.Node.ID, Type: e.Node.Type, Key: e.Node.Key, Name: e.Node.Name, Via: e.Via, Text: e.Text})
	}
	var problems []string
	for _, e := range b.Subgraph.Edges {
		if len(e.Evidence) == 0 {
			problems = append(problems, fmt.Sprintf("edge %d has no evidence", e.ID))
			continue
		}
		ev := e.Evidence[0]
		g.Facts = append(g.Facts, GraphFact{EdgeID: e.ID, Type: e.Type, Source: e.Source, Target: e.Target, EvidenceURL: ev.URL,
			ChunkID: ev.ChunkID, VersionID: ev.VersionID, SourceKind: ev.SourceKind, Method: ev.Method})
	}
	if len(b.Subgraph.Edges) != b.FactsInContext {
		problems = append(problems, fmt.Sprintf("%d subgraph edges but %d facts in context", len(b.Subgraph.Edges), b.FactsInContext))
	}
	inFacts := func(id int64) bool {
		return slices.ContainsFunc(g.Facts, func(f GraphFact) bool { return f.EdgeID == id })
	}
	for _, id := range g.CitedEdges {
		if !inFacts(id) {
			g.CitedOutsideFacts++
		}
	}
	for _, c := range citations {
		if c.EdgeID > 0 && !slices.Contains(g.CitedEdges, c.EdgeID) {
			problems = append(problems, fmt.Sprintf("citation %d cites edge %d missing from cited_edges", c.N, c.EdgeID))
		}
	}
	if g.CitedOutsideFacts > 0 {
		problems = append(problems, fmt.Sprintf("%d cited edges are not among the facts", g.CitedOutsideFacts))
	}
	if len(problems) > 0 {
		g.Consistent = false
		g.Problem = fmt.Sprint(problems)
	}
	return g, nil
}

// scoreGraph computes the graph-assisted evidence metrics of a mode graph
// result with expected sources: whether an expected URL is the evidence of
// a fact given to the model, the share of expected URLs among those facts'
// evidence, the share in chunk context or fact evidence combined, and the
// share reached only through facts. An inconsistent graph context is not
// scored.
func scoreGraph(r *Result, want, chunkCtx map[string]bool, norm func(string) string) {
	if r.Graph == nil || !r.Graph.Consistent {
		return
	}
	facts := map[string]bool{}
	for _, f := range r.Graph.Facts {
		if u := norm(f.EvidenceURL); want[u] {
			facts[u] = true
		}
	}
	combined, only := 0, 0
	for u := range want {
		if facts[u] || chunkCtx[u] {
			combined++
		}
		if facts[u] && !chunkCtx[u] {
			only++
		}
	}
	n := float64(len(want))
	hit := len(facts) > 0
	gf, cf, of := float64(len(facts))/n, float64(combined)/n, float64(only)/n
	r.GraphEvidenceHit, r.GraphEvidenceFraction, r.CombinedContextFraction, r.GraphOnlyFraction = &hit, &gf, &cf, &of
}
