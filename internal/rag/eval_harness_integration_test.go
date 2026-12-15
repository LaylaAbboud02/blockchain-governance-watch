//go:build integration

package rag

import (
	"encoding/json"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/eval"
)

// TestEvalHarnessRecordsTheFactsGivenToTheModel runs real ask jobs (mock
// provider) in both modes and records them through the evaluation
// harness: the graph facts it records must be exactly the facts in the
// answer prompt, in order, with the evidence URL the prompt showed.
func TestEvalHarnessRecordsTheFactsGivenToTheModel(t *testing.T) {
	e := graphEnv(t)
	var prompt atomic.Value
	e.prov.Respond = func(req ai.ChatRequest) (string, error) {
		prompt.Store(req.Messages[len(req.Messages)-1].Content)
		return ExtractiveMock(req)
	}
	svc := e.service()
	q := "Who wrote the proposal that BIP 342 depends on?"
	r, err := askGraphJob(t, svc, Request{Query: q, Config: "B"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	res := eval.Result{ID: "Q", Answerable: true, Mode: "graph", Config: "B", ExpectedSources: []string{"https://bips.dev/340/"}}
	if err := eval.RecordAnswer(&res, raw); err != nil {
		t.Fatal(err)
	}
	g := res.Graph
	if g == nil || !g.Consistent || g.FactsInContext != r.Graph.FactsInContext || len(g.Facts) != g.FactsInContext ||
		g.NeighborhoodEdges != r.Graph.Reachable || res.ValidationVersion != ValidationVersion || res.PromptVersion != GraphPromptVersion {
		t.Fatalf("recorded graph %+v (problem %q)", g, g.Problem)
	}
	// The facts in the prompt: evidence items whose text is a graph fact.
	attr := regexp.MustCompile(`url="([^"]*)"`)
	var shown []string
	for _, item := range strings.Split(prompt.Load().(string), "<evidence ")[1:] {
		if strings.Contains(item, graphFactPrefix) {
			shown = append(shown, attr.FindStringSubmatch(item)[1])
		}
	}
	var recorded []string
	for _, f := range g.Facts {
		recorded = append(recorded, f.EvidenceURL)
	}
	if len(shown) == 0 || strings.Join(shown, " ") != strings.Join(recorded, " ") {
		t.Errorf("facts in the prompt %v, recorded %v", shown, recorded)
	}
	if res.GraphEvidenceHit == nil || !*res.GraphEvidenceHit {
		t.Errorf("BIP 340 is the evidence of a given fact but not counted")
	}

	// Mode rag: no graph context, same harness fields.
	job := aijobs.Job{Kind: KindAsk}
	job.Payload, _ = json.Marshal(Request{Query: q, Config: "B", Mode: "rag"})
	out, err := svc.askHandler(t.Context(), job, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(out)
	rr := eval.Result{ID: "Q", Answerable: true, Mode: "rag", Config: "B", ExpectedSources: []string{"https://bips.dev/340/"}}
	if err := eval.RecordAnswer(&rr, raw); err != nil {
		t.Fatal(err)
	}
	if rr.Graph != nil || rr.GraphEvidenceHit != nil || rr.AnswerMode != "rag" || rr.PromptVersion != PromptVersion || rr.ValidationVersion != ValidationVersion {
		t.Errorf("rag result %+v", rr)
	}
	if d := eval.HitDifferences([]eval.Result{rr}, []eval.Result{res}); len(d) != 0 {
		t.Errorf("ranked chunk hits differ between the modes: %v", d)
	}
}
