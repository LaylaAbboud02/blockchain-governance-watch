package aijobs

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/LaylaAbboud02/blockchain-governance-watch/internal/ai"
)

// budgetLock serializes reservations across workers (a PostgreSQL advisory
// lock held by the reserving transaction).
const budgetLock int64 = 0x62677762 // "bgwb"

// Ledger enforces the application budget (D-93). A call reserves its
// estimated cost before it runs and settles it with the reported usage
// afterwards. Reserved but unsettled amounts count as spent, so a crash after
// a call can never let spending exceed the limit.
type Ledger struct {
	pool     *pgxpool.Pool
	LimitUSD float64
}

// NewLedger returns a ledger with a spending limit in USD.
func NewLedger(pool *pgxpool.Pool, limitUSD float64) *Ledger {
	return &Ledger{pool: pool, LimitUSD: limitUSD}
}

// Reservation identifies a reserved amount.
type Reservation struct {
	ID          int64
	EstimateUSD float64
}

// Reserve reserves estimateUSD for one call (or one batch of calls). It
// fails with an ai.ClassBudget error, before any call, when the limit would
// be exceeded.
func (l *Ledger) Reserve(ctx context.Context, jobID int64, operation, provider, model string, estimateUSD float64) (Reservation, error) {
	if estimateUSD < 0 {
		return Reservation{}, fmt.Errorf("negative cost estimate %f", estimateUSD)
	}
	var job *int64
	if jobID > 0 {
		job = &jobID
	}
	var r Reservation
	err := pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, budgetLock); err != nil {
			return err
		}
		spent, err := spentTx(ctx, tx)
		if err != nil {
			return err
		}
		if spent+estimateUSD > l.LimitUSD+1e-9 {
			return &ai.Error{Class: ai.ClassBudget,
				Message: fmt.Sprintf("budget of $%.4f would be exceeded: $%.6f spent or reserved, $%.6f requested", l.LimitUSD, spent, estimateUSD)}
		}
		r.EstimateUSD = estimateUSD
		return tx.QueryRow(ctx, `INSERT INTO ai_usage (job_id, operation, provider, model, reserved_usd)
			VALUES ($1, $2, $3, $4, $5) RETURNING id`, job, operation, provider, model, estimateUSD).Scan(&r.ID)
	})
	return r, err
}

// Settle records the actual usage of a reservation. The provider's reported
// cost is used when there is one; otherwise the higher of the reservation's
// estimate and the usage's list-price cost (ai.Usage.WithListPrice), so an
// unpriced call is never settled below what its tokens cost.
func (l *Ledger) Settle(ctx context.Context, r Reservation, u ai.Usage, requests int) error {
	cost := r.EstimateUSD
	if u.CostReported {
		cost = u.CostUSD
	} else if u.CostUSD > cost {
		cost = u.CostUSD
	}
	tag, err := l.pool.Exec(ctx, `UPDATE ai_usage SET state = 'settled', cost_usd = $2, cost_reported = $3,
		input_tokens = $4, output_tokens = $5, reasoning_tokens = $6, requests = $7, settled_at = now()
		WHERE id = $1 AND state = 'reserved'`, r.ID, cost, u.CostReported, u.InputTokens, u.OutputTokens, u.ReasoningTokens, max(requests, 1))
	if err != nil {
		return fmt.Errorf("settling usage %d: %w", r.ID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("usage %d is not reserved", r.ID)
	}
	return nil
}

// Release frees a reservation whose call certainly did not reach the
// provider (for example a request rejected before sending). When in doubt,
// settle with the estimate instead.
func (l *Ledger) Release(ctx context.Context, r Reservation) error {
	_, err := l.pool.Exec(ctx, `UPDATE ai_usage SET state = 'released', settled_at = now() WHERE id = $1 AND state = 'reserved'`, r.ID)
	return err
}

// Spent returns the settled cost plus open reservations, in USD.
func (l *Ledger) Spent(ctx context.Context) (float64, error) {
	return spentTx(ctx, l.pool)
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func spentTx(ctx context.Context, q querier) (float64, error) {
	var spent float64
	err := q.QueryRow(ctx, `SELECT coalesce(sum(CASE state WHEN 'settled' THEN cost_usd
		WHEN 'reserved' THEN reserved_usd ELSE 0 END), 0)::float8 FROM ai_usage`).Scan(&spent)
	if err != nil {
		return 0, fmt.Errorf("reading spent budget: %w", err)
	}
	return spent, nil
}

// IsBudgetError reports whether err is a budget refusal.
func IsBudgetError(err error) bool {
	var e *ai.Error
	return errors.As(err, &e) && e.Class == ai.ClassBudget
}
