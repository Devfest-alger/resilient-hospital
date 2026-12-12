package shared

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/sha256"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/agree"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
	"github.com/Devfest-alger/resilient-hospital/internal/store"
)

// Invented keys from public labels. Never use them outside tests.
func signing(name string) ed25519.PrivateKey {
	s := sha256.Sum256([]byte("test shared sign " + name))
	return ed25519.NewKeyFromSeed(s[:])
}

func sealing(t *testing.T, name string) hpke.PrivateKey {
	s := sha256.Sum256([]byte("test shared seal " + name))
	k, err := envelope.KEM().DeriveKeyPair(s[:])
	if err != nil {
		t.Fatal(err)
	}
	return k
}

type members struct {
	t     *testing.T
	names []string
}

func (m members) Hospitals() []string { return slices.Sorted(slices.Values(m.names)) }
func (m members) SigningKey(n string) (ed25519.PublicKey, bool) {
	if !slices.Contains(m.names, n) {
		return nil, false
	}
	return signing(n).Public().(ed25519.PublicKey), true
}
func (m members) SealingKey(n string) (hpke.PublicKey, bool) {
	if !slices.Contains(m.names, n) {
		return nil, false
	}
	return sealing(m.t, n).PublicKey(), true
}

// ledger is the agreement, on one disk: each entry decided by the rules (#40)
// as agree does, kept as sealed bytes only.
type ledger struct {
	mu   sync.Mutex
	db   *sql.DB
	path string
	dir  members

	down atomic.Bool  // cut off: nothing is agreed
	lose atomic.Int32 // this many answers lost after the entry is agreed
}

func newLedger(t *testing.T, dir members) *ledger {
	path := filepath.Join(t.TempDir(), "entries.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(rules.Schema + `CREATE TABLE entries (position INTEGER PRIMARY KEY, entry BLOB, answer TEXT, reason TEXT)`); err != nil {
		t.Fatal(err)
	}
	return &ledger{db: db, path: path, dir: dir}
}

func (l *ledger) Propose(ctx context.Context, raw []byte) (uint64, error) {
	if l.down.Load() {
		return 0, errors.New("cut off")
	}
	if len(raw) == 0 || len(raw) > agree.MaxEntry {
		return 0, agree.ErrEntry // as agree.Propose
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	// The same bytes again: the same position, as agree does (#39).
	var p uint64
	if err := l.db.QueryRow(`SELECT position FROM entries WHERE entry = ?`, raw).Scan(&p); err == nil {
		return p, nil
	}
	tx, err := l.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	sum := sha256.Sum256(raw)
	d, err := rules.Decide(ctx, tx, raw, sum[:], l.dir)
	if err != nil {
		return 0, err
	}
	if err := tx.QueryRow(`INSERT INTO entries (entry, answer, reason) VALUES (?, ?, ?) RETURNING position`, raw, d.Answer, d.Reason).Scan(&p); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if l.lose.Load() > 0 {
		l.lose.Add(-1)
		return 0, errors.New("the connection dropped before the answer")
	}
	return p, nil
}

func (l *ledger) Entries(ctx context.Context, after uint64, limit int) ([]agree.Entry, error) {
	rows, err := l.db.QueryContext(ctx, `SELECT position, entry, answer, reason FROM entries WHERE position > ? ORDER BY position LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []agree.Entry
	for rows.Next() {
		var e agree.Entry
		if err := rows.Scan(&e.Position, &e.Bytes, &e.Answer, &e.Reason); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (l *ledger) Decision(ctx context.Context, p uint64) (d rules.Decision, err error) {
	err = l.db.QueryRowContext(ctx, `SELECT answer, reason FROM entries WHERE position = ?`, p).Scan(&d.Answer, &d.Reason)
	return
}

var ninKey = bytes.Repeat([]byte("invented nin key "), 2)

// network makes A, B and C on one agreed list.
func network(t *testing.T) (*ledger, map[string]*Files) {
	m := members{t, []string{"A", "B", "C"}}
	l := newLedger(t, m)
	all := map[string]*Files{}
	for _, n := range m.names {
		db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), store.File))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		f, err := New(Keys{n, signing(n), sealing(t, n), ninKey}, l, func() (Members, error) { return m, nil }, db)
		if err != nil {
			t.Fatal(err)
		}
		all[n] = f
	}
	return l, all
}

const marker = "invented-haemoglobin-7.9"

func entriesOf(t *testing.T) func([]Entry, error) []Entry {
	return func(v []Entry, err error) []Entry {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func accepted(t *testing.T) func(Result, error) Result {
	return func(r Result, err error) Result {
		t.Helper()
		if err != nil || r.Answer != rules.Accepted {
			t.Fatalf("%+v, %v", r, err)
		}
		return r
	}
}

// A opens a file for an invented patient and shares a lab result in it.
func opened(t *testing.T, a *Files) string {
	t.Helper()
	file, r, err := a.Open(t.Context(), "doctor-1", Patient{NameFR: "Invented Patient", Sex: "F", BirthYear: 1999}, "109990000000000042")
	accepted(t)(r, err)
	accepted(t)(a.Share(t.Context(), file, "doctor-1", "lab", marker, map[string]any{"value": "7.9"}, nil))
	return file
}

// Done when: every entry shows hospital, author, time and version.
func TestEveryEntryShowsWhoWhenAndVersion(t *testing.T) {
	_, h := network(t)
	file := opened(t, h["A"])
	all := entriesOf(t)(h["A"].Read(t.Context(), file))
	lab := all[1]
	r := accepted(t)(h["A"].Share(t.Context(), file, "doctor-2", "lab", "corrected", nil, []string{lab.EntryID}))
	all = entriesOf(t)(h["A"].Read(t.Context(), file))
	if len(all) != 3 {
		t.Fatalf("%d entries", len(all))
	}
	for _, e := range all {
		if e.Hospital != "A" || e.Author == "" || e.CreatedAt == 0 || e.Version == 0 || !e.Readable {
			t.Errorf("%+v", e)
		}
	}
	if all[1].Version != 1 || all[2].Version != 2 || all[2].EntryID != r.EntryID || all[2].Author != "doctor-2" || all[1].Text != marker {
		t.Errorf("versions: %+v", all[1:])
	}
	if all[0].Patient == nil || all[0].Patient.NameFR != "Invented Patient" {
		t.Errorf("opening entry: %+v", all[0])
	}
	// Found again by its NIN, in another hospital too.
	if got := mustFind(t, h["B"], "109990000000000042"); got != file {
		t.Errorf("found %s", got)
	}
	if _, err := h["B"].Find(t.Context(), "109990000000000043"); !errors.Is(err, ErrNoFile) {
		t.Errorf("another NIN: %v", err)
	}
}

// Done when: a hospital without access cannot read a copy of the database.
func TestNoAccessCannotReadACopy(t *testing.T) {
	l, h := network(t)
	file := opened(t, h["A"])
	if _, err := h["B"].Read(t.Context(), file); !errors.Is(err, ErrNoAccess) {
		t.Fatalf("B reads: %v", err)
	}
	// Past the check: B holds every agreed byte and its own key, and opens
	// nothing.
	all := entriesOf(t)(h["B"].entries(t.Context(), members{t, []string{"A", "B", "C"}}, file))
	for _, e := range all {
		if e.Readable || e.Text != "" || e.Patient != nil {
			t.Errorf("B read %+v", e)
		}
	}
	if _, err := h["B"].Share(t.Context(), file, "doctor-9", "remark", "invented", nil, nil); !errors.Is(err, ErrNoAccess) {
		t.Errorf("B shares: %v", err)
	}
	if _, err := h["B"].Grant(t.Context(), file, "doctor-9", "B"); !errors.Is(err, ErrNoAccess) {
		t.Errorf("B grants itself: %v", err)
	}
	// The database file itself: no name, no result.
	l.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	raw, err := os.ReadFile(l.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{marker, "Invented Patient", "109990000000000042"} {
		if bytes.Contains(raw, []byte(s)) {
			t.Errorf("the database holds %q in clear", s)
		}
	}
}

// Done when: A destroyed, its backup still opens A's files, and can give
// another hospital access to all of them.
func TestTheBackupOpensAfterTheLoss(t *testing.T) {
	_, h := network(t)
	file := opened(t, h["A"])
	if b, _ := Backup(members{t, []string{"A", "B", "C"}}, "A"); b != "C" {
		t.Fatalf("A's backup is %s", b)
	}
	delete(h, "A") // A, its disk and its keys are gone
	all := entriesOf(t)(h["C"].Read(t.Context(), file))
	if len(all) != 2 || !all[0].Readable || all[0].Patient.NameFR != "Invented Patient" || all[1].Text != marker {
		t.Fatalf("C reads %+v", all)
	}
	accepted(t)(h["C"].Grant(t.Context(), file, "doctor-3", "B"))
	all = entriesOf(t)(h["B"].Read(t.Context(), file))
	for _, e := range all {
		if !e.Readable {
			t.Errorf("B cannot read %+v", e)
		}
	}
	if all[1].Text != marker {
		t.Errorf("B reads %+v", all[1])
	}
	// And B's new entries are locked for C and B: the file lives on.
	r := accepted(t)(h["B"].Share(t.Context(), file, "doctor-4", "remark", "arrived at B", nil, nil))
	last := entriesOf(t)(h["C"].Read(t.Context(), file))
	if e := last[len(last)-1]; e.EntryID != r.EntryID || !e.Readable || !slices.Equal(e.Receivers, []string{"A", "B", "C"}) {
		t.Errorf("%+v", e)
	}
}

// A grant only gives keys when the rules accept it.
func TestARefusedGrantGivesNoKeys(t *testing.T) {
	_, h := network(t)
	file := opened(t, h["A"])
	// B makes a grant to itself in A's file, by hand, with a key it does not
	// have: refused by the rules, and its keys are not used.
	f := h["B"]
	m := members{t, []string{"A", "B", "C"}}
	r, err := f.propose(t.Context(), m, f.header(file, "access_grant", "doctor-9", nil), content{Keys: map[string][]byte{"x": make([]byte, 32)}}, []string{"B"})
	if err != nil || r.Answer != rules.Rejected {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := f.Read(t.Context(), file); !errors.Is(err, ErrNoAccess) {
		t.Errorf("%v", err)
	}
}

func TestOnlyShareableTypes(t *testing.T) {
	_, h := network(t)
	file := opened(t, h["A"])
	for _, typ := range []string{"access_grant", "access_revoke", "file_link", "nonsense"} {
		if _, err := h["A"].Share(t.Context(), file, "doctor-1", typ, "x", nil, nil); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", typ, err)
		}
	}
}

func mustFind(t *testing.T, f *Files, nin string) string {
	t.Helper()
	file, err := f.Find(t.Context(), nin)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

// A grant the rules refuse gives no key, even to a hospital with access.
func TestTheKeysOfARefusedGrantAreNotUsed(t *testing.T) {
	_, h := network(t)
	file := opened(t, h["A"])
	m := members{t, []string{"A", "B", "C"}}
	a, c := h["A"], h["C"]
	// A gives B access, but none of the earlier keys.
	accepted(t)(a.propose(t.Context(), m, a.header(file, "access_grant", "doctor-1", nil), content{}, []string{"A", "B"}))
	lab := entriesOf(t)(c.Read(t.Context(), file))[1]
	// C sends B the lab's key in a grant the rules refuse.
	r, err := c.propose(t.Context(), m, c.header(file, "access_grant", "doctor-3", []string{"nothing"}),
		content{Keys: map[string][]byte{lab.EntryID: lab.key[:]}}, []string{"B", "C"})
	if err != nil || r.Answer != rules.Rejected {
		t.Fatalf("%+v %v", r, err)
	}
	for _, e := range entriesOf(t)(h["B"].Read(t.Context(), file)) {
		if e.EntryID == lab.EntryID && e.Readable {
			t.Fatal("B read the lab result with a key from a refused grant")
		}
	}
}

// A refused entry cannot take a NIN: Find gives the file the rules accepted.
func TestARefusedEntryDoesNotTakeANIN(t *testing.T) {
	_, h := network(t)
	b := h["B"]
	m := members{t, []string{"A", "B", "C"}}
	hd := b.header("f-refused", "access_grant", "doctor-9", []string{"nothing"})
	hd.NINCode = b.NINCode("109990000000000042")
	if r, err := b.propose(t.Context(), m, hd, content{}, []string{"B"}); err != nil || r.Answer != rules.Rejected {
		t.Fatalf("%+v %v", r, err)
	}
	file := opened(t, h["A"])
	if got := mustFind(t, h["C"], "109990000000000042"); got != file {
		t.Errorf("found %s, want %s", got, file)
	}
}
