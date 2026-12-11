package agree

import (
	"crypto/hpke"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/hashicorp/raft"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
)

func sealFor(t *testing.T, id, by, typ string, replaces []string, to ...string) []byte {
	t.Helper()
	receivers := map[string]hpke.PublicKey{}
	for _, name := range append(to, by) {
		seed := sha256.Sum256([]byte("test seal " + name))
		k, err := envelope.KEM().DeriveKeyPair(seed[:])
		if err != nil {
			t.Fatal(err)
		}
		receivers[name] = k.PublicKey()
	}
	raw, err := envelope.Seal(envelope.Header{Version: 1, EntryID: id, FileID: "file-1", Type: typ, Hospital: by,
		Author: "staff-017", CreatedAt: 1_800_000_000, Replaces: replaces}, []byte("\xa1\x64note\x68invented"), receivers, key(by))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func (n *net3) answers(h string) string {
	n.t.Helper()
	all, err := n.up[h].Entries(n.t.Context(), 0, 1000)
	if err != nil {
		n.t.Fatal(err)
	}
	var out []string
	for _, e := range all {
		out = append(out, fmt.Sprintf("%d:%s:%s", e.Position, e.Answer, e.Reason))
	}
	return fmt.Sprint(out)
}

// Done when: the same input gives the same answer on all three, and an entry
// changed by one character is rejected everywhere.
func TestTheSameAnswersEverywhere(t *testing.T) {
	n := hospitals(t, func(c *raft.Config) { quick(c); c.TrailingLogs = 1 }, "A", "B", "C")
	changed := sealFor(t, "a-x", "A", "lab", nil)
	changed[len(changed)/2] ^= 1
	steps := []struct {
		from   string
		raw    []byte
		answer string
	}{
		{"A", sealFor(t, "a-1", "A", "lab", nil), rules.Accepted},
		{"B", sealFor(t, "grant-b", "A", "access_grant", nil, "B"), rules.Accepted}, // B submits A's
		{"C", changed, rules.Rejected},
		{"B", sealFor(t, "b-1", "B", "lab", []string{"a-1"}), rules.Rejected},
		{"A", sealFor(t, "s-1", "A", "summary", nil, "B"), rules.Accepted},
		{"B", sealFor(t, "s-2", "B", "summary", []string{"s-1"}, "A"), rules.Accepted},
		{"C", sealFor(t, "s-3", "A", "summary", []string{"s-1"}, "B"), rules.Disputed},
	}
	for i, s := range steps {
		position := n.agree(s.from, string(s.raw))
		d, err := n.up[s.from].Decision(t.Context(), position)
		if err != nil || d.Answer != s.answer {
			t.Fatalf("step %d: %+v, %v (want %s)", i+1, d, err, s.answer)
		}
	}
	for _, h := range []string{"B", "C"} {
		n.until(h+" has every answer", func() bool { return n.answers(h) == n.answers("A") })
	}
	t.Logf("A, B and C: %s", n.answers("A"))

	// C loses its disk, and receives the list as a snapshot: decided again,
	// the same answers.
	n.stop("C")
	n.loseDisk("C")
	for _, h := range []string{"A", "B"} {
		if err := n.up[h].running.Load().Snapshot().Error(); err != nil {
			t.Fatal(err)
		}
	}
	n.start("C")
	n.until("C has every answer again", func() bool { return n.answers("C") == n.answers("A") })
}

// A list made by #39, before decisions, gets them when it is opened.
func TestUpgrade(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "entries.db"))
	if err != nil {
		t.Fatal(err)
	}
	raw := sealFor(t, "a-1", "A", "lab", nil)
	sum := sha256.Sum256(raw)
	if _, err := db.Exec(`CREATE TABLE entries (position INTEGER PRIMARY KEY CHECK (position > 0), hash BLOB NOT NULL UNIQUE, entry BLOB NOT NULL) STRICT;
		INSERT INTO entries VALUES (1, ?, ?), (2, X'00', CAST('invented' AS BLOB));`, sum[:], raw); err != nil {
		t.Fatal(err)
	}
	db.Close()
	e, err := openEntries(dir, func() (envelope.Directory, error) { return signedList(t, "A", "B", "C"), nil }, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer e.db.Close()
	all, err := e.list(t.Context(), 0, 10)
	if err != nil || len(all) != 2 || all[0].Answer != rules.Accepted || all[1].Reason != rules.Malformed {
		t.Fatalf("%+v, %v", all, err)
	}
}
