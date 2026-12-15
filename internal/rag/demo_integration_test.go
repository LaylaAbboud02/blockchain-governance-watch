//go:build integration

package rag

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/benchsite"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/chunk"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/document"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/extract"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/graph"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/index"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/sites/bips"
)

func demoEnv(env string) func(string) string {
	return func(k string) string {
		return map[string]string{"AI_DEMO_SITE": index.DemoSite, "BGW_DATA_ENV": env}[k]
	}
}

// TestDemoSiteGate (D-105): the synthetic site is refused without the flag,
// outside a bgw-demo data environment and next to production pages, and
// replaces the production sites only in a demonstration database.
func TestDemoSiteGate(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	t.Cleanup(index.DisableDemoSite)
	_, v := e.add(t, index.DemoSite, "http://bench-server:8080/9001/", doc("BIP 9001: demo", "Synthetic text."))

	if on, err := index.EnableDemoSite(ctx, e.pool, func(string) string { return "" }); on || err != nil {
		t.Fatalf("no flag: %v %v", on, err)
	}
	if _, err := index.Eligible(ctx, e.pool, []string{index.DemoSite}); err == nil {
		t.Error("demo site eligible without the gate")
	}
	if ids, err := index.Eligible(ctx, e.pool, nil); err != nil || len(ids) != 0 {
		t.Errorf("default eligibility without the gate: %v %v", ids, err)
	}
	for name, getenv := range map[string]func(string) string{
		"other site":       func(k string) string { return map[string]string{"AI_DEMO_SITE": "bips", "BGW_DATA_ENV": "bgw-demo"}[k] },
		"Phase 2 data":     demoEnv("bgw-p2"),
		"release data":     demoEnv("release"),
		"no data env":      demoEnv(""),
		"prefix elsewhere": demoEnv("x-bgw-demo"),
	} {
		if on, err := index.EnableDemoSite(ctx, e.pool, getenv); on || err == nil || index.DemoSiteEnabled() {
			t.Errorf("%s: enabled (%v %v)", name, on, err)
		}
	}
	if on, err := index.EnableDemoSite(ctx, e.pool, demoEnv("bgw-demo")); !on || err != nil {
		t.Fatalf("demo database refused: %v", err)
	}
	if s, err := index.DefaultSites(ctx, e.pool); err != nil || len(s) != 1 || s[0] != index.DemoSite {
		t.Errorf("default sites %v %v", s, err)
	}
	if ids, err := index.Eligible(ctx, e.pool, nil); err != nil || len(ids) != 1 || ids[0] != v[0] {
		t.Errorf("eligible %v %v", ids, err)
	}
	// A production page appears: everything that lists sites now refuses.
	e.add(t, "bips", "https://bips.dev/9/", doc("BIP 9", "Real text."))
	if _, err := index.DefaultSites(ctx, e.pool); !errors.Is(err, index.ErrProductionPages) {
		t.Errorf("default sites next to a production page: %v", err)
	}
	if _, err := index.Eligible(ctx, e.pool, []string{index.DemoSite}); !errors.Is(err, index.ErrProductionPages) {
		t.Errorf("eligible next to a production page: %v", err)
	}
	if _, err := Retrieve(ctx, e.pool, Query{Text: "text", Config: "B"}); !errors.Is(err, index.ErrProductionPages) {
		t.Errorf("retrieval next to a production page: %v", err)
	}
	index.DisableDemoSite()
	if on, err := index.EnableDemoSite(ctx, e.pool, demoEnv("bgw-demo")); on || !errors.Is(err, index.ErrProductionPages) {
		t.Errorf("enabled on a database with a production page: %v %v", on, err)
	}
}

func demoDoc(t *testing.T, n, rev int) document.Document {
	t.Helper()
	body, err := benchsite.DemoPage(n, rev)
	if err != nil {
		t.Fatal(err)
	}
	d, err := bips.Extract(fmt.Sprintf("http://bench-server:8080/%d/", n), body)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// TestDemoChangedPageUpdatesIndexGraphAndAnswer (D-105, mock provider): a
// new version of page 9003 is re-chunked and re-embedded alone, only its
// changed chunks are sent for extraction, its old evidence and the
// DEPENDS_ON edge it no longer supports are removed, retrieval returns no
// chunk of the old version and the answer cites the new one.
func TestDemoChangedPageUpdatesIndexGraphAndAnswer(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	t.Cleanup(index.DisableDemoSite)
	if on, err := index.EnableDemoSite(ctx, e.pool, demoEnv("bgw-demo")); !on || err != nil {
		t.Fatal(err)
	}
	x := &graph.Extractor{Pool: e.pool, Provider: &countingChat{respond: `{"edges":[]}`}, Ledger: e.ledger, Cfg: e.cfg,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	extractV := func(v int64) graph.Result {
		t.Helper()
		res, err := x.ExtractVersion(ctx, 0, graph.Payload{VersionID: v, Config: graph.Config, Chunker: chunk.Version,
			Model: e.cfg.Extract.Model, Prompt: extract.PromptVersion, Policy: graph.PolicyVersion}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	var page9003, v1 int64
	for n := benchsite.DemoFirst; n < benchsite.DemoFirst+benchsite.DemoPages; n++ {
		p, v := e.add(t, index.DemoSite, fmt.Sprintf("http://bench-server:8080/%d/", n), demoDoc(t, n, 1))
		e.index(t, v[0])
		extractV(v[0])
		if n == 9003 {
			page9003, v1 = p, v[0]
		}
	}
	dependsOn := func() int {
		return countRows(t, e, `SELECT count(*) FROM graph_edges g JOIN graph_nodes s ON s.id = g.source_id JOIN graph_nodes d ON d.id = g.target_id
			WHERE g.type = 'DEPENDS_ON' AND s.key ILIKE '%9003%' AND d.key ILIKE '%9001%'`)
	}
	if dependsOn() != 1 {
		t.Fatal("no DEPENDS_ON 9003 -> 9001 edge from revision 1")
	}
	svc := e.service()
	question := "What share of blocks must signal for proposal 9003 to activate?"
	ask := func() AskResult {
		t.Helper()
		job := aijobs.Job{Kind: KindAsk}
		job.Payload, _ = json.Marshal(Request{Query: question, Config: "B"})
		out, err := svc.askHandler(ctx, job, nil)
		if err != nil {
			t.Fatal(err)
		}
		return out.(AskResult)
	}
	// The mock answers extractively, so the checks are on what the model
	// is given and what is cited, not on the wording.
	inContext := func(r AskResult, text string) bool {
		for _, h := range r.Retrieval.Context() {
			if strings.Contains(h.Evidence, text) {
				return true
			}
		}
		return false
	}
	before := ask()
	if !before.Answer.Answerable || len(before.Answer.Citations) == 0 || !inContext(before, "requires 90 % of blocks") {
		t.Fatalf("before the change: answer %+v", before.Answer)
	}

	// Revision 2 of page 9003.
	var fetchID int64
	if err := e.pool.QueryRow(ctx, `SELECT fetch_id FROM document_versions WHERE id = $1`, v1).Scan(&fetchID); err != nil {
		t.Fatal(err)
	}
	v2 := e.version(t, page9003, fetchID, 2, demoDoc(t, 9003, 2))
	embedsBefore := e.prov.embeds.Load()
	for _, c := range []string{"A", "B"} {
		res, err := e.ix.IndexVersion(ctx, 0, index.Payload{Chunker: chunk.Version, VersionID: v2, Config: c, Space: e.cfg.EmbeddingSpace()}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("re-index config %s: %d chunks, %d embedded, %d from the cache", c, res.Chunks, res.Embedded, res.CacheHits)
		if c == "A" && (res.Embedded == 0 || res.CacheHits == 0 || res.Embedded+res.CacheHits != res.Chunks) {
			t.Errorf("config %s re-index: %+v (want changed chunks embedded, unchanged ones from the cache)", c, res)
		}
	}
	if e.prov.embeds.Load() == embedsBefore {
		t.Error("nothing embedded for the new version")
	}
	calls := x.Provider.(*countingChat).calls
	res := extractV(v2)
	t.Logf("re-extraction: %d content chunks, %d model calls, %d cache hits; removed %d evidence rows, %d edges",
		res.Chunks, res.ModelCalls, res.CacheHits, res.Write.RemovedEvidence, res.Write.RemovedEdges)
	if res.ModelCalls == 0 || res.CacheHits == 0 || res.ModelCalls+res.CacheHits != res.Chunks || x.Provider.(*countingChat).calls-calls != res.ModelCalls {
		t.Errorf("re-extraction %+v (want only changed chunks sent)", res)
	}
	if dependsOn() != 0 || res.Write.RemovedEdges == 0 {
		t.Errorf("the DEPENDS_ON edge survived revision 2 (%+v)", res.Write)
	}
	if n := countRows(t, e, `SELECT count(*) FROM graph_evidence WHERE document_version_id = $1`, v1); n != 0 {
		t.Errorf("%d evidence rows of revision 1 left", n)
	}
	r, err := Retrieve(ctx, e.pool, Query{Text: question, Config: "B"})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range r.Hits {
		if h.VersionID == v1 {
			t.Errorf("retrieval returned chunk %d of revision 1", h.ChunkID)
		}
	}
	after := ask()
	if !after.Answer.Answerable || !inContext(after, "requires 75 % of blocks") || inContext(after, "requires 90 % of blocks") {
		t.Errorf("after the change: answer %+v", after.Answer)
	}
	for _, c := range after.Answer.Citations {
		if c.VersionID == v1 {
			t.Errorf("citation %d cites revision 1", c.N)
		}
	}
}

// countingChat answers every extraction request with the same response.
type countingChat struct {
	ai.Mock
	respond string
	calls   int
}

func (c *countingChat) Chat(_ context.Context, req ai.ChatRequest) (ai.ChatResponse, error) {
	c.calls++
	return ai.ChatResponse{Content: c.respond, FinishReason: "stop", Provider: "mock", Model: req.Model, Usage: ai.Usage{InputTokens: 100, OutputTokens: 5}}, nil
}

func countRows(t *testing.T, e env, q string, args ...any) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
