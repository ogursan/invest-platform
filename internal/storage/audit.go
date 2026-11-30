package storage

import (
	"context"
	"encoding/json"

	"github.com/ogursan/invest-platform/internal/events"
)

func (s *Store) PendingEvents(ctx context.Context) ([]events.Event, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT envelope FROM outbox WHERE delivered = 0 ORDER BY occurred_at, event_id LIMIT 100")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]events.Event, 0)
	for rows.Next() {
		var body []byte
		var event events.Event
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(body, &event); err != nil {
			return nil, err
		}
		result = append(result, event)
	}
	return result, rows.Err()
}

func (s *Store) MarkDelivered(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE outbox SET delivered = 1 WHERE event_id = ?", id)
	return err
}

// RecordAudit is the bus subscriber. A single SQLite statement is an atomic
// transaction; retry after its commit is harmless thanks to the unique event ID.
func (s *Store) RecordAudit(ctx context.Context, event events.Event) error {
	envelope, err := json.Marshal(event)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO audit_events (event_id, name, occurred_at, problem_id, pool_id, envelope)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(event_id) DO NOTHING`, event.ID, event.Name, event.OccurredAt, event.ProblemID, event.PoolID, string(envelope))
	return err
}

func (s *Store) Events(ctx context.Context, actor User, problemID, poolID string) ([]events.Event, error) {
	if _, _, err := poolVisibility(actor); err != nil {
		return nil, err
	}
	if poolID != "" {
		if _, err := s.Pool(ctx, actor, poolID); err != nil {
			return nil, err
		}
	}
	if problemID != "" {
		if actor.Role == "investor" {
			visibility, args, _ := poolVisibility(actor)
			var visible bool
			err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pools p JOIN matches m ON m.id = p.match_id WHERE m.problem_id = ? AND `+visibility+")", append([]any{problemID}, args...)...).Scan(&visible)
			if err != nil {
				return nil, err
			}
			if !visible {
				return nil, ErrNotFound
			}
		} else if _, err := s.Problem(ctx, actor, problemID); err != nil {
			return nil, err
		}
	}
	result := make([]events.Event, 0)
	query := `SELECT a.envelope FROM audit_events a JOIN problems p ON p.id = a.problem_id WHERE 1 = 1`
	var args []any
	if problemID != "" {
		query += " AND a.problem_id = ?"
		args = append(args, problemID)
	}
	if poolID != "" {
		query += " AND a.pool_id = ?"
		args = append(args, poolID)
	}
	if actor.Role == "investor" {
		query += ` AND ((a.name = 'InvestmentAccepted' AND json_extract(a.envelope, '$.actor_id') = ?) OR a.name = 'ProfitDistributed')
			AND EXISTS (SELECT 1 FROM investments i WHERE i.pool_id = a.pool_id AND i.investor_id = ?)`
		args = append(args, actor.ID, actor.ID)
	}
	if actor.Role == "region" {
		query += " AND p.region_id = ?"
		args = append(args, actor.ID)
	}
	if actor.Role == "technologist" {
		query += ` AND (a.name = 'ProblemPublished' OR (a.name = 'SolutionMatched' AND EXISTS (
			SELECT 1 FROM matches m JOIN solutions s ON s.id = m.solution_id
			WHERE m.problem_id = p.id AND s.technologist_id = ?)))`
		args = append(args, actor.ID)
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY a.occurred_at, a.event_id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var body []byte
		var event events.Event
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(body, &event); err != nil {
			return nil, err
		}
		result = append(result, event)
	}
	return result, rows.Err()
}
