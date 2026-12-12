package agree

import (
	"crypto/hpke"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
)

// sealingKey is the invented private sealing key signedList lists for name.
func sealingKey(t *testing.T, name string) hpke.PrivateKey {
	t.Helper()
	seed := sha256.Sum256([]byte("test seal " + name))
	k, err := envelope.KEM().DeriveKeyPair(seed[:])
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// trail is a real audit log with lines invented from reasons.
func trail(t *testing.T, reasons ...string) (*audit.Log, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "audit.db")
	l, err := audit.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	write(t, l, reasons...)
	return l, path
}

func write(t *testing.T, l *audit.Log, reasons ...string) {
	t.Helper()
	for _, r := range reasons {
		if _, err := l.Append(t.Context(), audit.Record{Who: "staff-017", Role: "doctor", Patient: "file-1",
			Action: "view", Decision: audit.Allowed, Reason: r}); err != nil {
			t.Fatal(err)
		}
	}
}

// checkpoint proposes h's checkpoint until the hospitals answer.
func (n *net3) checkpoint(h string, l *audit.Log) Result {
	n.t.Helper()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		r, err := n.up[h].CheckpointAudit(n.t.Context(), l, key(h), sealingKey(n.t, h), time.Unix(1_800_000_000, 0))
		if err == nil {
			return r
		}
		if !errors.Is(err, ErrNotAgreed) || time.Now().After(end) {
			n.t.Fatalf("%s: %v", h, err)
		}
	}
}

func (n *net3) check(h string, l *audit.Log) (AuditCheck, error) {
	return n.up[h].CheckAudit(n.t.Context(), l, sealingKey(n.t, h))
}

func (n *net3) count(h string) int { return len(n.texts(h)) }

func mustDifferAt(t *testing.T, c AuditCheck, err error, seq int64) {
	t.Helper()
	var b *audit.BreakError
	if !errors.As(err, &b) || b.Seq != seq {
		t.Fatalf("want a difference named at line %d, got %+v, %v", seq, c, err)
	}
	t.Logf("shown: %v", err)
}

// Done when: a rewritten audit differs visibly from its last checkpoint.
func TestAuditCheckpoint(t *testing.T) {
	n := hospitals(t, quick, "A", "B", "C")
	l, path := trail(t, "ward round", "consult", "follow-up", "night round")

	if c, err := n.check("A", l); err != nil || c.Position != 0 || c.Lines != 4 {
		t.Fatalf("before any checkpoint: %+v, %v", c, err)
	}
	r := n.checkpoint("A", l)
	if r.Answer != rules.Accepted {
		t.Fatalf("checkpoint: %+v", r)
	}
	// Agreed, so the others hold it too.
	for _, h := range []string{"B", "C"} {
		n.until(h+" holds A's checkpoint", func() bool { return n.count(h) == n.count("A") })
	}

	// A normal chain matches it, also once it has grown.
	write(t, l, "discharge")
	c, err := n.check("A", l)
	if err != nil || c.Position != r.Position || c.Agreed.Lines != 4 || c.Lines != 5 {
		t.Fatalf("a normal chain: %+v, %v", c, err)
	}

	// A line rewritten in the database after the checkpoint is named.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{"DROP TRIGGER audit_no_update", "UPDATE audit_log SET reason = 'nothing to see' WHERE seq = 2"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	c, err = n.check("A", l)
	mustDifferAt(t, c, err, 2)

	// The whole audit written again, every fingerprint correct: alone it looks
	// intact, against the checkpoint it does not.
	again, _ := trail(t, "invented 1", "invented 2", "invented 3", "invented 4", "invented 5")
	if _, _, err := again.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	c, err = n.check("A", again)
	mustDifferAt(t, c, err, 4)

	// And no new checkpoint hides it: none is proposed over a chain that
	// differs from the last one.
	before := n.count("A")
	if _, err := n.up["A"].CheckpointAudit(t.Context(), again, key("A"), sealingKey(t, "A"), time.Unix(1_800_000_100, 0)); err == nil {
		t.Fatal("a checkpoint was proposed over a rewritten audit")
	}
	if got := n.count("A"); got != before {
		t.Fatalf("%d entries, was %d", got, before)
	}
}

// Lines cut from the end leave a valid chain. The checkpoint finds them.
func TestAuditCheckpointFindsCutLines(t *testing.T) {
	n := hospitals(t, quick, "A", "B", "C")
	l, _ := trail(t, "ward round", "consult", "follow-up")
	n.checkpoint("A", l)
	shorter, _ := trail(t, "ward round", "consult")
	c, err := n.check("A", shorter)
	mustDifferAt(t, c, err, 3)
}

// Trust nothing a peer says about itself: the hospital a checkpoint belongs
// to is the one that signed it, checked against the signed list.
func TestAuditCheckpointOfAnotherHospital(t *testing.T) {
	n := hospitals(t, quick, "A", "B", "C")
	l, _ := trail(t, "ward round", "consult", "follow-up")
	mine := n.checkpoint("A", l)

	// B's own checkpoint is accepted, and is B's, not A's.
	other, _ := trail(t, "invented 1")
	if r := n.checkpoint("B", other); r.Answer != rules.Accepted {
		t.Fatalf("B's own checkpoint: %+v", r)
	}
	// B signs a checkpoint that says it is A's, of a chain B made up.
	n1, head, _ := other.Check(t.Context())
	forged, err := sealCheckpoint("A", Checkpoint{n1, head}, key("B"), sealingKey(t, "A").PublicKey(), time.Unix(1_800_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	// A's own checkpoint, with one byte changed.
	n2, head2, _ := l.Check(t.Context())
	altered, err := sealCheckpoint("A", Checkpoint{n2 + 1, head2}, key("A"), sealingKey(t, "A").PublicKey(), time.Unix(1_800_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	altered[len(altered)-80] ^= 1
	for name, raw := range map[string][]byte{"signed by B": forged, "altered": altered} {
		p := n.agree("B", string(raw))
		d, err := n.up["B"].Decision(t.Context(), p)
		if err != nil || d.Answer != rules.Rejected || d.Reason != rules.BadSignature {
			t.Fatalf("%s: %+v, %v", name, d, err)
		}
	}
	n.until("A holds every entry", func() bool { return n.count("A") == n.count("B") })
	c, err := n.check("A", l)
	if err != nil || c.Position != mine.Position {
		t.Fatalf("A's last checkpoint should still be its own, at %d: %+v, %v", mine.Position, c, err)
	}
}

// The same checkpoint twice changes nothing.
func TestAuditCheckpointTwice(t *testing.T) {
	n := hospitals(t, quick, "A", "B", "C")
	l, _ := trail(t, "ward round", "consult")
	first := n.checkpoint("A", l)
	count := n.count("A")

	// Nothing new written: nothing new proposed.
	if again := n.checkpoint("A", l); again.Position != first.Position || n.count("A") != count {
		t.Fatalf("again: %+v, %d entries, was %d", again, n.count("A"), count)
	}
	// The same bytes, from another hospital: stored once.
	nl, head, _ := l.Check(t.Context())
	raw, err := sealCheckpoint("A", Checkpoint{nl, head}, key("A"), sealingKey(t, "A").PublicKey(), time.Unix(1_800_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	p1 := n.agree("B", string(raw))
	p2 := n.agree("C", string(raw))
	if p1 != p2 || n.count("B") != count+1 {
		t.Fatalf("positions %d and %d, %d entries", p1, p2, n.count("B"))
	}
	// Sealed again, the same checkpoint keeps its ID: refused, nothing changes.
	if d, _ := n.up["B"].Decision(t.Context(), p1); d.Answer != rules.Rejected || d.Reason != rules.IDReused {
		t.Fatalf("the same checkpoint sealed again: %+v", d)
	}
	n.until("A holds every entry", func() bool { return n.count("A") == n.count("B") })
	if c, err := n.check("A", l); err != nil || c.Position != first.Position {
		t.Fatalf("%+v, %v", c, err)
	}
}

// Deny by default: a last checkpoint this hospital cannot read is a failure,
// never a reason to look at an older one.
func TestAuditCheckpointUnreadable(t *testing.T) {
	n := hospitals(t, quick, "A", "B", "C")
	l, _ := trail(t, "ward round")
	n.checkpoint("A", l)
	if _, err := n.up["A"].CheckAudit(t.Context(), l, sealingKey(t, "B")); err == nil {
		t.Fatal("a checkpoint opened with the wrong key passed")
	}
}

// A checkpoint signed by the hospital itself, whose content is not a
// checkpoint, is a failure too.
func TestAuditCheckpointWithBadContent(t *testing.T) {
	n := hospitals(t, quick, "A", "B", "C")
	l, _ := trail(t, "ward round")
	n.checkpoint("A", l)
	for i, content := range []any{
		checkpointContent{1, []byte("short")},
		checkpointContent{0, make([]byte, sha256.Size)},
		map[string]any{"lines": 1, "fingerprint": make([]byte, sha256.Size), "note": "invented"},
	} {
		raw, err := checkpointEnc.Marshal(content)
		if err != nil {
			t.Fatal(err)
		}
		entry, err := envelope.Seal(envelope.Header{Version: 1, EntryID: fmt.Sprintf("audit-bad-%d", i), FileID: envelope.NewFileID(),
			Type: checkpointType, Hospital: "A", Author: "gateway", CreatedAt: 1_800_000_000},
			raw, map[string]hpke.PublicKey{"A": sealingKey(t, "A").PublicKey()}, key("A"))
		if err != nil {
			t.Fatal(err)
		}
		n.agree("A", string(entry))
		if c, err := n.check("A", l); err == nil {
			t.Fatalf("content %d passed: %+v", i, c)
		}
	}
}
