package storage

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ogursan/invest-platform/internal/events"
)

var (
	region       = User{ID: "region-1", Role: "region"}
	technologist = User{ID: "technologist-1", Role: "technologist"}
	expert       = User{ID: "expert-1", Role: "expert"}
)

func newProblem(t *testing.T, s *Store) Problem {
	t.Helper()
	p, err := s.CreateProblem(context.Background(), region, "Проблема", "Описание")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func newSolution(t *testing.T, s *Store, p Problem, actor User) Solution {
	t.Helper()
	solution, err := s.CreateSolution(context.Background(), actor, p.ID, "Решение", "Описание")
	if err != nil {
		t.Fatal(err)
	}
	return solution
}

func countRows(t *testing.T, s *Store, table string, want int) {
	t.Helper()
	var count int
	if err := s.db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != want {
		t.Fatalf("%s count=%d want=%d err=%v", table, count, want, err)
	}
}

func TestMatchingTransitionsAndGuards(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "matching.db"))
	ctx := context.Background()
	p, other := newProblem(t, s), newProblem(t, s)
	a := newSolution(t, s, p, technologist)
	b := newSolution(t, s, p, User{ID: "technologist-2", Role: "technologist"})
	wrong := newSolution(t, s, other, technologist)
	for _, tc := range []struct {
		problem, solution string
		want              error
	}{
		{p.ID, wrong.ID, ErrSolutionMismatch}, {p.ID, "missing", ErrNotFound}, {"missing", a.ID, ErrNotFound},
	} {
		if _, err := s.CreateMatch(ctx, expert, tc.problem, tc.solution); !errors.Is(err, tc.want) {
			t.Fatalf("match guard: %v", err)
		}
	}
	m, err := s.CreateMatch(ctx, expert, p.ID, a.ID)
	if err != nil || m.Status != "confirmed" || m.ExpertID != expert.ID {
		t.Fatalf("match=%+v err=%v", m, err)
	}
	p, err = s.Problem(ctx, region, p.ID)
	if err != nil || p.Status != "matched" || p.MatchID == nil || *p.MatchID != m.ID {
		t.Fatalf("problem=%+v err=%v", p, err)
	}
	solutions, err := s.Solutions(ctx, expert, p.ID)
	if err != nil || len(solutions) != 2 || solutions[0].ID != a.ID || solutions[0].Status != "matched" || solutions[1].ID != b.ID || solutions[1].Status != "proposed" {
		t.Fatalf("solutions=%+v err=%v", solutions, err)
	}
	if _, err := s.CreateMatch(ctx, expert, p.ID, b.ID); !errors.Is(err, ErrProblemMatched) {
		t.Fatalf("second match=%v", err)
	}
	if _, err := s.CreateSolution(ctx, technologist, p.ID, "late", "late"); !errors.Is(err, ErrProblemMatched) {
		t.Fatalf("late solution=%v", err)
	}
	countRows(t, s, "matches", 1)
	countRows(t, s, "outbox", 3)
	countRows(t, s, "audit_events", 0) // mutation does not invoke the subscriber
	if _, err := s.Problem(ctx, User{ID: "region-2", Role: "region"}, p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("owner guard=%v", err)
	}
	for _, role := range []string{"region", "technologist", "expert", "investor"} {
		actor := User{ID: role + "-1", Role: role}
		if role != "region" {
			if _, err := s.CreateProblem(ctx, actor, "x", "x"); !errors.Is(err, ErrForbidden) {
				t.Fatal(err)
			}
		}
		if role != "technologist" {
			if _, err := s.CreateSolution(ctx, actor, p.ID, "x", "x"); !errors.Is(err, ErrForbidden) {
				t.Fatal(err)
			}
		}
		if role != "expert" {
			if _, err := s.CreateMatch(ctx, actor, p.ID, a.ID); !errors.Is(err, ErrForbidden) {
				t.Fatal(err)
			}
		}
	}
}

func TestOutboxFailureRollsBackDomain(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "rollback.db"))
	ctx := context.Background()
	p := newProblem(t, s)
	solution := newSolution(t, s, p, technologist)
	if _, err := s.db.Exec(`CREATE TRIGGER fail_outbox BEFORE INSERT ON outbox BEGIN SELECT RAISE(ABORT, 'injected outbox failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProblem(ctx, region, "rolled back", "test"); err == nil {
		t.Fatal("expected failure")
	}
	if _, err := s.CreateMatch(ctx, expert, p.ID, solution.ID); err == nil {
		t.Fatal("expected failure")
	}
	countRows(t, s, "problems", 1)
	countRows(t, s, "matches", 0)
	countRows(t, s, "outbox", 1)
	countRows(t, s, "audit_events", 0)
	p, err := s.Problem(ctx, region, p.ID)
	if err != nil || p.Status != "published" || p.MatchID != nil {
		t.Fatalf("partial problem=%+v %v", p, err)
	}
	solutions, err := s.Solutions(ctx, expert, p.ID)
	if err != nil || len(solutions) != 1 || solutions[0].Status != "proposed" {
		t.Fatalf("partial solution=%+v %v", solutions, err)
	}
}

func TestConcurrentMatchAcrossConnections(t *testing.T) {
	path := filepath.Join(t.TempDir(), "race.db")
	s1, s2 := openTestStore(t, path), openTestStore(t, path)
	p := newProblem(t, s1)
	a, b := newSolution(t, s1, p, technologist), newSolution(t, s1, p, technologist)
	start := make(chan struct{})
	results := make(chan error, 8)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			<-start
			s, solution := s1, a
			if i%2 != 0 {
				s, solution = s2, b
			}
			_, err := s.CreateMatch(context.Background(), expert, p.ID, solution.ID)
			results <- err
		})
	}
	close(start)
	wg.Wait()
	close(results)
	success := 0
	for err := range results {
		if err == nil {
			success++
		} else if !errors.Is(err, ErrProblemMatched) {
			t.Fatalf("unexpected concurrent result: %v", err)
		}
	}
	if success != 1 {
		t.Fatalf("successful matches=%d", success)
	}
	countRows(t, s1, "matches", 1)
	countRows(t, s1, "outbox", 2)
}

type failAck struct {
	*Store
	fail bool
}

func (s *failAck) MarkDelivered(ctx context.Context, id string) error {
	if s.fail {
		return errors.New("simulated crash before ack")
	}
	return s.Store.MarkDelivered(ctx, id)
}

func TestSubscriberFailureRetryAndCrashGap(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "retry.db"))
	p := newProblem(t, s)
	bus := &events.Bus{}
	bus.Subscribe(s.RecordAudit)
	outbox := &failAck{Store: s}
	d := events.Dispatcher{Outbox: outbox, Bus: bus}
	if _, err := s.db.Exec(`CREATE TRIGGER fail_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'subscriber failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := d.DispatchOnce(context.Background()); err == nil {
		t.Fatal("subscriber failure lost")
	}
	countRows(t, s, "audit_events", 0)
	pending, err := s.PendingEvents(context.Background())
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending=%+v %v", pending, err)
	}
	eventID := pending[0].ID
	if _, err := s.db.Exec("DROP TRIGGER fail_audit"); err != nil {
		t.Fatal(err)
	}
	outbox.fail = true
	if err := d.DispatchOnce(context.Background()); err == nil {
		t.Fatal("ack failure lost")
	}
	countRows(t, s, "audit_events", 1)
	pending, err = s.PendingEvents(context.Background())
	if err != nil || len(pending) != 1 || pending[0].ID != eventID {
		t.Fatalf("event lost at crash gap: %+v %v", pending, err)
	}
	outbox.fail = false
	if err := d.DispatchOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	countRows(t, s, "audit_events", 1)
	pending, err = s.PendingEvents(context.Background())
	if err != nil || len(pending) != 0 {
		t.Fatalf("not acknowledged=%+v %v", pending, err)
	}
	audit, err := s.Events(context.Background(), expert, p.ID, "")
	if err != nil || len(audit) != 1 || audit[0].ID != eventID {
		t.Fatalf("audit=%+v %v", audit, err)
	}
}

func TestPendingRecoveryOnStartupAndPeriodicDelivery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "restart.db")
	s := openTestStore(t, path)
	newProblem(t, s)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openTestStore(t, path)
	bus := &events.Bus{}
	bus.Subscribe(s.RecordAudit)
	d := events.Dispatcher{Outbox: s, Bus: bus, Interval: 10 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); d.Run(ctx) }()
	defer func() { cancel(); <-done }()
	waitAudit := func(want int) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			items, err := s.Events(context.Background(), expert, "", "")
			if err != nil {
				t.Fatal(err)
			}
			if len(items) == want {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("audit did not reach %d", want)
	}
	waitAudit(1)
	newProblem(t, s)
	waitAudit(2)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("worker did not stop")
	}
}

func TestUpgradeStage2PreservesUsers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stage2.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	source := fstest.MapFS{}
	for _, name := range []string{"001_users.sql", "002_seed_users.sql"} {
		body, err := migrations.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		source["migrations/"+name] = &fstest.MapFile{Data: body}
	}
	if err := migrate(context.Background(), db, source); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE users SET name='Existing stage2 data' WHERE id='region-1'"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s := openTestStore(t, path)
	user, err := s.User(context.Background(), region.ID)
	if err != nil || user.Name != "Existing stage2 data" {
		t.Fatalf("upgrade lost data: %+v %v", user, err)
	}
	countRows(t, s, "schema_migrations", 4)
	newProblem(t, s)
	countRows(t, s, "outbox", 1)
}

func TestListOrderingWithTimestampTies(t *testing.T) {
	s := openTestStore(t, filepath.Join(t.TempDir(), "ordering.db"))
	p1, p2 := newProblem(t, s), newProblem(t, s)
	a, b := newSolution(t, s, p1, technologist), newSolution(t, s, p1, technologist)
	const at = "2026-11-30T00:00:00.000000000Z"
	for _, table := range []string{"problems", "solutions"} {
		if _, err := s.db.Exec("UPDATE "+table+" SET created_at = ?", at); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{p1.ID, p2.ID}
	sort.Strings(want)
	problems, err := s.Problems(context.Background(), expert)
	if err != nil || len(problems) != 2 || problems[0].ID != want[0] || problems[1].ID != want[1] {
		t.Fatalf("problem order=%+v %v", problems, err)
	}
	want = []string{a.ID, b.ID}
	sort.Strings(want)
	solutions, err := s.Solutions(context.Background(), expert, p1.ID)
	if err != nil || len(solutions) != 2 || solutions[0].ID != want[0] || solutions[1].ID != want[1] {
		t.Fatalf("solution order=%+v %v", solutions, err)
	}
	for _, event := range []events.Event{
		{ID: "event-z", Name: "ProblemPublished", OccurredAt: at, ProblemID: p1.ID, Payload: []byte(`{}`)},
		{ID: "event-a", Name: "ProblemPublished", OccurredAt: at, ProblemID: p1.ID, Payload: []byte(`{}`)},
		{ID: "event-later", Name: "ProblemPublished", OccurredAt: "2026-11-30T00:00:00.000000001Z", ProblemID: p1.ID, Payload: []byte(`{}`)},
	} {
		if err := s.RecordAudit(context.Background(), event); err != nil {
			t.Fatal(err)
		}
	}
	audit, err := s.Events(context.Background(), expert, "", "")
	if err != nil || len(audit) != 3 || audit[0].ID != "event-a" || audit[1].ID != "event-z" || audit[2].ID != "event-later" {
		t.Fatalf("audit order=%+v %v", audit, err)
	}
}
