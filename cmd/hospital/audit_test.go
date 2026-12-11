package main

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	_ "modernc.org/sqlite"
)

func TestAuditCheckCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.db")
	l, err := audit.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, reason := range []string{"ward round", "consult", "follow-up"} {
		r := audit.Record{Who: "staff-017", Role: "doctor", Patient: "file-1", Action: "view", Decision: audit.Allowed, Reason: reason}
		if _, err := l.Append(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
	l.Close()

	var out bytes.Buffer
	if err := runAudit(context.Background(), []string{"check", "-db", path}, &out, &out); err != nil || !strings.Contains(out.String(), "intact: 3 lines") {
		t.Fatalf("intact chain: %v %q", err, out.String())
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"DROP TRIGGER audit_no_update", "UPDATE audit_log SET reason = 'edited' WHERE seq = 2"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	err = runAudit(context.Background(), []string{"check", "-db", path}, &out, &out)
	if err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("edited line not named: %v", err)
	}
}

func TestAuditCheckNeverCreatesADatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.db")
	var out bytes.Buffer
	if err := runAudit(context.Background(), []string{"check", "-db", path}, &out, &out); err == nil {
		t.Fatal("a missing database passed")
	}
	if err := runAudit(context.Background(), []string{"check"}, &out, &out); err == nil {
		t.Fatal("missing -db passed")
	}
}
