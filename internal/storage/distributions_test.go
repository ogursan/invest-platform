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

func profit(t *testing.T, s *Store, poolID string, amount Money, key string) Distribution {
	t.Helper()
	d, replay, err := s.CreateProfit(context.Background(), region, poolID, amount, key)
	if err != nil || replay {
		t.Fatalf("distribution=%+v replay=%v err=%v", d, replay, err)
	}
	return d
}

func TestProfitsPersistenceTotalsAndEvents(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "profits.db")
	s := openTestStore(t, path)
	p := newPool(t, s, 1000000)
	invest(t, s, investor1, p.ID, 200000, "shared")
	invest(t, s, investor1, p.ID, 400000, "second")
	invest(t, s, investor2, p.ID, 400000, "shared")
	a := profit(t, s, p.ID, 100000, "shared") // independent investment/profit namespaces
	want := []Payout{{investor1.ID, 600000, 60000}, {investor2.ID, 400000, 40000}}
	if a.Status != "completed" || a.TotalInvested != 1000000 || !reflect.DeepEqual(a.Payouts, want) {
		t.Fatal(a)
	}
	b := profit(t, s, p.ID, 100000, "new")
	if a.ID == b.ID {
		t.Fatal("different keys shared result")
	}
	card, err := s.Pool(ctx, investor1, p.ID)
	if err != nil || card.MyPayoutAmount != 120000 || card.TotalProfitAmount != 200000 || card.Status != "funded" {
		t.Fatalf("%+v %v", card, err)
	}
	countRows(t, s, "outbox", 7)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTestStore(t, path)
	got, replay, err := s.CreateProfit(ctx, region, p.ID, 100000, "shared")
	if err != nil || !replay || !reflect.DeepEqual(got, a) {
		t.Fatalf("replay=%+v %v %v", got, replay, err)
	}
	if _, _, err := s.CreateProfit(ctx, region, p.ID, 1, "shared"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatal(err)
	}
	countRows(t, s, "distributions", 2)
	countRows(t, s, "payouts", 4)
	countRows(t, s, "profit_keys", 2)
	countRows(t, s, "outbox", 7)
	bus := &events.Bus{}
	bus.Subscribe(s.RecordAudit)
	fail := true
	bus.Subscribe(func(_ context.Context, e events.Event) error {
		if fail && e.Name == "ProfitDistributed" {
			return errors.New("subscriber unavailable")
		}
		return nil
	})
	outbox := &failAck{Store: s, fail: true}
	dispatcher := events.Dispatcher{Outbox: outbox, Bus: bus}
	if err := dispatcher.DispatchOnce(ctx); err == nil {
		t.Fatal("expected delivery failure")
	}
	countRows(t, s, "audit_events", 7)
	if pending, err := s.PendingEvents(ctx); err != nil || len(pending) != 7 {
		t.Fatalf("pending=%v %v", pending, err)
	}
	fail = false
	outbox.fail = false
	if err := dispatcher.DispatchOnce(ctx); err != nil {
		t.Fatal(err)
	}
	countRows(t, s, "audit_events", 7)
	if pending, err := s.PendingEvents(ctx); err != nil || len(pending) != 0 {
		t.Fatalf("pending=%v %v", pending, err)
	}
	audit, err := s.Events(ctx, expert, "", p.ID)
	if err != nil || len(audit) != 5 {
		t.Fatalf("audit=%v %v", audit, err)
	}
	e := audit[3]
	if e.Name != "ProfitDistributed" || e.ActorID != region.ID || e.ProblemID != p.ProblemID || e.PoolID == nil || *e.PoolID != p.ID || e.Version != 1 || e.OccurredAt != a.CreatedAt || e.ID == "" {
		t.Fatal(e)
	}
	wantPayload, _ := json.Marshal(map[string]any{"distribution_id": a.ID, "pool_id": p.ID, "profit_amount": a.ProfitAmount, "total_invested": a.TotalInvested, "payouts": a.Payouts})
	if string(e.Payload) != string(wantPayload) {
		t.Fatalf("payload=%s want=%s", e.Payload, wantPayload)
	}
	// Full persisted payload survives investor output projection in HTTP tests.
	for _, actor := range []User{region, expert, investor1, investor2} {
		items, err := s.Distributions(ctx, actor, p.ID)
		if err != nil || len(items) != 2 {
			t.Fatalf("items=%v %v", items, err)
		}
	}
	if _, err := s.Distributions(ctx, technologist, p.ID); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
}

func TestProfitGuardsOverflowAndRollback(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "guards.db"))
	p := newPool(t, s, 2)
	for _, tc := range []struct {
		actor  User
		amount Money
		key    string
		want   error
	}{
		{expert, 1, "key", ErrForbidden}, {investor1, 1, "key", ErrForbidden}, {technologist, 1, "key", ErrForbidden},
		{region, 0, "key", ErrInvalidAmount}, {region, -1, "key", ErrInvalidAmount}, {region, 1, "", ErrIdempotencyKeyRequired}, {region, 1, "bad key", ErrInvalidIdempotencyKey},
		{User{ID: "region-2", Role: "region"}, 1, "key", ErrNotFound}, {region, 1, "key", ErrPoolNotFunded},
	} {
		if _, _, err := s.CreateProfit(ctx, tc.actor, p.ID, tc.amount, tc.key); !errors.Is(err, tc.want) {
			t.Fatalf("got=%v want=%v", err, tc.want)
		}
	}
	countRows(t, s, "profit_keys", 0)
	invest(t, s, investor1, p.ID, 1, "i1")
	invest(t, s, investor2, p.ID, 1, "i2")
	for _, trigger := range []string{
		`CREATE TRIGGER fail_profit BEFORE INSERT ON payouts WHEN NEW.investor_id='investor-2' BEGIN SELECT RAISE(ABORT,'injected payout'); END`,
		`CREATE TRIGGER fail_profit BEFORE INSERT ON outbox BEGIN SELECT RAISE(ABORT,'injected outbox'); END`,
	} {
		if _, err := s.db.Exec(trigger); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.CreateProfit(ctx, region, p.ID, 1, "key"); err == nil {
			t.Fatal("expected failure")
		}
		countRows(t, s, "profit_keys", 0)
		countRows(t, s, "distributions", 0)
		countRows(t, s, "payouts", 0)
		countRows(t, s, "outbox", 4)
		card, err := s.Pool(ctx, investor1, p.ID)
		if err != nil || card.TotalProfitAmount != 0 || card.MyPayoutAmount != 0 || card.Status != "funded" {
			t.Fatalf("card=%+v err=%v", card, err)
		}
		if _, err := s.db.Exec("DROP TRIGGER fail_profit"); err != nil {
			t.Fatal(err)
		}
	}
	a := profit(t, s, p.ID, math.MaxInt64, "key")
	if a.Payouts[0].Amount != 4611686018427387904 || a.Payouts[1].Amount != 4611686018427387903 {
		t.Fatal(a)
	}
	for _, key := range []string{"overflow", "overflow"} {
		if _, _, err := s.CreateProfit(ctx, region, p.ID, 1, key); !errors.Is(err, ErrAmountOverflow) {
			t.Fatal(err)
		}
	}
	got, replay, err := s.CreateProfit(ctx, region, p.ID, math.MaxInt64, "key")
	if err != nil || !replay || !reflect.DeepEqual(a, got) {
		t.Fatalf("%v %v %v", got, replay, err)
	}
	if _, _, err := s.CreateProfit(ctx, region, p.ID, 1, "key"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatal(err)
	}
	countRows(t, s, "profit_keys", 1)
	countRows(t, s, "distributions", 1)
	countRows(t, s, "payouts", 2)
	countRows(t, s, "outbox", 5)
	card, err := s.Pool(ctx, investor1, p.ID)
	if err != nil || card.TotalProfitAmount != math.MaxInt64 || card.MyPayoutAmount != a.Payouts[0].Amount {
		t.Fatalf("%+v %v", card, err)
	}
	// An identical key belongs to a different pool independently.
	other := newPool(t, s, 1)
	invest(t, s, investor1, other.ID, 1, "i")
	profit(t, s, other.ID, 1, "key")
}

func TestProfitConcurrentKeysAndOverflow(t *testing.T) {
	for _, mode := range []string{"same", "different", "overflow"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "concurrent.db")
			s1, s2 := openTestStore(t, path), openTestStore(t, path)
			p := newPool(t, s1, 1)
			invest(t, s1, investor1, p.ID, 1, "invest")
			initial := 0
			if mode == "overflow" {
				profit(t, s1, p.ID, math.MaxInt64-1, "initial")
				initial = 1
			}
			type result struct {
				d      Distribution
				replay bool
				err    error
			}
			results := make(chan result, 2)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for n, s := range []*Store{s1, s2} {
				wg.Add(1)
				go func(n int, s *Store) {
					defer wg.Done()
					<-start
					key := "one"
					if mode != "same" && n == 1 {
						key = "two"
					}
					d, replay, err := s.CreateProfit(context.Background(), region, p.ID, 1, key)
					if err != nil && IsUnavailable(err) {
						d, replay, err = s.CreateProfit(context.Background(), region, p.ID, 1, key)
					}
					results <- result{d, replay, err}
				}(n, s)
			}
			close(start)
			wg.Wait()
			close(results)
			created, replays, rejected := 0, 0, 0
			var ids []string
			for result := range results {
				if result.err != nil {
					if mode != "overflow" || !errors.Is(result.err, ErrAmountOverflow) {
						t.Fatal(result.err)
					}
					rejected++
				} else {
					ids = append(ids, result.d.ID)
					if result.replay {
						replays++
					} else {
						created++
					}
				}
			}
			wantCreated := 1
			if mode == "different" {
				wantCreated = 2
			}
			if created != wantCreated || (mode == "same" && (replays != 1 || ids[0] != ids[1])) || (mode == "overflow" && rejected != 1) {
				t.Fatalf("created=%d replays=%d rejected=%d ids=%v", created, replays, rejected, ids)
			}
			countRows(t, s1, "distributions", initial+wantCreated)
			countRows(t, s1, "payouts", initial+wantCreated)
			countRows(t, s1, "profit_keys", initial+wantCreated)
			countRows(t, s1, "outbox", 3+initial+wantCreated)
			card, err := s1.Pool(context.Background(), investor1, p.ID)
			wantTotal := Money(wantCreated)
			if mode == "overflow" {
				wantTotal = math.MaxInt64
			}
			if err != nil || card.TotalProfitAmount != wantTotal || card.MyPayoutAmount != wantTotal {
				t.Fatalf("%+v %v", card, err)
			}
		})
	}
}

func TestDistributionOrderingAndUpgradeStage4(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "upgrade.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	source := fstest.MapFS{}
	for _, name := range []string{"001_users.sql", "002_seed_users.sql", "003_matching_audit.sql", "004_funding.sql"} {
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
	if _, err := db.Exec(`INSERT INTO pools VALUES ('legacy-pool',?,1,1,'funded','2026-11-30T00:00:00Z'); INSERT INTO investments VALUES ('legacy-investment','legacy-pool','investor-1',1,'accepted','2026-11-30T00:00:00Z'); INSERT INTO investment_keys VALUES ('legacy-pool','investor-1','legacy-key',1,'legacy-investment');`, m.ID); err != nil {
		t.Fatal(err)
	}
	pending, err := legacy.PendingEvents(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range pending {
		if err := legacy.RecordAudit(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	queries := []string{"SELECT * FROM users ORDER BY id", "SELECT * FROM schema_migrations ORDER BY version", "SELECT * FROM problems ORDER BY id", "SELECT * FROM solutions ORDER BY id", "SELECT * FROM matches ORDER BY id", "SELECT * FROM pools ORDER BY id", "SELECT * FROM investments ORDER BY id", "SELECT * FROM investment_keys ORDER BY key", "SELECT * FROM outbox ORDER BY event_id", "SELECT * FROM audit_events ORDER BY event_id"}
	snapshot := func(db *sql.DB, query string) [][]any {
		t.Helper()
		rows, err := db.Query(query)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		columns, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		var result [][]any
		for rows.Next() {
			values := make([]any, len(columns))
			ptrs := make([]any, len(columns))
			for i := range values {
				ptrs[i] = &values[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			result = append(result, values)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return result
	}
	before := make([][][]any, len(queries))
	for n, q := range queries {
		before[n] = snapshot(db, q)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s := openTestStore(t, path)
	for n, q := range queries {
		after := snapshot(s.db, q)
		if n == 1 {
			after = after[:4]
		}
		if !reflect.DeepEqual(before[n], after) {
			t.Fatalf("migration changed %s", q)
		}
	}
	countRows(t, s, "schema_migrations", 5)
	if got, replay, err := s.CreateInvestment(ctx, investor1, "legacy-pool", 1, "legacy-key"); err != nil || !replay || got.ID != "legacy-investment" {
		t.Fatalf("legacy replay=%v %v %v", got, replay, err)
	}
	a := profit(t, s, "legacy-pool", 1, "a")
	b := profit(t, s, "legacy-pool", 1, "b")
	if _, err := s.db.Exec("UPDATE distributions SET created_at='2026-11-30T00:00:00Z'"); err != nil {
		t.Fatal(err)
	}
	items, err := s.Distributions(ctx, expert, "legacy-pool")
	want := []string{a.ID, b.ID}
	sort.Strings(want)
	if err != nil || len(items) != 2 || items[0].ID != want[0] || items[1].ID != want[1] {
		t.Fatalf("order=%v %v", items, err)
	}
}
