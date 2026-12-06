//go:build integration

package aijobs

import (
	"context"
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
	if err := l.Settle(ctx, a, ai.Usage{InputTokens: 1000, CostUSD: 0.2, CostReported: true}, 1); err != nil {
		t.Fatal(err)
	}
	b, err := l.Reserve(ctx, 0, "answer", "openrouter", "m", 0.5)
	if err != nil {
		t.Fatal(err)
	}
	// No reported cost: the estimate is kept as the cost.
	if err := l.Settle(ctx, b, ai.Usage{InputTokens: 10}, 1); err != nil {
		t.Fatal(err)
	}
	c, err := l.Reserve(ctx, 0, "answer", "openrouter", "m", 0.3)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Release(ctx, c); err != nil {
		t.Fatal(err)
	}
	if spent, _ := l.Spent(ctx); spent < 0.699999 || spent > 0.700001 {
		t.Errorf("spent %v; want 0.7", spent)
	}
	if err := l.Settle(ctx, a, ai.Usage{}, 1); err == nil {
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
	if err := l.Settle(ctx, r, ai.Usage{InputTokens: 831, OutputTokens: 12}.WithListPrice(luna), 1); err != nil {
		t.Fatal(err)
	}
	if spent, _ := l.Spent(ctx); spent < 0.0000890 || spent > 0.0000892 {
		t.Errorf("spent %v; want the list-price cost 0.0000891", spent)
	}
}
