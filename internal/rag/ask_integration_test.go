//go:build integration

package rag

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/aijobs"
)

func (e env) service() *Service {
	if e.prov.Respond == nil {
		e.prov.Respond = ExtractiveMock
	}
	return &Service{Pool: e.pool, Provider: e.prov, Ledger: e.ledger, Cfg: e.cfg, MaxAttempts: 2}
}

func TestAskEndToEndWithTheMock(t *testing.T) {
	e := newEnv(t)
	svc := e.service()
	ctx := context.Background()
	_, v := e.add(t, "bips", "https://bips.dev/341/", doc("BIP 341: Taproot", "Taproot spends use Schnorr signatures. Tapscript changes script validation."))
	_, f := e.add(t, "forkcast", "https://forkcast.org/calls/acdc/166", doc("ACDC 166", "FOCIL was moved to SFI for Glamsterdam."))
	e.index(t, v[0], f[0])
	job := aijobs.Job{ID: 0, Kind: KindAsk}
	payload, _ := json.Marshal(Request{Query: "What signatures do taproot spends use?", Config: "B"})
	job.Payload = payload
	out, err := svc.askHandler(ctx, job, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := out.(AskResult)
	a := r.Answer
	if !a.Answerable || len(a.Citations) == 0 || a.Citations[0].URL == "" || !strings.Contains(a.Text, "[1]") {
		t.Fatalf("answer %+v", a)
	}
	for _, c := range a.Citations {
		if !strings.Contains(strings.Join(strings.Fields(evidenceOf(t, e, c.ChunkID)), " "), strings.TrimSuffix(c.Snippet, "…")) {
			t.Errorf("snippet %q is not stored text of chunk %d", c.Snippet, c.ChunkID)
		}
	}
	// The query embedding is cached: asking again embeds nothing.
	before := e.prov.embeds.Load()
	if _, err := svc.askHandler(ctx, job, nil); err != nil {
		t.Fatal(err)
	}
	if e.prov.embeds.Load() != before {
		t.Error("the repeated question was embedded again")
	}
	// Nothing matches: refused without a model call.
	job.Payload, _ = json.Marshal(Request{Query: "zzzqqq xyzzy", Config: "B"})
	out, err = svc.askHandler(ctx, job, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r := out.(AskResult); r.Answer.Answerable && len(r.Retrieval.Context()) == 0 {
		t.Errorf("no evidence but answerable: %+v", r.Answer)
	}
}

func evidenceOf(t *testing.T, e env, id int64) string {
	var s string
	if err := e.pool.QueryRow(context.Background(), `SELECT evidence_text FROM chunks WHERE id = $1`, id).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestAskRegeneratesUnsupportedClaimsThenRefuses(t *testing.T) {
	e := newEnv(t)
	svc := e.service()
	ctx := context.Background()
	_, v := e.add(t, "bips", "https://bips.dev/341/", doc("BIP 341: Taproot", "Taproot spends use Schnorr signatures."))
	e.index(t, v[0])
	var calls atomic.Int64
	e.prov.Respond = func(ai.ChatRequest) (string, error) {
		calls.Add(1) // always an uncited claim
		return `{"answerable": true, "claims": [{"text": "Taproot activated in November 2021.", "citations": [{"id": "E42", "excerpt": "activated"}]}], "missing": [], "reason": ""}`, nil
	}
	job := aijobs.Job{Kind: KindAsk}
	job.Payload, _ = json.Marshal(Request{Query: "When did taproot activate?", Config: "A"})
	out, err := svc.askHandler(ctx, job, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := out.(AskResult).Answer
	if calls.Load() != 2 || a.Answerable || a.Text != InsufficientEvidence || len(a.Citations) != 0 {
		t.Errorf("%d calls, answer %+v", calls.Load(), a)
	}
}

func TestAskStopsAtTheBudget(t *testing.T) {
	e := newEnv(t)
	svc := e.service()
	_, v := e.add(t, "bips", "https://bips.dev/341/", doc("BIP 341: Taproot", "Taproot spends use Schnorr signatures."))
	e.index(t, v[0])
	svc.Ledger = aijobs.NewLedger(e.pool, 0)
	svc.Cfg.Answer.PriceInPerMTok = 1000
	job := aijobs.Job{Kind: KindAsk}
	job.Payload, _ = json.Marshal(Request{Query: "Taproot signatures?", Config: "A"})
	if _, err := svc.askHandler(context.Background(), job, nil); ai.ClassOf(err) != ai.ClassBudget {
		t.Errorf("over budget: %v", err)
	}
}
