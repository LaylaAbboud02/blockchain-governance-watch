//go:build integration

package aijobs

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/testenv"
)

func TestLedgerNeverExceedsTheLimitConcurrently(t *testing.T) {
	pool := testenv.ResetDatabase(t)
	ctx := context.Background()
	l := NewLedger(pool, 1.0)
	var wg sync.WaitGroup
	var mu sync.Mutex
	granted, refused := 0, 0
	for range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := l.Reserve(ctx, 0, "embed", "mock", "m", 0.1)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				granted++
			case IsBudgetError(err):
				refused++
			default:
				t.Errorf("Reserve: %v", err)
			}
		}()
	}
	wg.Wait()
	if granted != 10 || refused != 20 {
		t.Fatalf("granted %d, refused %d; want 10 and 20", granted, refused)
	}
	if spent, err := l.Spent(ctx); err != nil || spent < 0.999999 || spent > 1.000001 {
		t.Errorf("spent %v, %v", spent, err)
	}
}

func TestLedgerSettleAndRelease(t *testing.T) {
	pool := testenv.ResetDatabase(t)
	ctx := context.Background()
	l := NewLedger(pool, 1.0)
	a, err := l.Reserve(ctx, 0, "embed", "openrouter", "m", 0.5)
	if err != nil {
		t.Fatal(err)
	}
	// The provider reported a lower cost: the difference becomes available.
	if err := l.Settle(ctx, a, ai.Billed{Usage: ai.Usage{InputTokens: 1000, CostUSD: 0.2, CostReported: true}}, 1); err != nil {
		t.Fatal(err)
	}
	b, err := l.Reserve(ctx, 0, "answer", "openrouter", "m", 0.5)
	if err != nil {
		t.Fatal(err)
	}
	// No reported cost: the estimate is kept as the cost.
	if err := l.Settle(ctx, b, ai.Billed{Usage: ai.Usage{InputTokens: 10}}, 1); err != nil {
		t.Fatal(err)
	}
	c, err := l.Reserve(ctx, 0, "answer", "openrouter", "m", 0.3)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Release(ctx, c, ReleaseNotSent); err != nil {
		t.Fatal(err)
	}
	if spent, _ := l.Spent(ctx); spent < 0.699999 || spent > 0.700001 {
		t.Errorf("spent %v; want 0.7", spent)
	}
	if err := l.Settle(ctx, a, ai.Billed{}, 1); err == nil {
		t.Error("a settled reservation was settled twice")
	}
	if _, err := l.Reserve(ctx, 0, "answer", "openrouter", "m", 0.31); !IsBudgetError(err) {
		t.Errorf("over-limit reservation: %v", err)
	}
}

// An unpriced call whose tokens cost more at list price than the estimate
// is settled at the list-price cost, never below it.
func TestLedgerNeverSettlesBelowListPriceCost(t *testing.T) {
	pool := testenv.ResetDatabase(t)
	ctx := context.Background()
	l := NewLedger(pool, 1.0)
	luna := ai.ModelSettings{PriceInPerMTok: 0.10, PriceOutPerMTok: 0.50}
	r, err := l.Reserve(ctx, 0, "extract", "openrouter", "m", 0.00005)
	if err != nil {
		t.Fatal(err)
	}
	// The first probe's extraction: 831 native input and 12 output tokens.
	if err := l.Settle(ctx, r, ai.Billed{Usage: ai.Usage{InputTokens: 831, OutputTokens: 12}.WithListPrice(luna)}, 1); err != nil {
		t.Fatal(err)
	}
	if spent, _ := l.Spent(ctx); spent < 0.0000890 || spent > 0.0000892 {
		t.Errorf("spent %v; want the list-price cost 0.0000891", spent)
	}
}

// TestLedgerAuditAndFailedCalls: a served call records its generation ID and
// serving provider; a confirmed HTTP 429 rejection is released; an uncertain
// failure keeps its estimate; a served but rejected response is settled with
// its billed usage and evidence.
func TestLedgerAuditAndFailedCalls(t *testing.T) {
	pool := testenv.ResetDatabase(t)
	ctx := context.Background()
	l := NewLedger(pool, 1.0)
	luna := ai.ModelSettings{PriceInPerMTok: 0.10, PriceOutPerMTok: 0.50}
	reserve := func() Reservation {
		r, err := l.Reserve(ctx, 0, "answer", "openrouter", "m", 0.1)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	ok, limited, timeout, rejected := reserve(), reserve(), reserve(), reserve()
	resp := ai.ChatResponse{Usage: ai.Usage{InputTokens: 100, CostUSD: 0.01, CostReported: true}, ID: "gen-1", Provider: "Azure", Model: "m"}
	if err := l.Settle(ctx, ok, resp.Billed(luna), 1); err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		r   Reservation
		err error
	}{
		{limited, &ai.Error{Class: ai.ClassRateLimited, Status: 429, NotBilled: "rate_limited"}},
		{timeout, &ai.Error{Class: ai.ClassRetryable, Message: "timeout"}},
		{rejected, &ai.Error{Class: ai.ClassPolicy, Billed: &ai.Billed{Usage: ai.Usage{InputTokens: 10, CostUSD: 0.02, CostReported: true},
			GenerationID: "gen-2", Provider: "Other"}, NotBilled: "rate_limited"}}, // billed evidence wins
	}
	for _, s := range steps {
		if err := l.SettleFailed(ctx, s.r, s.err, luna); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := pool.Query(ctx, `SELECT state, coalesce(cost_usd, 0)::float8, coalesce(generation_id, ''), coalesce(served_by, ''),
		coalesce(release_reason, '') FROM ai_usage ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var state, gen, by, reason string
		var cost float64
		if err := rows.Scan(&state, &cost, &gen, &by, &reason); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%s %.2f %s %s %s", state, cost, gen, by, reason))
	}
	want := []string{"settled 0.01 gen-1 Azure ", "released 0.00   rate_limited", "settled 0.10   ", "settled 0.02 gen-2 Other "}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("ledger rows\n%q\nwant\n%q", got, want)
	}
	if spent, _ := l.Spent(ctx); spent < 0.129999 || spent > 0.130001 {
		t.Errorf("spent %v; want 0.13", spent)
	}
}
