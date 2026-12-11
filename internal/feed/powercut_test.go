package feed

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/store"
)

const powerCutEnv = "FEED_POWER_CUT_DB"

// Done when: power cut while saving, the action is complete or absent.
//
// A child process saves events, each with a change in the same transaction,
// as fast as it can. The test kills it in the middle, without warning, as a
// power cut does to the program. Then the database must be intact, and
// every event must have its change and every change its event.
//
// A kill stops the program but not the operating system, so it cannot
// prove that data reached the disk: synchronous=FULL is what covers a real
// power cut (TestSettings in internal/store checks it is on).
func TestPowerCut(t *testing.T) {
	if path := os.Getenv(powerCutEnv); path != "" {
		saveForever(path)
		return
	}
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), store.File)
	db, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenLog(ctx, db, "A", "maternity", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE given (n INTEGER NOT NULL); INSERT INTO given VALUES (0)`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	for round := 0; round < 3; round++ {
		child := exec.Command(os.Args[0], "-test.run=^TestPowerCut$", "-test.count=1")
		child.Env = append(os.Environ(), powerCutEnv+"="+path)
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		exited := make(chan error, 1)
		go func() { exited <- child.Wait() }()

		before := count(t, path)
		deadline := time.Now().Add(60 * time.Second)
		for count(t, path) < before+50 {
			select {
			case err := <-exited:
				t.Fatalf("the child stopped by itself: %v", err)
			default:
			}
			if time.Now().After(deadline) {
				child.Process.Kill()
				t.Fatal("the child saved too slowly")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err := child.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		<-exited
		check(t, path)
	}
}

// saveForever is the child: it saves until it is killed.
func saveForever(path string) {
	ctx := context.Background()
	db, err := store.Open(ctx, path)
	if err != nil {
		os.Exit(2)
	}
	log, err := OpenLog(ctx, db, "A", "maternity", nil)
	if err != nil {
		os.Exit(3)
	}
	for {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			os.Exit(4)
		}
		if _, err := log.Append(ctx, tx, Draft{Type: "care.medicine_given", By: "staff-017", Subject: "patient-1", To: []string{"pharmacy"}}); err != nil {
			os.Exit(5)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE given SET n = n + 1`); err != nil {
			os.Exit(6)
		}
		if err := tx.Commit(); err != nil {
			os.Exit(7)
		}
	}
}

func openRead(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func count(t *testing.T, path string) int {
	t.Helper()
	db := openRead(t, path)
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM events`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func check(t *testing.T, path string) {
	t.Helper()
	db := openRead(t, path)
	defer db.Close()
	var integrity string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity_check = %q, %v", integrity, err)
	}
	var events, last, given int
	if err := db.QueryRow(`SELECT COUNT(*), COALESCE(MAX(seq), 0) FROM events`).Scan(&events, &last); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT n FROM given`).Scan(&given); err != nil {
		t.Fatal(err)
	}
	if events != given {
		t.Fatalf("%d events but %d changes: an action was half saved", events, given)
	}
	if last != events {
		t.Fatalf("seq goes to %d with %d events: a number was lost", last, events)
	}
	t.Logf("killed after %d complete actions; none half saved", events)
}
