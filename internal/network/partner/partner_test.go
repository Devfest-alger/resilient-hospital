package partner

import (
	"context"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/sha256"
	"database/sql"
	"encoding/pem"
	"errors"
	"net/netip"
	"path/filepath"
	"sync"
	"testing"

	"github.com/fxamacker/cbor/v2"
	_ "modernc.org/sqlite"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
	"github.com/Devfest-alger/resilient-hospital/internal/network/agree"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
	"github.com/Devfest-alger/resilient-hospital/internal/network/shared"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
	"github.com/Devfest-alger/resilient-hospital/internal/quarantine"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

// Invented keys from public labels. Never use them outside tests.
func signing(name string) ed25519.PrivateKey {
	s := sha256.Sum256([]byte("test partner sign " + name))
	return ed25519.NewKeyFromSeed(s[:])
}

func sealing(t *testing.T, name string) hpke.PrivateKey {
	t.Helper()
	s := sha256.Sum256([]byte("test partner seal " + name))
	k, err := envelope.KEM().DeriveKeyPair(s[:])
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// signedList is a real signed list: hospitals A, B, C, and the partner
// laboratories L1 and L2.
func signedList(t *testing.T) *directory.List {
	t.Helper()
	c := directory.Content{Version: 1, Founders: []string{"A", "B", "C"}}
	for i, m := range []struct{ name, typ string }{{"A", "hospital"}, {"B", "hospital"}, {"C", "hospital"}, {"L1", "lab"}, {"L2", "lab"}} {
		n := byte(i + 1)
		member := directory.Member{Name: m.name, Type: m.typ,
			Address:    netip.AddrFrom4([4]byte{10, 42, n, 1}),
			Range:      netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 42, n, 0}), 24),
			SigningKey: signing(m.name).Public().(ed25519.PublicKey),
			SealingKey: sealing(t, m.name).PublicKey().Bytes(),
		}
		if m.typ == "hospital" {
			member.NebulaCA = string(pem.EncodeToMemory(&pem.Block{Type: "NEBULA CERTIFICATE V2", Bytes: []byte(m.name)}))
		}
		c.Members = append(c.Members, member)
	}
	raw, err := directory.New(c)
	for _, s := range []string{"A", "B"} {
		if err == nil {
			raw, err = directory.Sign(raw, s, signing(s))
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	fp, _ := directory.Fingerprint(raw)
	l, err := directory.Found(raw, fp)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// ledger is the agreement on one disk: each entry decided by the real rules,
// as agree does.
type ledger struct {
	mu   sync.Mutex
	db   *sql.DB
	list *directory.List
}

func newLedger(t *testing.T, list *directory.List) *ledger {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "entries.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(rules.Schema + `CREATE TABLE entries (position INTEGER PRIMARY KEY, entry BLOB, answer TEXT, reason TEXT)`); err != nil {
		t.Fatal(err)
	}
	return &ledger{db: db, list: list}
}

func (l *ledger) Propose(ctx context.Context, raw []byte) (uint64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	tx, err := l.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	sum := sha256.Sum256(raw)
	d, err := rules.Decide(ctx, tx, raw, sum[:], l.list)
	if err != nil {
		return 0, err
	}
	var p uint64
	if err := tx.QueryRow(`INSERT INTO entries (entry, answer, reason) VALUES (?, ?, ?) RETURNING position`, raw, d.Answer, d.Reason).Scan(&p); err != nil {
		return 0, err
	}
	return p, tx.Commit()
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

func (l *ledger) count() int {
	var n int
	l.db.QueryRow(`SELECT COUNT(*) FROM entries`).Scan(&n)
	return n
}

// world is hospital A's gateway, with two invented patients and their
// requests, and the shared files of A and B.
type world struct {
	t        *testing.T
	n        *node.Node
	data     string
	p        *Partners
	list     *directory.List
	ledger   *ledger
	files    map[string]*shared.Files
	doctor   staff.Person
	nurse    staff.Person
	amina    hospital.Patient // invented
	other    hospital.Patient // invented
	lab      hospital.Request // Amina's blood count
	imaging  hospital.Request // Amina's ultrasound
	otherLab hospital.Request // the other patient's blood count
}

func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	data := t.TempDir()
	n, err := node.Open(ctx, &config.Config{Hospital: "A", Gateway: true, Departments: config.Departments, Data: data}, nil, node.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { n.Close() })
	w := &world{t: t, n: n, data: data, list: signedList(t), files: map[string]*shared.Files{},
		doctor: staff.Person{ID: "doctor-1", Roles: []staff.RoleIn{{Role: "doctor", Department: "maternity"}}},
		nurse:  staff.Person{ID: "nurse-1", Roles: []staff.RoleIn{{Role: "nurse", Department: "maternity"}}},
	}
	w.ledger = newLedger(t, w.list)
	for _, h := range []string{"A", "B"} {
		f, err := shared.New(shared.Keys{Hospital: h, Signing: signing(h), Sealing: sealing(t, h), NIN: []byte("invented nin key invented nin key")}, w.ledger,
			func() (shared.Members, error) { return w.list, nil }, n.DB)
		if err != nil {
			t.Fatal(err)
		}
		w.files[h] = f
	}
	w.p, err = New(Config{DB: n.DB, Log: n.Log, Hospital: n.Hospital, Audit: n.Audit,
		Members: func() (Members, error) { return w.list, nil }, Held: filepath.Join(t.TempDir(), "held.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.p.Close() })

	must := func(p hospital.Patient, err error) hospital.Patient {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	w.amina = must(n.Hospital.Register(ctx, "doctor-1", hospital.Identity{NameFR: "Amina Invented", Sex: "F", BirthDate: "1997-05-02", NIN: "109970502000001"}))
	w.other = must(n.Hospital.Register(ctx, "doctor-1", hospital.Identity{NameFR: "Other Invented", Sex: "M", BirthDate: "1970-01-02", NIN: "109700102000002"}))
	send := func(p hospital.Patient, kind string) hospital.Request {
		t.Helper()
		r, err := n.Hospital.Send(ctx, "doctor-1", hospital.RequestIn{Patient: p.ID, Kind: kind, From: "maternity", Priority: "urgent", Reason: "invented"})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	w.lab, w.imaging, w.otherLab = send(w.amina, "lab"), send(w.amina, "imaging"), send(w.other, "lab")
	return w
}

// denied counts the audit lines that refused who, about patient.
func (w *world) denied(who, patient string) int {
	w.t.Helper()
	return w.audited(`who = ? AND patient = ? AND decision = 'denied'`, who, patient)
}

// audited counts the audit lines that match where.
func (w *world) audited(where string, args ...any) int {
	w.t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(w.data, node.AuditFile))
	if err != nil {
		w.t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE `+where, args...).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

// result is what a partner laboratory sends, signed with key as signer.
func result(t *testing.T, r Result, signer string, key ed25519.PrivateKey) []byte {
	t.Helper()
	body, err := encMode.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := envelope.SignPartner(body, signer, key, MaxMessage)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func (w *world) result(id, request string) Result {
	return Result{Version: Version, ID: id, Partner: "L1", Request: request, Made: 1_800_000_000,
		Values: []Value{{Test: "haemoglobin", Value: "7.9", Unit: "g/dL"}}}
}

// Done when: a hospital gives a partner laboratory access for one kind of
// work, and any other kind is refused.
func TestAGrantCoversOneKindOfWork(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	if err := w.p.Grant(ctx, w.doctor, "L1", w.lab.ID); err != nil {
		t.Fatal(err)
	}
	if err := w.p.Grant(ctx, w.doctor, "L1", w.lab.ID); err != nil {
		t.Fatalf("the same grant again: %v", err)
	}
	var grants int
	w.n.DB.QueryRow(`SELECT COUNT(*) FROM events WHERE type = 'partner.granted'`).Scan(&grants)
	if grants != 1 {
		t.Errorf("%d grants for one", grants)
	}
	for name, try := range map[string]func() error{
		"imaging to a laboratory":     func() error { return w.p.Grant(ctx, w.doctor, "L1", w.imaging.ID) },
		"to a hospital":               func() error { return w.p.Grant(ctx, w.doctor, "B", w.lab.ID) },
		"to a stranger":               func() error { return w.p.Grant(ctx, w.doctor, "Z9", w.lab.ID) },
		"by a nurse":                  func() error { return w.p.Grant(ctx, w.nurse, "L2", w.lab.ID) },
		"for a request that is not":   func() error { return w.p.Grant(ctx, w.doctor, "L2", "R-nothing") },
		"the lab, asking for imaging": func() error { _, err := w.p.Ask(ctx, "L1", "imaging", w.amina.ID); return err },
		"the lab, asking for medicine": func() error {
			_, err := w.p.Ask(ctx, "L1", "medicine", w.amina.ID)
			return err
		},
	} {
		if err := try(); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v, want refused", name, err)
		}
	}
	work, err := w.p.Ask(ctx, "L1", "lab", w.amina.ID)
	if err != nil || len(work) != 1 || work[0].Request != w.lab.ID || work[0].Kind != "lab" {
		t.Fatalf("L1's work: %+v %v", work, err)
	}
	if got := w.denied("L1", w.amina.ID); got != 2 {
		t.Errorf("%d refusals of L1 recorded, want 2", got)
	}
	// A done request gives no more access.
	if _, err := w.n.Hospital.Cancel(ctx, "doctor-1", w.lab.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.p.Ask(ctx, "L1", "lab", w.amina.ID); !errors.Is(err, ErrRefused) {
		t.Errorf("after the request was cancelled: %v", err)
	}
}

// Done when: the partner is refused any other patient, and it is recorded.
func TestAPartnerIsRefusedAnyOtherPatient(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	if err := w.p.Grant(ctx, w.doctor, "L1", w.lab.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.p.Ask(ctx, "L1", "lab", w.other.ID); !errors.Is(err, ErrRefused) {
		t.Errorf("L1 asks for another patient: %v", err)
	}
	if got := w.denied("L1", w.other.ID); got != 1 {
		t.Errorf("%d refusals recorded for the other patient, want 1", got)
	}
	// The grant is L1's, not every laboratory's.
	if _, err := w.p.Ask(ctx, "L2", "lab", w.amina.ID); !errors.Is(err, ErrRefused) {
		t.Errorf("L2 asks for Amina: %v", err)
	}
	if got := w.denied("L2", w.amina.ID); got != 1 {
		t.Errorf("%d refusals of L2 recorded, want 1", got)
	}
	// A result for the other patient's request is refused the same way.
	if err := w.p.Receive(ctx, result(t, w.result("res-9", w.otherLab.ID), "L1", signing("L1"))); !errors.Is(err, ErrRefused) {
		t.Errorf("a result for another patient: %v", err)
	}
	if got := w.denied("L1", w.other.ID); got != 2 {
		t.Errorf("%d refusals recorded for the other patient, want 2", got)
	}
	if held, _ := w.p.Held.Pending(ctx); len(held) != 0 {
		t.Errorf("held: %+v", held)
	}
}

// Done when: a result from a partner waits for a person, and nothing is
// shared before a person accepts it.
func TestAPartnerResultWaitsForAPerson(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	file, r, err := w.files["A"].Open(ctx, "doctor-1", shared.Patient{NameFR: "Amina Invented", Sex: "F", BirthDate: "1997-05-02"}, "109970502000001")
	if err != nil || r.Answer != rules.Accepted {
		t.Fatal(r, err)
	}
	if err := w.p.Grant(ctx, w.doctor, "L1", w.lab.ID); err != nil {
		t.Fatal(err)
	}
	raw := result(t, w.result("res-1", w.lab.ID), "L1", signing("L1"))
	for range 2 { // the same message twice changes nothing
		if err := w.p.Receive(ctx, raw); err != nil {
			t.Fatal(err)
		}
	}
	held, err := w.p.Held.Pending(ctx)
	if err != nil || len(held) != 1 || held[0].From != "L1" || held[0].Type != "lab" || held[0].OrderID != w.lab.ID {
		t.Fatalf("held: %+v %v", held, err)
	}
	before := w.ledger.count()
	if _, err := w.p.Share(ctx, w.files["A"], file, w.amina.ID, w.doctor, "L1", "res-1"); !errors.Is(err, ErrNotAccepted) {
		t.Errorf("shared before a person accepted it: %v", err)
	}
	if got := w.ledger.count(); got != before {
		t.Fatalf("%d entries left before acceptance", got-before)
	}

	// A person accepts it into Amina's file.
	if err := w.p.Held.Decide(ctx, "L1", "res-1", quarantine.Decision{Action: quarantine.Link, PatientID: w.amina.ID, By: "doctor-2", Role: "doctor"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.p.Share(ctx, w.files["A"], file, w.amina.ID, w.nurse, "L1", "res-1"); !errors.Is(err, ErrRefused) {
		t.Errorf("a nurse shared: %v", err)
	}
	res, err := w.p.Share(ctx, w.files["A"], file, w.amina.ID, w.doctor, "L1", "res-1")
	if err != nil || res.Answer != rules.Accepted {
		t.Fatalf("share: %+v %v", res, err)
	}
	again, err := w.p.Share(ctx, w.files["A"], file, w.amina.ID, w.doctor, "L1", "res-1")
	if err != nil || again.EntryID != res.EntryID || w.ledger.count() != before+1 {
		t.Errorf("shared twice: %+v %v, %d entries", again, err, w.ledger.count()-before)
	}
	all, err := w.files["A"].Read(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	last := all[len(all)-1]
	if last.Hospital != "A" || last.Author != "doctor-1" || last.Text != "Made by L1, accepted by doctor-2" {
		t.Errorf("shared entry: %+v", last)
	}
	var d Details
	if raw, err := cbor.Marshal(last.Details); err != nil || cbor.Unmarshal(raw, &d) != nil {
		t.Fatal(err)
	}
	if d.MadeBy != "L1" || d.AcceptedBy != "doctor-2" || d.Result != "res-1" || len(d.Values) != 1 || d.Values[0].Value != "7.9" {
		t.Errorf("details: %+v", d)
	}
	// The partner is never a receiver: the hospital shares under its own
	// signature, for hospitals only.
	for _, e := range all {
		for _, r := range e.Receivers {
			if r == "L1" {
				t.Errorf("entry %s is locked for L1", e.EntryID)
			}
		}
	}
	if _, err := w.files["A"].Grant(ctx, file, "doctor-1", "L1"); !errors.Is(err, shared.ErrInvalid) {
		t.Errorf("A gave L1 the file: %v", err)
	}
}

// Done when: a forged or changed partner result is refused, recorded, and
// never held.
func TestAForgedPartnerResultIsRefused(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	if err := w.p.Grant(ctx, w.doctor, "L1", w.lab.ID); err != nil {
		t.Fatal(err)
	}
	good := result(t, w.result("res-1", w.lab.ID), "L1", signing("L1"))
	changed := append([]byte(nil), good...)
	changed[len(changed)/2] ^= 1
	otherName := w.result("res-2", w.lab.ID)
	otherName.Partner = "L2"
	unknownField, _ := cbor.Marshal(map[string]any{"version": Version, "id": "res-3", "partner": "L1", "request": w.lab.ID, "made": 1, "values": []any{}, "extra": "x"})
	noncanonical, _ := cbor.Marshal(w.result("res-11", w.lab.ID))
	noncanonicalSigned, _ := envelope.SignPartner(noncanonical, "L1", signing("L1"), MaxMessage)
	unknownSigned, _ := envelope.SignPartner(unknownField, "L1", signing("L1"), MaxMessage)
	noValues := w.result("res-4", w.lab.ID)
	noValues.Values = nil
	wrongVersion := w.result("res-5", w.lab.ID)
	wrongVersion.Version = 9

	for name, raw := range map[string][]byte{
		"one byte changed":                   changed,
		"signed by L2 in L1's name":          result(t, w.result("res-6", w.lab.ID), "L1", signing("L2")),
		"L1 signs a result that names L2":    result(t, otherName, "L1", signing("L1")),
		"a hospital's key, as a partner":     result(t, Result{Version: Version, ID: "res-7", Partner: "B", Request: w.lab.ID, Made: 1, Values: []Value{{Test: "x", Value: "1"}}}, "B", signing("B")),
		"a stranger":                         result(t, Result{Version: Version, ID: "res-8", Partner: "Z9", Request: w.lab.ID, Made: 1, Values: []Value{{Test: "x", Value: "1"}}}, "Z9", signing("Z9")),
		"an agreed entry instead":            mustSeal(t),
		"an unknown field":                   unknownSigned,
		"noncanonical encoding":              noncanonicalSigned,
		"no values":                          result(t, noValues, "L1", signing("L1")),
		"another version":                    result(t, wrongVersion, "L1", signing("L1")),
		"not signed at all":                  []byte("invented text"),
		"far too large":                      make([]byte, MaxMessage+1),
		"L2, without a grant, for the order": result(t, Result{Version: Version, ID: "res-10", Partner: "L2", Request: w.lab.ID, Made: 1, Values: []Value{{Test: "x", Value: "1"}}}, "L2", signing("L2")),
	} {
		if err := w.p.Receive(ctx, raw); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v, want refused", name, err)
		}
	}
	if held, _ := w.p.Held.Pending(ctx); len(held) != 0 {
		t.Errorf("held: %+v", held)
	}
	if refusals := w.audited(`action = 'partner.result' AND decision = 'denied'`); refusals != 13 {
		t.Errorf("%d refusals recorded, want 13", refusals)
	}
	// The real one still passes.
	if err := w.p.Receive(ctx, good); err != nil {
		t.Errorf("the real result: %v", err)
	}
}

func mustSeal(t *testing.T) []byte {
	h := envelope.Header{Version: 1, EntryID: "e-1", FileID: "f-1", Type: "lab", Hospital: "A", Author: "doctor-1", CreatedAt: 1_800_000_000}
	raw, err := envelope.Seal(h, []byte("\xa1\x64note\x68invented"), map[string]hpke.PublicKey{"A": sealing(t, "A").PublicKey()}, signing("A"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// An accepted result cannot be shared into a different patient's file.
func TestAcceptedResultCannotGoToAnotherSharedFile(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	if err := w.p.Grant(ctx, w.doctor, "L1", w.lab.ID); err != nil {
		t.Fatal(err)
	}
	if err := w.p.Receive(ctx, result(t, w.result("res-bind", w.lab.ID), "L1", signing("L1"))); err != nil {
		t.Fatal(err)
	}
	if err := w.p.Held.Decide(ctx, "L1", "res-bind", quarantine.Decision{Action: quarantine.Link, PatientID: w.amina.ID, By: "doctor-2", Role: "doctor"}); err != nil {
		t.Fatal(err)
	}
	file, r, err := w.files["A"].Open(ctx, "doctor-1", shared.Patient{NameFR: "Other Invented", Sex: "M"}, w.other.NIN)
	if err != nil || r.Answer != rules.Accepted {
		t.Fatal(r, err)
	}
	before := w.ledger.count()
	if _, err := w.p.Share(ctx, w.files["A"], file, w.amina.ID, w.doctor, "L1", "res-bind"); !errors.Is(err, ErrRefused) {
		t.Errorf("other shared file: %v", err)
	}
	if w.ledger.count() != before {
		t.Error("wrong patient's result entered agreement")
	}
}

func TestAuditFailureStopsPartnerActions(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	if err := w.p.Grant(ctx, w.doctor, "L1", w.lab.ID); err != nil {
		t.Fatal(err)
	}
	if err := w.n.Audit.Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.p.Receive(ctx, result(t, w.result("audit-1", w.lab.ID), "L1", signing("L1"))); err == nil {
		t.Error("received without audit")
	}
	held, err := w.p.Held.Pending(ctx)
	if err != nil || len(held) != 0 {
		t.Fatalf("persisted without audit: %d %v", len(held), err)
	}
	if _, err := w.p.Ask(ctx, "L1", "lab", w.amina.ID); !errors.Is(err, ErrRefused) {
		t.Errorf("read without audit: %v", err)
	}
	if err := w.p.Grant(ctx, w.doctor, "L2", w.lab.ID); err == nil {
		t.Error("grant without audit")
	}
}
