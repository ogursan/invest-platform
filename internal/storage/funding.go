package storage

import (
	"context"
	"database/sql"
	"errors"
)

var (
	ErrMatchNotConfirmed   = errors.New("match_not_confirmed")
	ErrPoolAlreadyExists   = errors.New("pool_already_exists")
	ErrPoolClosed          = errors.New("pool_closed")
	ErrPoolTargetExceeded  = errors.New("pool_target_exceeded")
	ErrIdempotencyConflict = errors.New("idempotency_conflict")
)

// Pool includes private relationship data used by the service. Only Projection
// is returned by HTTP so investor cards cannot leak these relationships.
type Pool struct {
	ID, MatchID, ProblemID, SolutionID, RegionID   string
	TargetAmount, FundedAmount                     Money
	Status, CreatedAt, ProblemTitle, SolutionTitle string
	MyInvestedAmount                               Money
	TotalProfitAmount, MyPayoutAmount              Money
	matchStatus                                    string
}

func (p Pool) Projection(actor User) map[string]any {
	result := map[string]any{
		"id": p.ID, "problem_title": p.ProblemTitle, "solution_title": p.SolutionTitle,
		"target_amount": p.TargetAmount, "funded_amount": p.FundedAmount,
		"status": p.Status, "created_at": p.CreatedAt,
	}
	if actor.Role == "investor" {
		if p.MyInvestedAmount > 0 {
			result["my_invested_amount"] = p.MyInvestedAmount
			result["my_payout_amount"] = p.MyPayoutAmount
		}
	} else {
		result["match_id"], result["problem_id"], result["solution_id"], result["region_id"] = p.MatchID, p.ProblemID, p.SolutionID, p.RegionID
		result["total_profit_amount"] = p.TotalProfitAmount
	}
	return result
}

type Investment struct {
	ID         string `json:"id"`
	PoolID     string `json:"pool_id"`
	InvestorID string `json:"investor_id"`
	Amount     Money  `json:"amount"`
	Status     string `json:"status"`
	CreatedAt  string `json:"created_at"`
}

// The caller supplies actor ID twice for the personal investment/payout sums.
const poolSelect = `SELECT p.id, p.match_id, m.problem_id, m.solution_id, problem.region_id,
	p.target_amount, p.funded_amount, p.status, p.created_at, problem.title, solution.title,
	COALESCE((SELECT SUM(i.amount) FROM investments i WHERE i.pool_id = p.id AND i.investor_id = ?), 0), m.status,
	COALESCE((SELECT SUM(d.profit_amount) FROM distributions d WHERE d.pool_id = p.id), 0),
	COALESCE((SELECT SUM(pay.amount) FROM payouts pay JOIN distributions d ON d.id = pay.distribution_id WHERE d.pool_id = p.id AND pay.investor_id = ?), 0)
	FROM pools p JOIN matches m ON m.id = p.match_id
	JOIN problems problem ON problem.id = m.problem_id JOIN solutions solution ON solution.id = m.solution_id`

// These aliases are shared by poolSelect and audit problem-filter visibility.
func poolVisibility(actor User) (string, []any, error) {
	switch actor.Role {
	case "region":
		return "problem.region_id = ?", []any{actor.ID}, nil
	case "technologist":
		return "solution.technologist_id = ?", []any{actor.ID}, nil
	case "expert":
		return "1 = 1", nil, nil
	case "investor":
		return "(p.status = 'open' OR EXISTS (SELECT 1 FROM investments i WHERE i.pool_id = p.id AND i.investor_id = ?))", []any{actor.ID}, nil
	default:
		return "", nil, ErrForbidden
	}
}

func scanPool(row scanner) (Pool, error) {
	var p Pool
	err := row.Scan(&p.ID, &p.MatchID, &p.ProblemID, &p.SolutionID, &p.RegionID,
		&p.TargetAmount, &p.FundedAmount, &p.Status, &p.CreatedAt, &p.ProblemTitle, &p.SolutionTitle, &p.MyInvestedAmount, &p.matchStatus, &p.TotalProfitAmount, &p.MyPayoutAmount)
	if errors.Is(err, sql.ErrNoRows) {
		return Pool{}, ErrNotFound
	}
	return p, err
}

type rowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readPool(ctx context.Context, db rowQuerier, actor User, id string) (Pool, error) {
	visibility, args, err := poolVisibility(actor)
	if err != nil {
		return Pool{}, err
	}
	params := append([]any{actor.ID, actor.ID, id}, args...)
	return scanPool(db.QueryRowContext(ctx, poolSelect+" WHERE p.id = ? AND "+visibility, params...))
}

func (s *Store) Pool(ctx context.Context, actor User, id string) (Pool, error) {
	return readPool(ctx, s.db, actor, id)
}

func (s *Store) Pools(ctx context.Context, actor User) ([]Pool, error) {
	visibility, args, err := poolVisibility(actor)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, poolSelect+" WHERE "+visibility+" ORDER BY p.created_at, p.id", append([]any{actor.ID, actor.ID}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]Pool, 0)
	for rows.Next() {
		p, err := scanPool(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, p)
	}
	return result, rows.Err()
}

func (s *Store) CreatePool(ctx context.Context, actor User, matchID string, target Money) (Pool, error) {
	if actor.Role != "region" {
		return Pool{}, ErrForbidden
	}
	if target <= 0 {
		return Pool{}, ErrInvalidAmount
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Pool{}, err
	}
	defer tx.Rollback()
	var owner, status string
	err = tx.QueryRowContext(ctx, `SELECT p.region_id, m.status FROM matches m JOIN problems p ON p.id = m.problem_id WHERE m.id = ?`, matchID).Scan(&owner, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return Pool{}, ErrNotFound
	}
	if err != nil {
		return Pool{}, err
	}
	if owner != actor.ID {
		return Pool{}, ErrNotFound
	}
	if status != "confirmed" {
		return Pool{}, ErrMatchNotConfirmed
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pools WHERE match_id = ?)", matchID).Scan(&exists); err != nil {
		return Pool{}, err
	}
	if exists {
		return Pool{}, ErrPoolAlreadyExists
	}
	id := newID("pool")
	_, err = tx.ExecContext(ctx, "INSERT INTO pools (id, match_id, target_amount, funded_amount, status, created_at) VALUES (?, ?, ?, 0, 'open', ?)", id, matchID, target, timestamp())
	if err != nil {
		return Pool{}, err
	}
	p, err := readPool(ctx, tx, actor, id)
	if err != nil {
		return Pool{}, err
	}
	if err := tx.Commit(); err != nil {
		return Pool{}, err
	}
	return p, nil
}

const investmentColumns = "id, pool_id, investor_id, amount, status, created_at"

func scanInvestment(row scanner) (Investment, error) {
	var i Investment
	err := row.Scan(&i.ID, &i.PoolID, &i.InvestorID, &i.Amount, &i.Status, &i.CreatedAt)
	return i, err
}

func (s *Store) Investments(ctx context.Context, actor User, poolID string) ([]Investment, error) {
	if actor.Role != "region" && actor.Role != "expert" && actor.Role != "investor" {
		return nil, ErrForbidden
	}
	if _, err := s.Pool(ctx, actor, poolID); err != nil {
		return nil, err
	}
	query := "SELECT " + investmentColumns + " FROM investments WHERE pool_id = ?"
	args := []any{poolID}
	if actor.Role == "investor" {
		query += " AND investor_id = ?"
		args = append(args, actor.ID)
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY created_at, id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]Investment, 0)
	for rows.Next() {
		i, err := scanInvestment(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, i)
	}
	return result, rows.Err()
}

// CreateInvestment returns replay=true only for a previously committed operation.
// BEGIN IMMEDIATE reserves the SQLite writer before visibility and balance reads.
func (s *Store) CreateInvestment(ctx context.Context, actor User, poolID string, amount Money, key string) (Investment, bool, error) {
	if actor.Role != "investor" {
		return Investment{}, false, ErrForbidden
	}
	if amount <= 0 {
		return Investment{}, false, ErrInvalidAmount
	}
	if err := ValidateIdempotencyKey(key); err != nil {
		return Investment{}, false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Investment{}, false, err
	}
	defer tx.Rollback()
	p, err := readPool(ctx, tx, actor, poolID)
	if err != nil {
		return Investment{}, false, err
	}
	var previousID string
	var previousAmount Money
	err = tx.QueryRowContext(ctx, "SELECT investment_id, amount FROM investment_keys WHERE pool_id = ? AND investor_id = ? AND key = ?", poolID, actor.ID, key).Scan(&previousID, &previousAmount)
	if err == nil {
		if amount != previousAmount {
			return Investment{}, false, ErrIdempotencyConflict
		}
		i, err := scanInvestment(tx.QueryRowContext(ctx, "SELECT "+investmentColumns+" FROM investments WHERE id = ?", previousID))
		return i, true, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Investment{}, false, err
	}
	if p.matchStatus != "confirmed" {
		return Investment{}, false, ErrMatchNotConfirmed
	}
	if p.Status != "open" {
		return Investment{}, false, ErrPoolClosed
	}
	if amount > p.TargetAmount-p.FundedAmount {
		return Investment{}, false, ErrPoolTargetExceeded
	}
	p.FundedAmount += amount
	if p.FundedAmount == p.TargetAmount {
		p.Status = "funded"
	}
	i := Investment{ID: newID("investment"), PoolID: poolID, InvestorID: actor.ID, Amount: amount, Status: "accepted", CreatedAt: timestamp()}
	if _, err := tx.ExecContext(ctx, "INSERT INTO investments ("+investmentColumns+") VALUES (?, ?, ?, ?, ?, ?)", i.ID, i.PoolID, i.InvestorID, i.Amount, i.Status, i.CreatedAt); err != nil {
		return Investment{}, false, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE pools SET funded_amount = ?, status = ? WHERE id = ?", p.FundedAmount, p.Status, p.ID); err != nil {
		return Investment{}, false, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO investment_keys (pool_id, investor_id, key, amount, investment_id) VALUES (?, ?, ?, ?, ?)", poolID, actor.ID, key, amount, i.ID); err != nil {
		return Investment{}, false, err
	}
	if err := appendPoolEvent(ctx, tx, "InvestmentAccepted", actor.ID, p.ProblemID, &p.ID, i.CreatedAt, map[string]any{
		"investment_id": i.ID, "pool_id": poolID, "investor_id": actor.ID,
		"amount": amount, "funded_amount": p.FundedAmount, "pool_status": p.Status,
	}); err != nil {
		return Investment{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Investment{}, false, err
	}
	return i, false, nil
}
