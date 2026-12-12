package audit

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var ctx = context.Background()

// Invented staff and patient IDs only.
func rec(action, reason string) Record {
	return Record{Who: "staff-017", Role: "doctor", Patient: "file-1", Action: action, Decision: Allowed, Reason: reason, Recipients: []string{"A"}}
}

func newLog(t *testing.T) (*Log, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "audit.db")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	tick := int64(1_800_000_000)
	l.Now = func() time.Time { tick++; return time.Unix(tick, 0) }
	for _, r := range []Record{rec("view", "ward round"), rec("view", "consult"), rec("write", ""), rec("export", "transfer"), rec("view", "follow-up")} {
		if _, err := l.Append(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	return l, path
}

func mustBreakAt(t *testing.T, l *Log, seq int64) {
	t.Helper()
	_, _, err := l.Check(ctx)
	var b *BreakError
	if !errors.As(err, &b) || b.Seq != seq {
		t.Fatalf("want a break at line %d, got %v", seq, err)
	}
}

// tamper edits the file the way someone with access to it could: the
// triggers stop the program, not an owner of the file, so drop them first.
func tamper(t *testing.T, l *Log, sql string, args ...any) {
	t.Helper()
	for _, q := range []string{"DROP TRIGGER audit_no_update", "DROP TRIGGER audit_no_delete"} {
		if _, err := l.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := l.db.Exec(sql, args...); err != nil {
		t.Fatal(err)
	}
}

func TestIntactChain(t *testing.T) {
	l, _ := newLog(t)
	n, head, err := l.Check(ctx)
	if err != nil || n != 5 || head == [32]byte{} {
		t.Fatalf("n=%d head=%x err=%v", n, head, err)
	}
}

func TestEmptyLogIsValid(t *testing.T) {
	l, err := Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if n, _, err := l.Check(ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestEditedLineIsNamed(t *testing.T) {
	for name, q := range map[string]string{
		"reason":   `UPDATE audit_log SET reason = 'nothing to see' WHERE seq = 3`,
		"decision": `UPDATE audit_log SET decision = 'denied' WHERE seq = 3`,
		"who":      `UPDATE audit_log SET who = 'staff-999' WHERE seq = 3`,
		"time":     `UPDATE audit_log SET at = at + 1 WHERE seq = 3`,
		"patient":  `UPDATE audit_log SET patient = 'file-2' WHERE seq = 3`,
		"recips":   `UPDATE audit_log SET recipients = '[]' WHERE seq = 3`,
		"hash too": `UPDATE audit_log SET who = 'x', hash = zeroblob(32) WHERE seq = 3`,
	} {
		l, _ := newLog(t)
		tamper(t, l, q)
		_, _, err := l.Check(ctx)
		var b *BreakError
		if !errors.As(err, &b) {
			t.Errorf("%s: not detected: %v", name, err)
			continue
		}
		// An edit is named at the edited line, or at the next one when the
		// edited line's own fingerprint was also rewritten.
		if b.Seq != 3 && b.Seq != 4 {
			t.Errorf("%s: named line %d", name, b.Seq)
		}
	}
}

func TestRemovedLineIsNamed(t *testing.T) {
	l, _ := newLog(t)
	tamper(t, l, `DELETE FROM audit_log WHERE seq = 2`)
	mustBreakAt(t, l, 2)
}

func TestReorderedLinesAreNamed(t *testing.T) {
	l, _ := newLog(t)
	tamper(t, l, `UPDATE audit_log SET seq = -seq WHERE seq IN (2, 3)`)
	for _, q := range []string{`UPDATE audit_log SET seq = 3 WHERE seq = -2`, `UPDATE audit_log SET seq = 2 WHERE seq = -3`} {
		if _, err := l.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	mustBreakAt(t, l, 2)
}

func TestProgramCannotEditOrDelete(t *testing.T) {
	l, _ := newLog(t)
	if _, err := l.db.Exec(`UPDATE audit_log SET reason = 'x' WHERE seq = 1`); err == nil {
		t.Error("UPDATE was allowed")
	}
	if _, err := l.db.Exec(`DELETE FROM audit_log`); err == nil {
		t.Error("DELETE was allowed")
	}
	if n, _, err := l.Check(ctx); err != nil || n != 5 {
		t.Fatal(n, err)
	}
}

func TestViewWithoutReasonIsRefusedAndRecorded(t *testing.T) {
	l, _ := newLog(t)
	for _, reason := range []string{"", "   "} {
		line, err := l.Append(ctx, rec("view", reason))
		if !errors.Is(err, ErrReasonRequired) {
			t.Fatalf("reason %q: %v", reason, err)
		}
		if line.Decision != Denied {
			t.Errorf("recorded as %q", line.Decision)
		}
	}
	n, _, err := l.Check(ctx)
	if err != nil || n != 7 {
		t.Fatalf("refusals were not recorded: n=%d err=%v", n, err)
	}
}

func TestDeniedAttemptIsRecorded(t *testing.T) {
	l, _ := newLog(t)
	r := rec("request", "")
	r.Decision = Denied
	if _, err := l.Append(ctx, r); err != nil {
		t.Fatal(err)
	}
	if n, _, err := l.Check(ctx); err != nil || n != 6 {
		t.Fatal(n, err)
	}
}

func TestInvalidRecords(t *testing.T) {
	l, _ := newLog(t)
	long := make([]byte, 300)
	for name, r := range map[string]Record{
		"no who":      {Role: "doctor", Action: "write", Decision: Allowed},
		"no role":     {Who: "s", Action: "write", Decision: Allowed},
		"no action":   {Who: "s", Role: "doctor", Decision: Allowed},
		"bad outcome": {Who: "s", Role: "doctor", Action: "write", Decision: "maybe"},
		"long field":  {Who: string(long), Role: "doctor", Action: "write", Decision: Allowed},
		"long reason": {Who: "s", Role: "doctor", Action: "write", Decision: Allowed, Reason: strings.Repeat("x", 1025)},
	} {
		if _, err := l.Append(ctx, r); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A reason may hold 200 typed characters in any script, with what was read.
	if _, err := l.Append(ctx, Record{Who: "s", Role: "doctor", Action: "write", Decision: Allowed, Reason: strings.Repeat("ب", 400)}); err != nil {
		t.Errorf("a long Arabic reason: %v", err)
	}
}

func TestChainSurvivesReopen(t *testing.T) {
	l, path := newLog(t)
	_, head, _ := l.Check(ctx)
	l.Close()
	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if _, err := again.Append(ctx, rec("view", "next day")); err != nil {
		t.Fatal(err)
	}
	n, newHead, err := again.Check(ctx)
	if err != nil || n != 6 || newHead == head {
		t.Fatal(n, err)
	}
}

func TestFingerprintKeepsFieldsApart(t *testing.T) {
	a := Line{Record: Record{Who: "ab", Role: "c"}, Seq: 1}
	b := Line{Record: Record{Who: "a", Role: "bc"}, Seq: 1}
	if a.fingerprint() == b.fingerprint() {
		t.Fatal("moving text between fields gives the same fingerprint")
	}
}

// rewrite rewrites the whole chain from line from on, with every fingerprint
// recomputed, the way the owner of the file could. Check then finds nothing.
func rewrite(t *testing.T, l *Log, from int64) {
	t.Helper()
	tamper(t, l, `UPDATE audit_log SET reason = 'rewritten' WHERE seq = ?`, from)
	rows, err := l.db.Query(`SELECT seq, at, who, role, patient, action, decision, reason, prev FROM audit_log WHERE seq >= ? ORDER BY seq`, from)
	if err != nil {
		t.Fatal(err)
	}
	var lines []Line
	for rows.Next() {
		var x Line
		var prev []byte
		if err := rows.Scan(&x.Seq, &x.At, &x.Who, &x.Role, &x.Patient, &x.Action, &x.Decision, &x.Reason, &prev); err != nil {
			t.Fatal(err)
		}
		copy(x.Prev[:], prev)
		x.Recipients = []string{"A"}
		lines = append(lines, x)
	}
	rows.Close()
	for i := range lines {
		if i > 0 {
			lines[i].Prev = lines[i-1].Hash
		}
		lines[i].Hash = lines[i].fingerprint()
		if _, err := l.db.Exec(`UPDATE audit_log SET prev = ?, hash = ? WHERE seq = ?`, lines[i].Prev[:], lines[i].Hash[:], lines[i].Seq); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := l.Check(ctx); err != nil {
		t.Fatalf("the rewritten chain should look intact on its own: %v", err)
	}
}

func mustDiffer(t *testing.T, l *Log, lines int64, fp [32]byte, seq int64) {
	t.Helper()
	_, _, err := l.Compare(ctx, lines, fp)
	var b *BreakError
	if !errors.As(err, &b) || b.Seq != seq {
		t.Fatalf("want a difference named at line %d, got %v", seq, err)
	}
}

// Specification M0-06: a rewritten audit differs from its last checkpoint.
func TestCompareWithACheckpoint(t *testing.T) {
	l, _ := newLog(t)
	n, head, err := l.Check(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Append(ctx, rec("view", "after the checkpoint")); err != nil {
		t.Fatal(err)
	}
	if got, _, err := l.Compare(ctx, n, head); err != nil || got != 6 {
		t.Fatalf("a chain that grew still matches its checkpoint: %d, %v", got, err)
	}

	rewrite(t, l, 3) // every fingerprint recomputed: only the checkpoint shows it
	mustDiffer(t, l, n, head, n)
}

func TestCompareFindsLinesAfterTheCheckpointRewritten(t *testing.T) {
	l, _ := newLog(t)
	n, head, _ := l.Check(ctx)
	if _, err := l.Append(ctx, rec("view", "after the checkpoint")); err != nil {
		t.Fatal(err)
	}
	rewrite(t, l, 6) // after the checkpoint: the checkpoint cannot see it
	if _, _, err := l.Compare(ctx, n, head); err != nil {
		t.Fatalf("lines after the checkpoint are not covered by it: %v", err)
	}
}

func TestCompareNamesAnEditedLine(t *testing.T) {
	l, _ := newLog(t)
	n, head, _ := l.Check(ctx)
	tamper(t, l, `UPDATE audit_log SET reason = 'nothing to see' WHERE seq = 2`)
	mustDiffer(t, l, n, head, 2)
}

func TestCompareFindsLinesCutFromTheEnd(t *testing.T) {
	l, _ := newLog(t)
	n, head, _ := l.Check(ctx)
	tamper(t, l, `DELETE FROM audit_log WHERE seq >= 4`)
	if _, _, err := l.Check(ctx); err != nil {
		t.Fatalf("a cut chain looks intact on its own: %v", err)
	}
	mustDiffer(t, l, n, head, 4)
}

func TestCompareRefusesAnImpossibleCheckpoint(t *testing.T) {
	l, _ := newLog(t)
	_, head, _ := l.Check(ctx)
	if _, _, err := l.Compare(ctx, 0, head); err == nil {
		t.Fatal("a checkpoint of no line was accepted")
	}
}
