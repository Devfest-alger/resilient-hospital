package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func open(t *testing.T, path string) {
	t.Helper()
	db, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
}

func TestOpenTwice(t *testing.T) {
	path := filepath.Join(t.TempDir(), File)
	open(t, path)
	open(t, path) // migrations already run: nothing to do, no error
}

// A node can be opened while another process is writing.
func TestOpenWhileAnotherWrites(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), File)
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil) // holds the write lock
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	start := time.Now()
	open(t, path)
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("opening waited %s for the writer", took)
	}
}

func TestSettings(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), File))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for pragma, want := range map[string]string{"journal_mode": "wal", "synchronous": "2", "foreign_keys": "1"} {
		var got string
		if err := db.QueryRowContext(ctx, "PRAGMA "+pragma).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s = %s, want %s", pragma, got, want)
		}
	}
}

// Nothing medical is deleted: the database itself refuses.
func TestEventsAreKept(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), File))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `INSERT INTO events VALUES (1, 'x', 'care.note', 'now', 's', '[]', 'p', '{}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO received VALUES ('A.pharmacy.1', 1, 'y', 'stock.moved', 'now', 's', '[]', 'p', '{}', 'now')`); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`UPDATE events SET data = '{"changed":true}'`,
		`DELETE FROM events`,
		`UPDATE received SET data = '{"changed":true}'`,
		`DELETE FROM received`,
	} {
		_, err := db.ExecContext(ctx, q)
		if err == nil || !strings.Contains(err.Error(), "never") {
			t.Errorf("%s: err = %v, want a refusal", q, err)
		}
	}
}

func TestRefusesNewerDatabase(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), File)
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "PRAGMA user_version = 999"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if db, err := Open(ctx, path); err == nil {
		db.Close()
		t.Fatal("opened a database from a newer version")
	}
}

// A database made before the courier outbox (#112) gains its tables, and
// keeps what it held.
func TestCourierMigrationOnAnOlderDatabase(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), File)
	old, err := sql.Open("sqlite", path+settings)
	if err != nil {
		t.Fatal(err)
	}
	for i, m := range migrations[:12] {
		if _, err := old.ExecContext(ctx, m); err != nil {
			t.Fatalf("migration %d: %v", i+1, err)
		}
	}
	if _, err := old.ExecContext(ctx, `PRAGMA user_version = 12`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.ExecContext(ctx, `INSERT INTO outbox (id, to_hospital, kind, body, created_at, state) VALUES ('m1', 'B', 'note', x'00', 'now', 'waiting')`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version, kept int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil || version != len(migrations) {
		t.Fatalf("version %d, %v", version, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM outbox`).Scan(&kept); err != nil || kept != 1 {
		t.Fatalf("outbox kept %d, %v", kept, err)
	}
	for _, q := range []string{
		`INSERT INTO courier_bundles (bundle_id, destination, created_at, expires_at, state, bundle, sha256) VALUES ('b1', 'B', 1, 2, 'waiting', x'01', x'02')`,
		`INSERT INTO courier_messages VALUES ('b1', 'm1')`,
		`INSERT INTO courier_copies VALUES ('b1', '/synthetic/b1.bundle')`,
		`INSERT INTO courier_parts VALUES ('B', 'm9', 0, x'03')`,
		`INSERT INTO courier_seen (sender, bundle_id, expires) VALUES ('B', 'b9', 2)`,
		`INSERT INTO courier_seen (sender, bundle_id, expires, sha256, receipt) VALUES ('C', 'b9', 2, x'04', x'05')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	// The bundle's bytes go only with the state delivered, and the reverse.
	for _, q := range []string{
		`UPDATE courier_bundles SET bundle = NULL`,
		`UPDATE courier_bundles SET state = 'delivered'`,
		`INSERT INTO courier_messages VALUES ('nope', 'm1')`,
		`INSERT INTO courier_bundles (bundle_id, destination, created_at, expires_at, state, bundle, sha256) VALUES ('b2', 'B', 1, 2, 'expired', x'01', x'02')`,
		`INSERT INTO courier_parts VALUES ('B', 'm9', 2, x'03')`,
		`INSERT INTO courier_seen (sender, bundle_id, expires) VALUES ('B', 'b9', 3)`,
	} {
		if _, err := db.ExecContext(ctx, q); err == nil {
			t.Errorf("%s: accepted", q)
		}
	}
	if _, err := db.ExecContext(ctx, `UPDATE courier_bundles SET state = 'delivered', bundle = NULL`); err != nil {
		t.Errorf("delivered: %v", err)
	}
}

// The documented reverse changes only courier transport state. Existing
// messages and shared entries survive, then forward migration works again.
func TestCourierMigrationReverseAndReapply(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), File)
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO shared_queue (entry_id,file_id,sealed,queued_at) VALUES ('synthetic','file',x'01',1)`); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DROP TABLE transfers`, `DROP TABLE courier_copies`, `DROP TABLE courier_messages`, `DROP TABLE courier_bundles`, `DROP TABLE courier_seen`, `DROP TABLE courier_parts`, `PRAGMA user_version=12`} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM shared_queue WHERE entry_id='synthetic'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("existing shared data changed: %d %v", n, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO courier_seen (sender, bundle_id, expires) VALUES ('A', 'new', 2)`); err != nil {
		t.Fatal(err)
	}
}
