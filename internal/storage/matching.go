package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/ogursan/invest-platform/internal/events"
)

var (
	ErrForbidden        = errors.New("forbidden")
	ErrNotFound         = errors.New("not_found")
	ErrProblemMatched   = errors.New("problem_already_matched")
	ErrSolutionMismatch = errors.New("solution_problem_mismatch")
)

type Problem struct {
	ID          string  `json:"id"`
	RegionID    string  `json:"region_id"`
	Title       string  `json:"title"`
	Description string  `json:"description"`
	Status      string  `json:"status"`
	MatchID     *string `json:"match_id"`
	CreatedAt   string  `json:"created_at"`
}

type Solution struct {
	ID             string `json:"id"`
	ProblemID      string `json:"problem_id"`
	TechnologistID string `json:"technologist_id"`
	Title          string `json:"title"`
	Description    string `json:"description"`
	Status         string `json:"status"`
	CreatedAt      string `json:"created_at"`
}

type Match struct {
	ID         string `json:"id"`
	ProblemID  string `json:"problem_id"`
	SolutionID string `json:"solution_id"`
	ExpertID   string `json:"expert_id"`
	Status     string `json:"status"`
	CreatedAt  string `json:"created_at"`
}

// Fixed precision makes SQLite's lexical ordering chronological, even at whole seconds.
func timestamp() string          { return time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z") }
func newID(prefix string) string { return prefix + "-" + rand.Text() }

type scanner interface{ Scan(...any) error }

func scanProblem(row scanner) (Problem, error) {
	var p Problem
	err := row.Scan(&p.ID, &p.RegionID, &p.Title, &p.Description, &p.Status, &p.MatchID, &p.CreatedAt)
	return p, err
}

func scanSolution(row scanner) (Solution, error) {
	var s Solution
	err := row.Scan(&s.ID, &s.ProblemID, &s.TechnologistID, &s.Title, &s.Description, &s.Status, &s.CreatedAt)
	return s, err
}

const problemColumns = "id, region_id, title, description, status, match_id, created_at"
const solutionColumns = "id, problem_id, technologist_id, title, description, status, created_at"

func canReadProblems(actor User) bool {
	return actor.Role == "region" || actor.Role == "technologist" || actor.Role == "expert"
}

func visibleProblem(p Problem, actor User, err error) (Problem, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return Problem{}, ErrNotFound
	}
	if err != nil {
		return Problem{}, err
	}
	if actor.Role == "region" && p.RegionID != actor.ID {
		return Problem{}, ErrNotFound
	}
	return p, nil
}

func (s *Store) Problem(ctx context.Context, actor User, id string) (Problem, error) {
	if !canReadProblems(actor) {
		return Problem{}, ErrForbidden
	}
	p, err := scanProblem(s.db.QueryRowContext(ctx, "SELECT "+problemColumns+" FROM problems WHERE id = ?", id))
	return visibleProblem(p, actor, err)
}

func (s *Store) Problems(ctx context.Context, actor User) ([]Problem, error) {
	if !canReadProblems(actor) {
		return nil, ErrForbidden
	}
	query := "SELECT " + problemColumns + " FROM problems"
	var args []any
	if actor.Role == "region" {
		query += " WHERE region_id = ?"
		args = append(args, actor.ID)
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY created_at, id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]Problem, 0)
	for rows.Next() {
		p, err := scanProblem(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, p)
	}
	return result, rows.Err()
}

func (s *Store) CreateProblem(ctx context.Context, actor User, title, description string) (Problem, error) {
	if actor.Role != "region" {
		return Problem{}, ErrForbidden
	}
	p := Problem{ID: newID("problem"), RegionID: actor.ID, Title: title, Description: description, Status: "published", CreatedAt: timestamp()}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Problem{}, err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, "INSERT INTO problems ("+problemColumns+") VALUES (?, ?, ?, ?, ?, NULL, ?)", p.ID, p.RegionID, p.Title, p.Description, p.Status, p.CreatedAt)
	if err != nil {
		return Problem{}, err
	}
	if err := appendEvent(ctx, tx, "ProblemPublished", actor.ID, p.ID, p.CreatedAt, map[string]string{
		"problem_id": p.ID, "region_id": p.RegionID, "title": p.Title, "description": p.Description,
	}); err != nil {
		return Problem{}, err
	}
	if err := tx.Commit(); err != nil {
		return Problem{}, err
	}
	return p, nil
}

func (s *Store) Solutions(ctx context.Context, actor User, problemID string) ([]Solution, error) {
	if _, err := s.Problem(ctx, actor, problemID); err != nil {
		return nil, err
	}
	query := "SELECT " + solutionColumns + " FROM solutions WHERE problem_id = ?"
	args := []any{problemID}
	if actor.Role == "technologist" {
		query += " AND technologist_id = ?"
		args = append(args, actor.ID)
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY created_at, id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]Solution, 0)
	for rows.Next() {
		solution, err := scanSolution(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, solution)
	}
	return result, rows.Err()
}

func (s *Store) CreateSolution(ctx context.Context, actor User, problemID, title, description string) (Solution, error) {
	if actor.Role != "technologist" {
		return Solution{}, ErrForbidden
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Solution{}, err
	}
	defer tx.Rollback()
	p, err := scanProblem(tx.QueryRowContext(ctx, "SELECT "+problemColumns+" FROM problems WHERE id = ?", problemID))
	if errors.Is(err, sql.ErrNoRows) {
		return Solution{}, ErrNotFound
	}
	if err != nil {
		return Solution{}, err
	}
	if p.Status != "published" {
		return Solution{}, ErrProblemMatched
	}
	solution := Solution{ID: newID("solution"), ProblemID: p.ID, TechnologistID: actor.ID, Title: title, Description: description, Status: "proposed", CreatedAt: timestamp()}
	_, err = tx.ExecContext(ctx, "INSERT INTO solutions ("+solutionColumns+") VALUES (?, ?, ?, ?, ?, ?, ?)", solution.ID, p.ID, actor.ID, title, description, solution.Status, solution.CreatedAt)
	if err != nil {
		return Solution{}, err
	}
	if err := tx.Commit(); err != nil {
		return Solution{}, err
	}
	return solution, nil
}

func (s *Store) CreateMatch(ctx context.Context, actor User, problemID, solutionID string) (Match, error) {
	if actor.Role != "expert" {
		return Match{}, ErrForbidden
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Match{}, err
	}
	defer tx.Rollback()
	p, err := scanProblem(tx.QueryRowContext(ctx, "SELECT "+problemColumns+" FROM problems WHERE id = ?", problemID))
	if errors.Is(err, sql.ErrNoRows) {
		return Match{}, ErrNotFound
	}
	if err != nil {
		return Match{}, err
	}
	solution, err := scanSolution(tx.QueryRowContext(ctx, "SELECT "+solutionColumns+" FROM solutions WHERE id = ?", solutionID))
	if errors.Is(err, sql.ErrNoRows) {
		return Match{}, ErrNotFound
	}
	if err != nil {
		return Match{}, err
	}
	if p.Status != "published" {
		return Match{}, ErrProblemMatched
	}
	if solution.ProblemID != p.ID {
		return Match{}, ErrSolutionMismatch
	}
	m := Match{ID: newID("match"), ProblemID: p.ID, SolutionID: solution.ID, ExpertID: actor.ID, Status: "confirmed", CreatedAt: timestamp()}
	_, err = tx.ExecContext(ctx, "INSERT INTO matches (id, problem_id, solution_id, expert_id, status, created_at) VALUES (?, ?, ?, ?, ?, ?)", m.ID, m.ProblemID, m.SolutionID, m.ExpertID, m.Status, m.CreatedAt)
	if err != nil {
		return Match{}, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE problems SET status = 'matched', match_id = ? WHERE id = ?", m.ID, p.ID); err != nil {
		return Match{}, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE solutions SET status = 'matched' WHERE id = ?", solution.ID); err != nil {
		return Match{}, err
	}
	if err := appendEvent(ctx, tx, "SolutionMatched", actor.ID, p.ID, m.CreatedAt, map[string]string{
		"match_id": m.ID, "problem_id": p.ID, "solution_id": solution.ID, "technologist_id": solution.TechnologistID, "expert_id": actor.ID,
	}); err != nil {
		return Match{}, err
	}
	if err := tx.Commit(); err != nil {
		return Match{}, err
	}
	return m, nil
}

func appendEvent(ctx context.Context, tx *sql.Tx, name, actorID, problemID, at string, payload any) error {
	return appendPoolEvent(ctx, tx, name, actorID, problemID, nil, at, payload)
}

func appendPoolEvent(ctx context.Context, tx *sql.Tx, name, actorID, problemID string, poolID *string, at string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	event := events.Event{ID: newID("event"), Name: name, Version: 1, OccurredAt: at, ActorID: actorID, ProblemID: problemID, PoolID: poolID, Payload: body}
	envelope, err := json.Marshal(event)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO outbox (event_id, occurred_at, envelope) VALUES (?, ?, ?)", event.ID, event.OccurredAt, string(envelope))
	return err
}
