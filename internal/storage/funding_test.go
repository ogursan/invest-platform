package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"reflect"
	"sort"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/ogursan/invest-platform/internal/events"
)

var investor1 = User{ID: "investor-1", Role: "investor"}
var investor2 = User{ID: "investor-2", Role: "investor"}

func newPool(t *testing.T, s *Store, target Money) Pool {
	t.Helper()
	p := newProblem(t, s)
	solution := newSolution(t, s, p, technologist)
	m, err := s.CreateMatch(context.Background(), expert, p.ID, solution.ID)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := s.CreatePool(context.Background(), region, m.ID, target)
	if err != nil {
		t.Fatal(err)
	}
	return pool
}

func invest(t *testing.T, s *Store, actor User, poolID string, amount Money, key string) Investment {
	t.Helper()
	i, replay, err := s.CreateInvestment(context.Background(), actor, poolID, amount, key)
	if err != nil || replay {
		t.Fatalf("investment=%+v replay=%v err=%v", i, replay, err)
	}
	return i
}

func TestFundingAndIdempotencyPersistence(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "funding.db")
	s := openTestStore(t, path)
	p := newPool(t, s, 1000000)
	if p.Status != "open" || p.FundedAmount != 0 || p.RegionID != region.ID {
		t.Fatalf("new pool=%+v", p)
	}
	a := invest(t, s, investor1, p.ID, 600000, "shared")
	b := invest(t, s, investor2, p.ID, 400000, "shared")
	if a.ID == b.ID || a.InvestorID != investor1.ID || b.InvestorID != investor2.ID || a.Status != "accepted" {
		t.Fatalf("investments=%+v %+v", a, b)
	}
	current, err := s.Pool(ctx, investor1, p.ID)
	if err != nil || current.FundedAmount != 1000000 || current.Status != "funded" || current.MyInvestedAmount != 600000 {
		t.Fatalf("funded=%+v %v", current, err)
	}
	if _, _, err := s.CreateInvestment(ctx, investor1, p.ID, 1, "new"); !errors.Is(err, ErrPoolClosed) {
		t.Fatal(err)
	}
	if _, _, err := s.CreateInvestment(ctx, investor1, p.ID, 1, "shared"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTestStore(t, path)
	got, replay, err := s.CreateInvestment(ctx, investor1, p.ID, 600000, "shared")
	if err != nil || !replay || got != a {
		t.Fatalf("replay=%+v %v %v", got, replay, err)
	}
	countRows(t, s, "investments", 2)
	countRows(t, s, "investment_keys", 2)
	countRows(t, s, "outbox", 4)
	countRows(t, s, "audit_events", 0)
	// Restart recovers pending financial events and a crash before ack deduplicates.
	bus := &events.Bus{}
	bus.Subscribe(s.RecordAudit)
	outbox := &failAck{Store: s, fail: true}
	d := events.Dispatcher{Outbox: outbox, Bus: bus}
	if err := d.DispatchOnce(ctx); err == nil {
		t.Fatal("expected ack failure")
	}
	countRows(t, s, "audit_events", 4)
	outbox.fail = false
	if err := d.DispatchOnce(ctx); err != nil {
		t.Fatal(err)
	}
	countRows(t, s, "audit_events", 4)
	if pending, err := s.PendingEvents(ctx); err != nil || len(pending) != 0 {
		t.Fatalf("pending=%v %v", pending, err)
	}
	financial, err := s.Events(ctx, expert, "", p.ID)
	if err != nil || len(financial) != 2 {
		t.Fatalf("financial=%v %v", financial, err)
	}
	for index, i := range []Investment{a, b} {
		e := financial[index]
		if e.Name != "InvestmentAccepted" || e.Version != 1 || e.ActorID != i.InvestorID || e.ProblemID != p.ProblemID || e.PoolID == nil || *e.PoolID != p.ID || e.OccurredAt != i.CreatedAt || e.ID == "" {
			t.Fatalf("event=%+v", e)
		}
		var payload map[string]string
		if err := json.Unmarshal(e.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		amount, funded, status := "600000", "600000", "open"
		if index == 1 {
			amount, funded, status = "400000", "1000000", "funded"
		}
		want := map[string]string{"investment_id": i.ID, "pool_id": p.ID, "investor_id": i.InvestorID, "amount": amount, "funded_amount": funded, "pool_status": status}
		if !reflect.DeepEqual(payload, want) {
			t.Fatalf("payload=%v want=%v", payload, want)
		}
	}
}

func TestFundingBoundsKeysAndFailures(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "bounds.db"))
	p := newPool(t, s, math.MaxInt64)
	if _, err := s.CreatePool(ctx, region, p.MatchID, 1); !errors.Is(err, ErrPoolAlreadyExists) {
		t.Fatal(err)
	}
	if _, err := s.CreatePool(ctx, User{ID: "region-2", Role: "region"}, p.MatchID, 1); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := s.CreatePool(ctx, region, "unknown", 1); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := s.CreatePool(ctx, region, p.MatchID, 0); !errors.Is(err, ErrInvalidAmount) {
		t.Fatal(err)
	}
	for _, actor := range []User{expert, technologist, investor1} {
		if _, err := s.CreatePool(ctx, actor, p.MatchID, 1); !errors.Is(err, ErrForbidden) {
			t.Fatal(err)
		}
	}
	for _, actor := range []User{region, expert, technologist} {
		if _, _, err := s.CreateInvestment(ctx, actor, p.ID, 1, "x"); !errors.Is(err, ErrForbidden) {
			t.Fatal(err)
		}
	}
	for _, amount := range []Money{0, -1, math.MinInt64} {
		if _, _, err := s.CreateInvestment(ctx, investor1, p.ID, amount, "x"); !errors.Is(err, ErrInvalidAmount) {
			t.Fatal(err)
		}
	}
	invest(t, s, investor1, p.ID, 1, "Key")
	if _, _, err := s.CreateInvestment(ctx, investor1, p.ID, math.MaxInt64, "retryable"); !errors.Is(err, ErrPoolTargetExceeded) {
		t.Fatal(err)
	}
	// Failed operations do not reserve keys; case-sensitive keys are distinct.
	invest(t, s, investor1, p.ID, 1, "retryable")
	invest(t, s, investor1, p.ID, 1, "key")
	invest(t, s, investor1, p.ID, math.MaxInt64-3, "last")
	current, err := s.Pool(ctx, investor1, p.ID)
	if err != nil || current.FundedAmount != math.MaxInt64 || current.MyInvestedAmount != math.MaxInt64 || current.Status != "funded" {
		t.Fatalf("max=%+v %v", current, err)
	}
	if _, _, err := s.CreateInvestment(ctx, investor2, p.ID, 1, "new"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	other := newPool(t, s, 10)
	invest(t, s, investor1, other.ID, 1, "Key")
	invest(t, s, investor1, other.ID, 1, "another")
	invest(t, s, investor2, other.ID, 1, "Key")
	current, err = s.Pool(ctx, investor1, other.ID)
	if err != nil || current.MyInvestedAmount != 2 || current.FundedAmount != 3 {
		t.Fatalf("scope=%+v %v", current, err)
	}
}

// Public matches are always confirmed. Simulate damaged/legacy state to test
// the service guard independently of the schema's stronger CHECK constraint.
func setMatchStatus(t *testing.T, s *Store, id, status string) {
	t.Helper()
	conn, err := s.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(context.Background(), "PRAGMA ignore_check_constraints = ON"); err != nil {
		t.Fatal(err)
	}
	defer conn.ExecContext(context.Background(), "PRAGMA ignore_check_constraints = OFF")
	if _, err := conn.ExecContext(context.Background(), "UPDATE matches SET status = ? WHERE id = ?", status, id); err != nil {
		t.Fatal(err)
	}
}

func TestFundingUnconfirmedGuardAndAtomicRollback(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "rollback.db"))
	p := newPool(t, s, 10)
	setMatchStatus(t, s, p.MatchID, "pending")
	if _, err := s.CreatePool(ctx, region, p.MatchID, 10); !errors.Is(err, ErrMatchNotConfirmed) {
		t.Fatal(err)
	}
	if _, _, err := s.CreateInvestment(ctx, investor1, p.ID, 1, "one"); !errors.Is(err, ErrMatchNotConfirmed) {
		t.Fatal(err)
	}
	countRows(t, s, "investments", 0)
	countRows(t, s, "investment_keys", 0)
	countRows(t, s, "outbox", 2)
	setMatchStatus(t, s, p.MatchID, "confirmed")
	if _, err := s.db.Exec(`CREATE TRIGGER fail_funding_event BEFORE INSERT ON outbox BEGIN SELECT RAISE(ABORT, 'injected'); END`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateInvestment(ctx, investor1, p.ID, 10, "one"); err == nil {
		t.Fatal("expected outbox failure")
	}
	countRows(t, s, "investments", 0)
	countRows(t, s, "investment_keys", 0)
	countRows(t, s, "outbox", 2)
	current, err := s.Pool(ctx, region, p.ID)
	if err != nil || current.FundedAmount != 0 || current.Status != "open" {
		t.Fatalf("partial state=%+v %v", current, err)
	}
	if _, err := s.db.Exec("DROP TRIGGER fail_funding_event"); err != nil {
		t.Fatal(err)
	}
	i := invest(t, s, investor1, p.ID, 10, "one")
	setMatchStatus(t, s, p.MatchID, "pending")
	got, replay, err := s.CreateInvestment(ctx, investor1, p.ID, 10, "one")
	if err != nil || !replay || got != i {
		t.Fatalf("replay must precede state guards: %+v %v %v", got, replay, err)
	}
}

func TestConcurrentFundingAcrossConnections(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		sameKey, participants bool
		amount                Money
		wantError             error
	}{
		{"same key", true, false, 10, nil},
		{"over remaining", false, false, 7, ErrPoolTargetExceeded},
		{"close hidden", false, false, 10, ErrNotFound},
		{"close participants", false, true, 8, ErrPoolClosed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "race.db")
			s1, s2 := openTestStore(t, path), openTestStore(t, path)
			p := newPool(t, s1, 10)
			initial := 0
			if tc.participants {
				invest(t, s1, investor1, p.ID, 1, "initial")
				invest(t, s1, investor2, p.ID, 1, "initial")
				initial = 2
			}
			type outcome struct {
				investment Investment
				replay     bool
				err        error
			}
			start, results := make(chan struct{}), make(chan outcome, 2)
			var wg sync.WaitGroup
			for n := range 2 {
				wg.Go(func() {
					<-start
					store, actor := s1, investor1
					if n == 1 {
						store = s2
						if !tc.sameKey {
							actor = investor2
						}
					}
					i, replay, err := store.CreateInvestment(context.Background(), actor, p.ID, tc.amount, "concurrent")
					results <- outcome{i, replay, err}
				})
			}
			close(start)
			wg.Wait()
			close(results)
			created, replays, rejected := 0, 0, 0
			var ids []string
			for result := range results {
				if result.err != nil {
					if !errors.Is(result.err, tc.wantError) {
						t.Fatalf("unexpected error: %v", result.err)
					}
					rejected++
				} else {
					ids = append(ids, result.investment.ID)
					if result.replay {
						replays++
					} else {
						created++
					}
				}
			}
			if created != 1 || (tc.sameKey && (replays != 1 || ids[0] != ids[1])) || (!tc.sameKey && rejected != 1) {
				t.Fatalf("created=%d replays=%d rejected=%d ids=%v", created, replays, rejected, ids)
			}
			countRows(t, s1, "investments", initial+1)
			countRows(t, s1, "investment_keys", initial+1)
			countRows(t, s1, "outbox", initial+3)
			current, err := s1.Pool(context.Background(), region, p.ID)
			if err != nil || current.FundedAmount != Money(initial)+tc.amount {
				t.Fatalf("balance=%+v %v", current, err)
			}
		})
	}
}

func TestFundingOrderingAndUpgradeStage3(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "upgrade.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	source := fstest.MapFS{}
	for _, name := range []string{"001_users.sql", "002_seed_users.sql", "003_matching_audit.sql"} {
		body, err := migrations.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		source["migrations/"+name] = &fstest.MapFile{Data: body}
	}
	if err := migrate(ctx, db, source); err != nil {
		t.Fatal(err)
	}
	legacy := &Store{db: db}
	p := newProblem(t, legacy)
	solution := newSolution(t, legacy, p, technologist)
	m, err := legacy.CreateMatch(ctx, expert, p.ID, solution.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Use the stage-3 subscriber shape; RecordAudit now requires migration 004.
	if _, err := db.Exec(`INSERT INTO audit_events (event_id, name, occurred_at, problem_id, envelope) SELECT event_id, json_extract(envelope, '$.name'), occurred_at, json_extract(envelope, '$.problem_id'), envelope FROM outbox`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE users SET name='Saved stage3 name' WHERE id='region-1'"); err != nil {
		t.Fatal(err)
	}
	snapshot := func(db *sql.DB, query string) []string {
		t.Helper()
		rows, err := db.Query(query)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var result []string
		for rows.Next() {
			var value string
			if err := rows.Scan(&value); err != nil {
				t.Fatal(err)
			}
			result = append(result, value)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return result
	}
	queries := []string{"SELECT version || applied_at FROM schema_migrations ORDER BY version LIMIT 3", "SELECT envelope FROM audit_events ORDER BY event_id", "SELECT envelope || delivered FROM outbox ORDER BY event_id"}
	before := make([][]string, len(queries))
	for n, query := range queries {
		before[n] = snapshot(db, query)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s := openTestStore(t, path)
	for n, query := range queries {
		if after := snapshot(s.db, query); !reflect.DeepEqual(before[n], after) {
			t.Fatalf("upgrade changed %s: %v -> %v", query, before[n], after)
		}
	}
	countRows(t, s, "schema_migrations", 4)
	countRows(t, s, "problems", 1)
	countRows(t, s, "solutions", 1)
	countRows(t, s, "matches", 1)
	user, err := s.User(ctx, region.ID)
	if err != nil || user.Name != "Saved stage3 name" {
		t.Fatalf("user=%+v %v", user, err)
	}
	pool, err := s.CreatePool(ctx, region, m.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	a := invest(t, s, investor1, pool.ID, 1, "a")
	b := invest(t, s, investor1, pool.ID, 1, "b")
	other := newPool(t, s, 10)
	for _, table := range []string{"pools", "investments"} {
		if _, err := s.db.Exec("UPDATE " + table + " SET created_at = '2026-11-30T00:00:00.000000000Z'"); err != nil {
			t.Fatal(err)
		}
	}
	items, err := s.Investments(ctx, expert, pool.ID)
	want := []string{a.ID, b.ID}
	sort.Strings(want)
	if err != nil || len(items) != 2 || items[0].ID != want[0] || items[1].ID != want[1] {
		t.Fatalf("investment order=%v %v", items, err)
	}
	pools, err := s.Pools(ctx, expert)
	want = []string{pool.ID, other.ID}
	sort.Strings(want)
	if err != nil || len(pools) != 2 || pools[0].ID != want[0] || pools[1].ID != want[1] {
		t.Fatalf("pool order=%v %v", pools, err)
	}
}
