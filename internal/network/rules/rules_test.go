package rules

import (
	"context"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
)

// Invented keys, made from public labels. Never use them outside tests.
func signing(name string) ed25519.PrivateKey {
	s := sha256.Sum256([]byte("test rules sign " + name))
	return ed25519.NewKeyFromSeed(s[:])
}

func sealing(t *testing.T, name string) hpke.PublicKey {
	t.Helper()
	s := sha256.Sum256([]byte("test rules seal " + name))
	k, err := envelope.KEM().DeriveKeyPair(s[:])
	if err != nil {
		t.Fatal(err)
	}
	return k.PublicKey()
}

// listed knows A, B, C and D. E is not a hospital of the network.
type listed struct{}

func (listed) SigningKey(name string) (ed25519.PublicKey, bool) {
	switch name {
	case "A", "B", "C", "D":
		return signing(name).Public().(ed25519.PublicKey), true
	}
	return nil, false
}

type hospital struct {
	t   *testing.T
	db  *sql.DB
	n   int
	got []Decision
}

func newHospital(t *testing.T) *hospital {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "rules.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(Schema); err != nil {
		t.Fatal(err)
	}
	return &hospital{t: t, db: db}
}

// decide runs Decide on an agreed entry, as the agreement does.
func (h *hospital) decide(raw []byte) Decision {
	h.t.Helper()
	tx, err := h.db.Begin()
	if err != nil {
		h.t.Fatal(err)
	}
	defer tx.Rollback()
	sum := sha256.Sum256(raw)
	d, err := Decide(context.Background(), tx, raw, sum[:], listed{})
	if err != nil {
		h.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		h.t.Fatal(err)
	}
	h.got = append(h.got, d)
	return d
}

type entry struct {
	id, file, typ, by, signer string
	replaces                  []string
	to                        []string
}

// seal makes an entry, locked for to (by default, its own hospital).
func seal(t *testing.T, e entry) []byte {
	t.Helper()
	if e.file == "" {
		e.file = "file-1"
	}
	if e.typ == "" {
		e.typ = "lab"
	}
	if e.signer == "" {
		e.signer = e.by
	}
	if e.to == nil {
		e.to = []string{e.by}
	}
	to := map[string]hpke.PublicKey{}
	for _, name := range e.to {
		to[name] = sealing(t, name)
	}
	h := envelope.Header{Version: 1, EntryID: e.id, FileID: e.file, Type: e.typ, Hospital: e.by,
		Author: "staff-017", CreatedAt: 1_800_000_000, Replaces: e.replaces}
	raw, err := envelope.Seal(h, []byte("\xa1\x64note\x68invented"), to, signing(e.signer))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func want(t *testing.T, name string, got Decision, answer, reason string) {
	t.Helper()
	if got.Answer != answer || (reason != "" && got.Reason != reason) {
		t.Errorf("%s: %+v, want %s %s", name, got, answer, reason)
	}
}

// A file opened by A, shared with B.
func shared(t *testing.T) *hospital {
	t.Helper()
	h := newHospital(t)
	want(t, "A opens the file", h.decide(seal(t, entry{id: "a-1", by: "A"})), Accepted, "")
	want(t, "A gives B access", h.decide(seal(t, entry{id: "grant-b", typ: "access_grant", by: "A", to: []string{"B"}})), Accepted, "")
	return h
}

// Done when: an entry changed by one character is rejected everywhere.
func TestAChangedEntryIsRejected(t *testing.T) {
	raw := seal(t, entry{id: "a-1", by: "A"})
	h := newHospital(t)
	for i := range raw {
		changed := append([]byte(nil), raw...)
		changed[i] ^= 1
		if d := h.decide(changed); d.Answer != Rejected {
			t.Fatalf("byte %d changed: %+v", i, d)
		}
	}
	want(t, "unchanged", newHospital(t).decide(raw), Accepted, "")
	want(t, "signed by another hospital", newHospital(t).decide(seal(t, entry{id: "x", by: "A", signer: "B"})), Rejected, BadSignature)
	want(t, "a hospital not in the list", newHospital(t).decide(seal(t, entry{id: "x", by: "E"})), Rejected, BadSignature)
	want(t, "not an entry", newHospital(t).decide([]byte("invented text")), Rejected, Malformed)
	want(t, "far too large", newHospital(t).decide(make([]byte, 200<<10)), Rejected, TooLarge)
}

// Done when: the same entry proposed twice exists once.
func TestTheSameEntryTwice(t *testing.T) {
	h := shared(t)
	raw := seal(t, entry{id: "a-2", by: "A"})
	want(t, "first", h.decide(raw), Accepted, "")
	want(t, "again, the same bytes", h.decide(raw), Accepted, "")
	// Sealed again, the bytes differ: the ID is already taken.
	want(t, "the same ID, sealed again", h.decide(seal(t, entry{id: "a-2", by: "A"})), Rejected, IDReused)
	want(t, "the first one still counts", h.decide(raw), Accepted, "")
	var n int
	h.db.QueryRow(`SELECT COUNT(*) FROM rule_entries WHERE entry_id = 'a-2'`).Scan(&n)
	if n != 1 {
		t.Errorf("%d rows", n)
	}
}

// Done when: B cannot correct A's result.
func TestBCannotCorrectA(t *testing.T) {
	h := shared(t)
	want(t, "B corrects A's result", h.decide(seal(t, entry{id: "b-1", by: "B", replaces: []string{"a-1"}})), Rejected, NotOwner)
	want(t, "A corrects its own", h.decide(seal(t, entry{id: "a-1v2", by: "A", replaces: []string{"a-1"}})), Accepted, "")
	want(t, "A corrects the old version", h.decide(seal(t, entry{id: "a-1v3", by: "A", replaces: []string{"a-1"}})), Rejected, Outdated)
	want(t, "A corrects the current one", h.decide(seal(t, entry{id: "a-1v4", by: "A", replaces: []string{"a-1v2"}})), Accepted, "")
	want(t, "replaces something unknown", h.decide(seal(t, entry{id: "a-9", by: "A", replaces: []string{"nothing"}})), Rejected, Outdated)
	want(t, "replaces another type", h.decide(seal(t, entry{id: "a-10", typ: "remark", by: "A", replaces: []string{"a-1v4"}})), Rejected, Outdated)
	h.decide(seal(t, entry{id: "other-1", file: "file-2", by: "A"}))
	want(t, "replaces an entry of another file", h.decide(seal(t, entry{id: "a-11", by: "A", replaces: []string{"other-1"}})), Rejected, Outdated)
	want(t, "replaces a rejected one", h.decide(seal(t, entry{id: "a-12", by: "A", replaces: []string{"b-1"}})), Rejected, Outdated)
}

// Done when: a summary based on an old version becomes disputed.
func TestASummaryFromAnOldVersion(t *testing.T) {
	h := shared(t)
	want(t, "A's first summary", h.decide(seal(t, entry{id: "s-1", typ: "summary", by: "A"})), Accepted, "")
	want(t, "B updates it", h.decide(seal(t, entry{id: "s-2", typ: "summary", by: "B", replaces: []string{"s-1"}})), Accepted, "")
	// A had not seen B's: it starts from s-1 too.
	want(t, "A, from the old version", h.decide(seal(t, entry{id: "s-3", typ: "summary", by: "A", replaces: []string{"s-1"}})), Disputed, "")
	want(t, "a summary that replaces nothing", h.decide(seal(t, entry{id: "s-4", typ: "summary", by: "A"})), Disputed, "")
	want(t, "a summary that replaces a result", h.decide(seal(t, entry{id: "s-5", typ: "summary", by: "A", replaces: []string{"a-1"}})), Rejected, Outdated)
	// It ends with a summary that lists the current one and the disputed ones.
	want(t, "the end of the dispute", h.decide(seal(t, entry{id: "s-6", typ: "summary", by: "B", replaces: []string{"s-2", "s-3", "s-4"}})), Accepted, "")
	var open int
	h.db.QueryRow(`SELECT COUNT(*) FROM rule_entries WHERE type = 'summary' AND state IN ('current', 'disputed')`).Scan(&open)
	if open != 1 {
		t.Errorf("%d summaries still open, want only the last", open)
	}
}

func TestAccess(t *testing.T) {
	h := shared(t)
	want(t, "C writes without access", h.decide(seal(t, entry{id: "c-1", by: "C"})), Rejected, NoAccess)
	want(t, "A locks an entry for C too", h.decide(seal(t, entry{id: "a-2", by: "A", to: []string{"A", "C"}})), Rejected, NoAccess)
	want(t, "C asks for an unknown file", h.decide(seal(t, entry{id: "c-2", file: "nothing", typ: "access_request", by: "C", to: []string{"C"}})), Rejected, UnknownFile)
	want(t, "C asks A", h.decide(seal(t, entry{id: "c-3", typ: "access_request", by: "C", to: []string{"A", "C"}})), Accepted, "")
	want(t, "C's request goes to D too", h.decide(seal(t, entry{id: "c-4", typ: "access_request", by: "C", to: []string{"C", "D"}})), Rejected, NoAccess)
	want(t, "D gives access, without having it", h.decide(seal(t, entry{id: "d-1", typ: "access_grant", by: "D", to: []string{"D"}})), Rejected, NoAccess)
	want(t, "B gives C access", h.decide(seal(t, entry{id: "grant-c", typ: "access_grant", by: "B", to: []string{"C"}})), Accepted, "")
	want(t, "now C writes", h.decide(seal(t, entry{id: "c-5", by: "C", to: []string{"A", "B", "C"}})), Accepted, "")
	want(t, "taking access back is not designed yet", h.decide(seal(t, entry{id: "a-3", typ: "access_revoke", by: "A"})), Rejected, NotSupported)
	want(t, "anyone opens a new file", h.decide(seal(t, entry{id: "d-2", file: "file-d", by: "D"})), Accepted, "")
	want(t, "and locks its first entry only for itself", h.decide(seal(t, entry{id: "d-3", file: "file-e", by: "D", to: []string{"D", "A"}})), Rejected, NoAccess)
}

// Done when: the same input gives the same answer. The tables are all a
// hospital remembers: deciding the same entries again from nothing gives the
// same answers, as on three hospitals.
func TestSameInputSameAnswers(t *testing.T) {
	var all [][]byte
	add := func(e entry) { all = append(all, seal(t, e)) }
	add(entry{id: "a-1", by: "A"})
	add(entry{id: "b-1", by: "B"})
	add(entry{id: "grant-b", typ: "access_grant", by: "A", to: []string{"B"}})
	add(entry{id: "b-2", by: "B", replaces: []string{"a-1"}})
	add(entry{id: "s-1", typ: "summary", by: "A"})
	add(entry{id: "s-2", typ: "summary", by: "B", replaces: []string{"s-1"}})
	add(entry{id: "s-3", typ: "summary", by: "A", replaces: []string{"s-1"}})
	add(entry{id: "a-1v2", by: "A", replaces: []string{"a-1"}})
	add(entry{id: "a-1v3", by: "A", replaces: []string{"a-1"}})
	all = append(all, all[0], []byte("garbage"))
	var first []Decision
	for i := range 3 {
		h := newHospital(t)
		for _, raw := range all {
			h.decide(raw)
		}
		if i == 0 {
			first = h.got
			continue
		}
		if fmt.Sprint(h.got) != fmt.Sprint(first) {
			t.Fatalf("hospital %d: %v\nfirst: %v", i+1, h.got, first)
		}
	}
	t.Logf("%v", first)
	// After Reset, the same answers again.
	h := newHospital(t)
	for _, raw := range all {
		h.decide(raw)
	}
	tx, _ := h.db.Begin()
	if err := Reset(context.Background(), tx); err != nil {
		t.Fatal(err)
	}
	tx.Commit()
	h.got = nil
	for _, raw := range all {
		h.decide(raw)
	}
	if fmt.Sprint(h.got) != fmt.Sprint(first) {
		t.Fatalf("after Reset: %v", h.got)
	}
}
