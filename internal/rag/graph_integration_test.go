//go:build integration

package rag

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/chunk"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/extract"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/graph"
)

// graphEnv indexes BIP 340 (two authors) and BIP 342 (requires BIP 340)
// and a forum thread mentioning BIP 342, then builds their graph with
// structured and mention edges only (the extraction model returns none).
func graphEnv(t *testing.T) env {
	t.Helper()
	e := newEnv(t)
	bip := func(n int, title string, authors, requires []any, text string) document.Document {
		return document.Document{Title: title, Fields: map[string]any{"bip": n, "authors": authors, "requires": requires},
			Blocks: []document.Block{{Type: document.BlockHeading, Level: 2, Text: "Specification"}, {Type: document.BlockParagraph, Text: text}}}
	}
	_, v1 := e.add(t, "bips", "https://bips.dev/340/", bip(340, "BIP 340: Schnorr Signatures", []any{"Pieter Wuille", "Jonas Nick"}, nil,
		"This document proposes a standard for 64-byte Schnorr signatures over the elliptic curve secp256k1."))
	_, v2 := e.add(t, "bips", "https://bips.dev/342/", bip(342, "BIP 342: Tapscript", []any{"Anthony Towns"}, []any{340.0},
		"Tapscript signature opcodes verify Schnorr signatures as specified in BIP 340."))
	_, v3 := e.add(t, "bitcointalk", "https://bitcointalk.org/index.php?topic=9", document.Document{Title: "Tapscript limits",
		Fields: map[string]any{"topic_id": 9, "post_dates": []any{"2024-05-01"}},
		Blocks: []document.Block{
			{Type: document.BlockHeading, Level: 2, Text: "Post 1 by quill, May 1, 2024, 10:00:00 AM"},
			{Type: document.BlockParagraph, Text: "Does BIP 342 remove the script size limit? I read the specification twice."},
		}})
	e.index(t, v1[0], v2[0], v3[0])
	x := &graph.Extractor{Pool: e.pool, Provider: &ai.Mock{Respond: func(ai.ChatRequest) (string, error) { return `{"edges":[]}`, nil }},
		Ledger: e.ledger, Cfg: e.cfg, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for _, v := range []int64{v1[0], v2[0], v3[0]} {
		if _, err := x.ExtractVersion(context.Background(), 0, graph.Payload{VersionID: v, Config: graph.Config, Chunker: chunk.Version,
			Model: e.cfg.Extract.Model, Prompt: extract.PromptVersion, Policy: graph.PolicyVersion}, nil); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

func askGraphJob(t *testing.T, svc *Service, req Request) (AskResult, error) {
	t.Helper()
	req.Mode = "graph"
	job := aijobs.Job{Kind: KindAsk}
	job.Payload, _ = json.Marshal(req)
	out, err := svc.askHandler(context.Background(), job, nil)
	if err != nil {
		return AskResult{}, err
	}
	return out.(AskResult), nil
}

func TestAskGraphModeCitesFactsAndReturnsTheSubgraph(t *testing.T) {
	e := graphEnv(t)
	var system atomic.Value
	e.prov.Respond = func(req ai.ChatRequest) (string, error) {
		system.Store(req.Messages[0].Content)
		return ExtractiveMock(req)
	}
	svc := e.service()
	r, err := askGraphJob(t, svc, Request{Query: "Who wrote the proposal that BIP 342 depends on?", Config: "B"})
	if err != nil {
		t.Fatal(err)
	}
	a, g := r.Answer, r.Graph
	if g == nil || a.Mode != "graph" || a.PromptVersion != GraphPromptVersion || !a.Answerable {
		t.Fatalf("answer %+v graph %+v", a, g)
	}
	if !strings.Contains(system.Load().(string), "Graph fact:") {
		t.Error("the graph-mode prompt was not used")
	}
	if len(g.Entities) == 0 || g.Entities[0].Node.Key != "BIP-342" || g.Depth != graph.DefaultDepth {
		t.Errorf("entities %+v depth %d", g.Entities, g.Depth)
	}
	// Two hops: BIP 342 -> BIP 340 -> its authors, all in the supporting subgraph.
	keys := map[int64]string{}
	for _, n := range g.Subgraph.Nodes {
		keys[n.ID] = n.Key
	}
	var facts []string
	for _, e := range g.Subgraph.Edges {
		facts = append(facts, e.Type+" "+keys[e.Source]+" -> "+keys[e.Target])
	}
	for _, w := range []string{"DEPENDS_ON BIP-342 -> BIP-340", "AUTHORED bip-author:jonas nick -> BIP-340"} {
		if !slices.Contains(facts, w) {
			t.Errorf("subgraph lacks %s: %v", w, facts)
		}
	}
	// A cited graph fact names its edge and statement; its snippet is the
	// stored supporting text of that edge.
	cited := false
	for _, c := range a.Citations {
		if c.Fact == "" {
			continue
		}
		cited = true
		if c.EdgeID == 0 || !slices.Contains(g.CitedEdges, c.EdgeID) || c.URL == "" || c.VersionID == 0 {
			t.Errorf("fact citation %+v", c)
		}
		var ok bool
		if err := e.pool.QueryRow(context.Background(), `SELECT bool_or(position($2 in supporting_text) > 0 OR position(supporting_text in $2) > 0)
			FROM graph_evidence WHERE edge_id = $1`, c.EdgeID, strings.TrimSuffix(c.Snippet, "…")).Scan(&ok); err != nil || !ok {
			t.Errorf("snippet %q is not the supporting text of edge %d (%v)", c.Snippet, c.EdgeID, err)
		}
	}
	if !cited {
		t.Errorf("no graph fact cited: %+v", a.Citations)
	}
	// Facts and chunks share the answer context budget.
	if g.FactTokens > GraphContextTokens || g.FactTokens+r.Retrieval.ContextTokens > DefaultContextTokens || g.FactsInContext == 0 {
		t.Errorf("facts %d tokens, chunks %d tokens", g.FactTokens, r.Retrieval.ContextTokens)
	}
}

func TestAskGraphModeRefusesAndValidates(t *testing.T) {
	e := graphEnv(t)
	var calls atomic.Int64
	e.prov.Respond = func(req ai.ChatRequest) (string, error) {
		calls.Add(1)
		return ExtractiveMock(req)
	}
	svc := e.service()
	// No entity and nothing retrievable on the site: refused without a model call.
	r, err := askGraphJob(t, svc, Request{Query: "What did the weather report say on Mars?", Config: "B", Sites: []string{"forkcast"}})
	if err != nil {
		t.Fatal(err)
	}
	if r.Answer.Answerable || r.Answer.Text != InsufficientEvidence || calls.Load() != 0 || len(r.Graph.Entities) != 0 || r.Answer.Mode != "graph" {
		t.Errorf("refusal %+v graph %+v calls %d", r.Answer, r.Graph, calls.Load())
	}
	// The model refuses: no citation survives.
	e.prov.Respond = func(ai.ChatRequest) (string, error) {
		return `{"answerable": false, "claims": [], "missing": [], "reason": "the evidence does not say"}`, nil
	}
	r, err = askGraphJob(t, svc, Request{Query: "When was BIP 342 activated on mainnet?", Config: "B"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Answer.Answerable || len(r.Answer.Citations) != 0 || len(r.Graph.CitedEdges) != 0 || len(r.Graph.Subgraph.Edges) == 0 {
		t.Errorf("model refusal %+v graph %+v", r.Answer, r.Graph)
	}
	// Depth outside 1..3 is invalid.
	if _, err := askGraphJob(t, svc, Request{Query: "BIP 342?", Config: "B", Depth: 4}); ai.ClassOf(err) != ai.ClassInvalid {
		t.Errorf("depth 4: %v", err)
	}
	// An unknown mode is invalid.
	job := aijobs.Job{Kind: KindAsk}
	job.Payload, _ = json.Marshal(Request{Query: "BIP 342?", Config: "B", Mode: "tree"})
	if _, err := svc.askHandler(context.Background(), job, nil); ai.ClassOf(err) != ai.ClassInvalid {
		t.Errorf("mode tree: %v", err)
	}
}
