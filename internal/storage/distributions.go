package storage

import (
	"context"
	"database/sql"
	"errors"
	"math"
)

type Distribution struct {
	ID            string   `json:"id"`
	PoolID        string   `json:"pool_id"`
	ProfitAmount  Money    `json:"profit_amount"`
	TotalInvested Money    `json:"total_invested"`
	Status        string   `json:"status"`
	CreatedAt     string   `json:"created_at"`
	Payouts       []Payout `json:"payouts"`
}

func (d Distribution) Projection(actor User) any {
	if actor.Role != "investor" {
		return d
	}
	for _, payout := range d.Payouts {
		if payout.InvestorID == actor.ID {
			return map[string]any{
				"id": d.ID, "pool_id": d.PoolID, "created_at": d.CreatedAt, "status": d.Status,
				"my_invested_amount": payout.InvestedAmount, "my_amount": payout.Amount,
			}
		}
	}
	return nil
}

const distributionColumns = "id, pool_id, profit_amount, total_invested, status, created_at"

func scanDistribution(row scanner) (Distribution, error) {
	var d Distribution
	err := row.Scan(&d.ID, &d.PoolID, &d.ProfitAmount, &d.TotalInvested, &d.Status, &d.CreatedAt)
	return d, err
}

type querier interface {
	rowQuerier
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func readPayouts(ctx context.Context, db querier, distributionID string) ([]Payout, error) {
	rows, err := db.QueryContext(ctx, "SELECT investor_id, invested_amount, amount FROM payouts WHERE distribution_id = ? ORDER BY investor_id", distributionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]Payout, 0)
	for rows.Next() {
		var payout Payout
		if err := rows.Scan(&payout.InvestorID, &payout.InvestedAmount, &payout.Amount); err != nil {
			return nil, err
		}
		result = append(result, payout)
	}
	return result, rows.Err()
}

func readDistribution(ctx context.Context, db querier, id string) (Distribution, error) {
	d, err := scanDistribution(db.QueryRowContext(ctx, "SELECT "+distributionColumns+" FROM distributions WHERE id = ?", id))
	if err != nil {
		return Distribution{}, err
	}
	d.Payouts, err = readPayouts(ctx, db, id)
	return d, err
}

func (s *Store) Distributions(ctx context.Context, actor User, poolID string) ([]Distribution, error) {
	if actor.Role != "region" && actor.Role != "expert" && actor.Role != "investor" {
		return nil, ErrForbidden
	}
	if _, err := s.Pool(ctx, actor, poolID); err != nil {
		return nil, err
	}
	query := "SELECT " + distributionColumns + " FROM distributions d WHERE pool_id = ?"
	args := []any{poolID}
	if actor.Role == "investor" {
		query += " AND EXISTS (SELECT 1 FROM payouts p WHERE p.distribution_id = d.id AND p.investor_id = ?)"
		args = append(args, actor.ID)
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY created_at, id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]Distribution, 0)
	for rows.Next() {
		d, err := scanDistribution(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Release the connection before reading immutable payouts (no nested cursors).
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range result {
		result[i].Payouts, err = readPayouts(ctx, s.db, result[i].ID)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

// CreateProfit atomically records a completed distribution, every payout, the
// replay key and its event. Open configures BEGIN IMMEDIATE before any reads.
func (s *Store) CreateProfit(ctx context.Context, actor User, poolID string, amount Money, key string) (Distribution, bool, error) {
	if actor.Role != "region" {
		return Distribution{}, false, ErrForbidden
	}
	if amount <= 0 {
		return Distribution{}, false, ErrInvalidAmount
	}
	if err := ValidateIdempotencyKey(key); err != nil {
		return Distribution{}, false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Distribution{}, false, err
	}
	defer tx.Rollback()
	p, err := readPool(ctx, tx, actor, poolID)
	if err != nil {
		return Distribution{}, false, err
	}
	var previousID string
	var previousAmount Money
	err = tx.QueryRowContext(ctx, "SELECT distribution_id, amount FROM profit_keys WHERE pool_id = ? AND key = ?", poolID, key).Scan(&previousID, &previousAmount)
	if err == nil {
		if amount != previousAmount {
			return Distribution{}, false, ErrIdempotencyConflict
		}
		d, err := readDistribution(ctx, tx, previousID)
		return d, true, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Distribution{}, false, err
	}
	if p.Status != "funded" {
		return Distribution{}, false, ErrPoolNotFunded
	}
	if amount > math.MaxInt64-p.TotalProfitAmount {
		return Distribution{}, false, ErrAmountOverflow
	}
	rows, err := tx.QueryContext(ctx, "SELECT investor_id, amount FROM investments WHERE pool_id = ?", poolID)
	if err != nil {
		return Distribution{}, false, err
	}
	var investments []Investment
	for rows.Next() {
		var investment Investment
		if err := rows.Scan(&investment.InvestorID, &investment.Amount); err != nil {
			rows.Close()
			return Distribution{}, false, err
		}
		investments = append(investments, investment)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return Distribution{}, false, err
	}
	payouts, err := Distribute(amount, p.TargetAmount, investments)
	if err != nil {
		return Distribution{}, false, err
	}
	d := Distribution{ID: newID("distribution"), PoolID: poolID, ProfitAmount: amount, TotalInvested: p.TargetAmount, Status: "completed", CreatedAt: timestamp(), Payouts: payouts}
	if _, err := tx.ExecContext(ctx, "INSERT INTO distributions ("+distributionColumns+") VALUES (?, ?, ?, ?, ?, ?)", d.ID, d.PoolID, d.ProfitAmount, d.TotalInvested, d.Status, d.CreatedAt); err != nil {
		return Distribution{}, false, err
	}
	// Every nonnegative personal payout total is bounded by the pool profit total
	// checked above, so no independent, potentially divergent totals are stored.
	for _, payout := range payouts {
		if _, err := tx.ExecContext(ctx, "INSERT INTO payouts (distribution_id, investor_id, invested_amount, amount) VALUES (?, ?, ?, ?)", d.ID, payout.InvestorID, payout.InvestedAmount, payout.Amount); err != nil {
			return Distribution{}, false, err
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO profit_keys (pool_id, key, amount, distribution_id) VALUES (?, ?, ?, ?)", poolID, key, amount, d.ID); err != nil {
		return Distribution{}, false, err
	}
	if err := appendPoolEvent(ctx, tx, "ProfitDistributed", actor.ID, p.ProblemID, &p.ID, d.CreatedAt, map[string]any{
		"distribution_id": d.ID, "pool_id": poolID, "profit_amount": amount, "total_invested": d.TotalInvested, "payouts": payouts,
	}); err != nil {
		return Distribution{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Distribution{}, false, err
	}
	return d, false, nil
}
