package storage

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func openTestStore(t *testing.T, path string) *Store {
	t.Helper()
	store, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func TestMigrationsSeedsAndPersistence(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "nested", "data ?#.db")
	store := openTestStore(t, path)
	want := map[string]string{
		"region-1": "region", "region-2": "region",
		"technologist-1": "technologist", "technologist-2": "technologist",
		"expert-1": "expert", "investor-1": "investor", "investor-2": "investor",
	}
	users, err := store.Users(ctx)
	if err != nil || len(users) != len(want) {
		t.Fatalf("users: %+v, %v", users, err)
	}
	for _, user := range users {
		if want[user.ID] != user.Role || user.Name == "" {
			t.Fatalf("unexpected seed: %+v", user)
		}
		delete(want, user.ID)
	}
	if len(want) != 0 {
		t.Fatalf("missing seeds: %+v", want)
	}
	if _, err := store.db.Exec("UPDATE users SET name = 'Persisted name' WHERE id = 'region-1'"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = openTestStore(t, path)
	user, err := store.User(ctx, "region-1")
	if err != nil || user.Name != "Persisted name" {
		t.Fatalf("seed overwritten or data lost on reopen: %+v, %v", user, err)
	}
	var count int
	if err := store.db.QueryRow("SELECT count(*) FROM schema_migrations").Scan(&count); err != nil || count != 4 {
		t.Fatalf("migration count = %d, err = %v", count, err)
	}
	if err := store.db.QueryRow("SELECT count(*) FROM users").Scan(&count); err != nil || count != 7 {
		t.Fatalf("user count = %d, err = %v", count, err)
	}
	// Re-running the seed SQL itself must also preserve existing identities.
	seed, err := migrations.ReadFile("migrations/002_seed_users.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(string(seed)); err != nil {
		t.Fatal(err)
	}
	user, err = store.User(ctx, "region-1")
	if err != nil || user.Name != "Persisted name" {
		t.Fatalf("seed SQL replaced existing user: %+v, %v", user, err)
	}
	if _, err := store.db.Exec("INSERT INTO users VALUES ('outsider', 'Not a seed', 'expert')"); err != nil {
		t.Fatal(err)
	}
	users, err = store.Users(ctx)
	if err != nil || len(users) != 7 {
		t.Fatalf("non-seed leaked into selector: %+v, %v", users, err)
	}
	if _, err := store.User(ctx, "outsider"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("non-seed authenticated: %v", err)
	}
}

func TestConnectionPragmas(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "db.sqlite"))
	// Hold all connections concurrently so this checks more than the first one.
	for range 4 {
		conn, err := store.db.Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		for _, tc := range []struct {
			query string
			want  int
		}{{"PRAGMA foreign_keys", 1}, {"PRAGMA busy_timeout", 3000}} {
			var got int
			if err := conn.QueryRowContext(context.Background(), tc.query).Scan(&got); err != nil || got != tc.want {
				t.Fatalf("%s = %d, err = %v", tc.query, got, err)
			}
		}
		var journal string
		if err := conn.QueryRowContext(context.Background(), "PRAGMA journal_mode").Scan(&journal); err != nil || journal != "wal" {
			t.Fatalf("journal mode = %q, err = %v", journal, err)
		}
	}
}

func TestMigrationsRollBackTogether(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "rollback.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	source := fstest.MapFS{
		"migrations/001_ok.sql":   &fstest.MapFile{Data: []byte("CREATE TABLE first_change (id TEXT)")},
		"migrations/002_fail.sql": &fstest.MapFile{Data: []byte("INSERT INTO nonexistent VALUES (1)")},
	}
	if err := migrate(context.Background(), db, source); err == nil {
		t.Fatal("expected a failed migration")
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial migration survived rollback: tables=%d, err=%v", count, err)
	}
}

func TestOpenErrors(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "regular-file")
	if err := os.WriteFile(file, []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", ":memory:", "file:test.db", dir, file, filepath.Join(file, "child.db")} {
		t.Run(path, func(t *testing.T) {
			store, err := Open(context.Background(), path)
			if err == nil {
				store.Close()
				t.Fatal("expected actionable path/database error")
			}
		})
	}
}
