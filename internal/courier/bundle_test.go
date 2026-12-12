package courier

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/veraison/go-cose"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
	"github.com/Devfest-alger/resilient-hospital/internal/quarantine"
)

var (
	ctx = context.Background()
	now = time.Unix(1_800_000_000, 0)
	// {"note": "invented"}
	content = []byte("\xa1\x64note\x68invented")
)

// Invented keys, made from public labels. Never use them outside tests.
func signKey(label string) ed25519.PrivateKey {
	s := sha256.Sum256([]byte("test sign " + label))
	return ed25519.NewKeyFromSeed(s[:])
}

func sealKey(label string) hpke.PrivateKey {
	s := sha256.Sum256([]byte("test seal " + label))
	k, err := envelope.KEM().DeriveKeyPair(s[:])
	if err != nil {
		panic(err)
	}
	return k
}

const testCA = "-----BEGIN NEBULA CERTIFICATE V2-----\naW52ZW50ZWQ=\n-----END NEBULA CERTIFICATE V2-----\n"

func member(name string, n int) directory.Member {
	return directory.Member{
		Name: name, Type: "hospital",
		Address:    netip.MustParseAddr(fmt.Sprintf("10.42.%d.1", n)),
		Range:      netip.MustParsePrefix(fmt.Sprintf("10.42.%d.0/24", n)),
		NebulaCA:   testCA,
		SigningKey: signKey(name).Public().(ed25519.PublicKey),
		SealingKey: sealKey(name).PublicKey().Bytes(),
	}
}

// lists returns the signed list with A, B, C and D, and the next version in
// which D was removed.
func lists(t *testing.T) (*directory.List, *directory.List) {
	t.Helper()
	file := func(version uint64, names ...string) []byte {
		c := directory.Content{Version: version, Founders: []string{"A", "B", "C"}}
		for i, n := range names {
			c.Members = append(c.Members, member(n, i+1))
		}
		raw, err := directory.New(c)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"A", "B"} {
			if raw, err = directory.Sign(raw, s, signKey(s)); err != nil {
				t.Fatal(err)
			}
		}
		return raw
	}
	first := file(1, "A", "B", "C", "D")
	fp, err := directory.Fingerprint(first)
	if err != nil {
		t.Fatal(err)
	}
	v1, err := directory.Found(first, fp)
	if err != nil {
		t.Fatal(err)
	}
	v2, err := v1.Update(file(2, "A", "B", "C"))
	if err != nil {
		t.Fatal(err)
	}
	return v1, v2
}

// Invented patients only.
type patients map[string]quarantine.Patient

func (p patients) FindByNIN(_ context.Context, nin string) (quarantine.Patient, bool, error) {
	for _, x := range p {
		if x.NIN == nin {
			return x, true, nil
		}
	}
	return quarantine.Patient{}, false, nil
}
func (p patients) Get(_ context.Context, id string) (quarantine.Patient, bool, error) {
	x, ok := p[id]
	return x, ok, nil
}
func (p patients) Create(context.Context, quarantine.Identity) (quarantine.Patient, error) {
	return quarantine.Patient{}, errors.New("not used here")
}

type noOrders struct{}

func (noOrders) IsOpen(context.Context, string, string) (bool, error) { return false, nil }

// toAudit writes quarantine decisions into the real audit log.
type toAudit struct{ log *audit.Log }

func (a toAudit) Record(ctx context.Context, who, role, patient, action, decision, reason string) error {
	_, err := a.log.Append(ctx, audit.Record{Who: who, Role: role, Patient: patient, Action: action, Decision: decision, Reason: reason})
	return err
}

type env struct {
	r         *Receiver
	q         *quarantine.Store
	auditPath string
	log       *audit.Log
	v1, v2    *directory.List
}

// setup is hospital A receiving bundles, with a real audit log, a real
// waiting area and the real signed list.
func setup(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	e := &env{auditPath: filepath.Join(dir, "audit.db")}
	e.v1, e.v2 = lists(t)
	log, err := audit.Open(e.auditPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { log.Close() })
	e.log = log
	log.Now = func() time.Time { return now }
	e.q, err = quarantine.Open(filepath.Join(dir, "q.db"),
		patients{"p1": {ID: "p1", Identity: quarantine.Identity{NIN: "000000000000000001", Name: "Amina Test", BirthDate: "1990-04-02", Sex: "F"}}},
		noOrders{}, toAudit{log})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.q.Close() })
	e.q.Now = func() time.Time { return now }
	e.r = &Receiver{Self: "A", Directory: e.v1, Seen: &MemorySeen{}, Quarantine: e.q, Audit: log, Now: func() time.Time { return now }}
	return e
}

// entry is a record written by hospital by, locked for receivers.
func entry(t *testing.T, by, id string, receivers ...string) []byte {
	t.Helper()
	keys := map[string]hpke.PublicKey{}
	for _, n := range receivers {
		keys[n] = sealKey(n).PublicKey()
	}
	h := envelope.Header{Version: 1, EntryID: id, FileID: "file-1", Type: "transfer", Hospital: by, Author: "staff-017", CreatedAt: now.Unix()}
	raw, err := envelope.Seal(h, content, keys, signKey(by))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func header() Header {
	return Header{Version: 1, BundleID: "bundle-1", Sender: "B", Destination: "A",
		Created: now.Add(-time.Hour).Unix(), Expires: now.Add(24 * time.Hour).Unix(), Copies: 2}
}

// bundle is B's bundle for A: one entry B wrote, one D wrote.
func bundle(t *testing.T, change func(*Header)) []byte {
	t.Helper()
	h := header()
	if change != nil {
		change(&h)
	}
	raw, err := Seal(h, [][]byte{entry(t, "B", "entry-1", "A", "B"), entry(t, "D", "entry-2", "A", "D")}, signKey(h.Sender))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

type line struct{ decision, reason string }

func (e *env) lines(t *testing.T) []line {
	t.Helper()
	db, err := sql.Open("sqlite", e.auditPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT decision, reason FROM audit_log ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []line
	for rows.Next() {
		var l line
		if err := rows.Scan(&l.decision, &l.reason); err != nil {
			t.Fatal(err)
		}
		out = append(out, l)
	}
	return out
}

func (e *env) pending(t *testing.T) int {
	t.Helper()
	p, err := e.q.Pending(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return len(p)
}

// rejected checks the sender hears only the generic answer, nothing new is
// held, and the local audit holds the real reason.
func (e *env) rejected(t *testing.T, raw []byte, reason string) {
	t.Helper()
	held, before := e.pending(t), len(e.lines(t))
	err := e.r.Receive(ctx, raw)
	if err != ErrRejected || err.Error() != "courier: rejected" {
		t.Fatalf("the sender heard %v, want only the generic rejection", err)
	}
	if got := e.pending(t); got != held {
		t.Errorf("held %d records, had %d", got, held)
	}
	lines := e.lines(t)
	if len(lines) != before+1 {
		t.Fatalf("audit has %d new lines, want 1", len(lines)-before)
	}
	last := lines[len(lines)-1]
	if last.decision != audit.Denied || !strings.Contains(last.reason, reason) {
		t.Errorf("audit says %s %q, want denied with %q", last.decision, last.reason, reason)
	}
}

func (e *env) accepted(t *testing.T, raw []byte) {
	t.Helper()
	if err := e.r.Receive(ctx, raw); err != nil {
		t.Fatalf("a good bundle was refused: %v (audit %v)", err, e.lines(t))
	}
}

func TestGoodBundleWaitsForAPerson(t *testing.T) {
	e := setup(t)
	e.accepted(t, bundle(t, nil))

	held, err := e.q.Pending(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(held) != 2 || held[0].From != "B" || held[0].EntryID != "entry-1" || held[1].From != "D" || held[1].EntryID != "entry-2" {
		t.Fatalf("held %+v", held)
	}
	// What is held is the entry exactly as its author signed it.
	if _, err := envelope.Verify(held[0].Payload, e.v1); err != nil {
		t.Errorf("held payload is not the signed entry: %v", err)
	}
	last := e.lines(t)[len(e.lines(t))-1]
	if last.decision != audit.Allowed || !strings.Contains(last.reason, "bundle-1") {
		t.Errorf("audit %+v", last)
	}

	// Nothing reached a patient's file on its own.
	if got, _ := e.q.FileEntries(ctx, "p1"); len(got) != 0 {
		t.Fatalf("accepted without a person: %+v", got)
	}
	if err := e.q.Decide(ctx, "B", "entry-1", quarantine.Decision{Action: quarantine.Link, PatientID: "p1", By: "staff-001", Role: "doctor", AcceptDiff: true}); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.q.FileEntries(ctx, "p1"); len(got) != 1 || got[0].EntryID != "entry-1" {
		t.Fatalf("after a person accepted: %+v", got)
	}
}

func TestChangedHeaderIsRejected(t *testing.T) {
	e := setup(t)
	raw := bundle(t, nil)
	for name, swap := range map[string][2]string{
		"bundle ID": {"bundle-1", "bundle-9"},
		"copies":    {"fcopies\x02", "fcopies\x09"},
	} {
		changed := bytes.Replace(raw, []byte(swap[0]), []byte(swap[1]), 1)
		if bytes.Equal(changed, raw) {
			t.Fatalf("%s: nothing changed", name)
		}
		e.rejected(t, changed, "signature")
	}
	e.accepted(t, raw) // the bytes the sender signed still arrive
}

func TestSwappedSignatureIsRejected(t *testing.T) {
	e := setup(t)
	raw := bundle(t, nil)
	other := bundle(t, func(h *Header) { h.BundleID = "bundle-2" })
	var m, o cose.Sign1Message
	if err := m.UnmarshalCBOR(raw); err != nil {
		t.Fatal(err)
	}
	if err := o.UnmarshalCBOR(other); err != nil {
		t.Fatal(err)
	}
	m.Signature = o.Signature
	swapped, err := m.MarshalCBOR()
	if err != nil {
		t.Fatal(err)
	}
	e.rejected(t, swapped, "signature")
}

func TestUnknownSignerIsRejected(t *testing.T) {
	e := setup(t)
	e.rejected(t, bundle(t, func(h *Header) { h.Sender = "Z" }), "signature")

	// B's key, but naming another hospital as the sender.
	h := header()
	h.Sender = "C"
	body, err := encMode.Marshal(wire{h, [][]byte{entry(t, "B", "entry-1", "A")}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := envelope.SignBundle(body, "B", signKey("B"), MaxBundle)
	if err != nil {
		t.Fatal(err)
	}
	e.rejected(t, raw, "signed by B")
}

func TestRemovedHospitalIsRejected(t *testing.T) {
	e := setup(t)
	fromD := bundle(t, func(h *Header) { h.Sender = "D" })
	e.r.Directory = e.v2
	e.rejected(t, fromD, "signature")
	e.r.Directory = e.v1
	e.accepted(t, fromD) // the same bundle passed while D was listed
}

func TestExpiredBundleIsRejected(t *testing.T) {
	e := setup(t)
	e.rejected(t, bundle(t, func(h *Header) { h.Expires = now.Unix() }), "expired")
	e.rejected(t, bundle(t, func(h *Header) {
		h.BundleID = "bundle-2"
		h.Created, h.Expires = now.Add(time.Hour).Unix(), now.Add(2*time.Hour).Unix()
	}), "created in the future")
}

func TestReplayedBundleIsRejected(t *testing.T) {
	e := setup(t)
	raw := bundle(t, nil)
	e.accepted(t, raw)
	e.rejected(t, raw, "replayed")
	// The same ID, newly sealed, is a replay too.
	e.rejected(t, bundle(t, nil), "replayed")
	if got := e.pending(t); got != 2 {
		t.Errorf("held %d, want the first 2 only", got)
	}
	// IDs are counted per sender: B's ID does not block D's bundle.
	h := header()
	h.Sender = "D"
	fromD, err := Seal(h, [][]byte{entry(t, "D", "entry-3", "A")}, signKey("D"))
	if err != nil {
		t.Fatal(err)
	}
	e.accepted(t, fromD)
}

func TestOversizedBundleIsRejected(t *testing.T) {
	e := setup(t)
	raw := append(bundle(t, nil), make([]byte, MaxBundle)...)
	e.rejected(t, raw, "too large")
	e.rejected(t, nil, "empty")

	// Seal refuses to make one.
	many := make([][]byte, MaxEntries+1)
	for i := range many {
		many[i] = []byte{0}
	}
	if _, err := Seal(header(), many, signKey("B")); err == nil {
		t.Error("Seal made a bundle with too many entries")
	}
	big := bytes.Repeat([]byte{0}, MaxBundle)
	if _, err := Seal(header(), [][]byte{big}, signKey("B")); err == nil {
		t.Error("Seal made a bundle over the size limit")
	}
}

// Signed by B, so the signature holds, but the body is not a bundle.
func TestMalformedCBORIsRejected(t *testing.T) {
	e := setup(t)
	e.rejected(t, []byte("\xff\x00not cbor"), "malformed")

	h := header()
	good, err := encMode.Marshal(wire{h, [][]byte{entry(t, "B", "entry-1", "A")}})
	if err != nil {
		t.Fatal(err)
	}
	many := make([][]byte, MaxEntries+1)
	for i := range many {
		many[i] = []byte{0}
	}
	tooMany, _ := encMode.Marshal(wire{h, many})
	for name, body := range map[string][]byte{
		"not CBOR":      []byte("\xff"),
		"cut short":     good[:len(good)-3],
		"trailing data": append(bytes.Clone(good), 0),
		"duplicate key": dupKey(t, good),
		"unknown field": mustMarshal(t, map[string]any{"h": h, "e": [][]byte{}, "x": 1}),
		"long integers": longInt(t, good),
		"indefinite":    append([]byte{0xbf}, append(bytes.Clone(good[1:]), 0xff)...),
		"no entries":    mustMarshal(t, wire{h, [][]byte{}}),
		"too many":      tooMany,
		"bad header":    mustMarshal(t, wire{Header{Version: 2}, [][]byte{{0}}}),
	} {
		raw, err := envelope.SignBundle(body, "B", signKey("B"), MaxBundle)
		if err != nil {
			t.Fatal(name, err)
		}
		t.Run(name, func(t *testing.T) { e.rejected(t, raw, "malformed bundle") })
	}
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := encMode.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// dupKey writes the map with "e" twice: {"e": [], "e": ..., "h": ...}.
func dupKey(t *testing.T, good []byte) []byte {
	t.Helper()
	if good[0] != 0xa2 {
		t.Fatalf("expected a map of 2, got %x", good[0])
	}
	return append([]byte{0xa3, 0x61, 'e', 0x80}, good[1:]...)
}

// longInt writes the bundle's version as a two-byte integer: the same data
// written another way. The header comes after the entries, which hold a
// version of their own.
func longInt(t *testing.T, good []byte) []byte {
	t.Helper()
	short := []byte("gversion\x01")
	i := bytes.LastIndex(good, short)
	if i < 0 || i < bytes.Index(good, []byte("\x61h")) {
		t.Fatal("bundle version not found")
	}
	return append(append(bytes.Clone(good[:i]), "gversion\x18\x01"...), good[i+len(short):]...)
}

func TestBadEntryRejectsTheWholeBundle(t *testing.T) {
	e := setup(t)
	good := entry(t, "B", "entry-1", "A", "B")
	changed := bytes.Clone(entry(t, "D", "entry-2", "A", "D"))
	changed[len(changed)-1] ^= 1
	n := 0
	for name, entries := range map[string][][]byte{
		"changed entry":        {good, changed},
		"not locked for A":     {good, entry(t, "D", "entry-2", "C", "D")},
		"same entry twice":     {good, good},
		"one ID, two entries":  {good, entry(t, "B", "entry-1", "A")},
		"unknown author":       {good, entry(t, "Z", "entry-2", "A")},
		"not an entry":         {good, []byte{0}},
		"an announcement":      {good, announcement(t)},
		"a bundle in a bundle": {good, bundle(t, nil)},
	} {
		n++
		h := header()
		h.BundleID = fmt.Sprintf("bundle-%d", n)
		raw, err := Seal(h, entries, signKey("B"))
		if err != nil {
			t.Fatal(name, err)
		}
		t.Run(name, func(t *testing.T) { e.rejected(t, raw, "entry 1") })
	}
	if got := e.pending(t); got != 0 {
		t.Errorf("held %d entries from refused bundles", got)
	}
}

func announcement(t *testing.T) []byte {
	t.Helper()
	raw, err := envelope.Announce(envelope.Announcement{Hospital: "D", Key: sealKey("D").PublicKey().Bytes(), From: now.Unix(), Until: now.Add(time.Hour).Unix()}, signKey("D"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestExpiredEntryRejectsTheBundle(t *testing.T) {
	e := setup(t)
	h := envelope.Header{Version: 1, EntryID: "entry-1", FileID: "file-1", Type: "transfer", Hospital: "B", Author: "staff-017",
		CreatedAt: now.Add(-2 * time.Hour).Unix(), ExpiresAt: now.Add(-time.Hour).Unix()}
	old, err := envelope.Seal(h, content, map[string]hpke.PublicKey{"A": sealKey("A").PublicKey()}, signKey("B"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := Seal(header(), [][]byte{old}, signKey("B"))
	if err != nil {
		t.Fatal(err)
	}
	e.rejected(t, raw, "entry 0")
}

func TestWrongDestinationIsRejected(t *testing.T) {
	e := setup(t)
	e.rejected(t, bundle(t, func(h *Header) { h.Destination = "C" }), "addressed to C")
}

// The checks run in the order docs/courier.md gives. Each case fails two
// checks; the audit must name the earlier one.
func TestChecksRunInOrder(t *testing.T) {
	t.Run("size before signature", func(t *testing.T) {
		e := setup(t)
		e.rejected(t, make([]byte, MaxBundle+1), "too large")
	})
	t.Run("signature before expiry", func(t *testing.T) {
		e := setup(t)
		expired := bundle(t, func(h *Header) { h.Expires = now.Unix() })
		e.rejected(t, bytes.Replace(expired, []byte("bundle-1"), []byte("bundle-9"), 1), "signature")
	})
	t.Run("signature before seen", func(t *testing.T) {
		// A stranger sends a forgery with the real bundle's ID first. It must
		// not use the ID up.
		e := setup(t)
		real := bundle(t, nil)
		h := header()
		body := mustMarshal(t, wire{h, [][]byte{entry(t, "B", "entry-1", "A")}})
		forged, err := envelope.SignBundle(body, "B", signKey("Z"), MaxBundle)
		if err != nil {
			t.Fatal(err)
		}
		e.rejected(t, forged, "signature")
		e.accepted(t, real)
	})
	t.Run("expiry before seen", func(t *testing.T) {
		e := setup(t)
		raw := bundle(t, nil)
		e.r.Now = func() time.Time { return now.Add(48 * time.Hour) }
		e.rejected(t, raw, "expired")
		e.r.Now = func() time.Time { return now }
		e.accepted(t, raw)
	})
	t.Run("seen before entries", func(t *testing.T) {
		// D is removed after its entry arrived: a replay is still named a
		// replay, so entries were not checked first.
		e := setup(t)
		raw := bundle(t, nil)
		e.accepted(t, raw)
		e.r.Directory = e.v2
		e.rejected(t, raw, "replayed")
	})
	t.Run("all entries before quarantine", func(t *testing.T) {
		e := setup(t)
		bad := bytes.Clone(entry(t, "D", "entry-2", "A"))
		bad[len(bad)-1] ^= 1
		raw, err := Seal(header(), [][]byte{entry(t, "B", "entry-1", "A"), bad}, signKey("B"))
		if err != nil {
			t.Fatal(err)
		}
		e.rejected(t, raw, "entry 1") // and rejected checks nothing was held
	})
}

func TestSealRefusesBadHeaders(t *testing.T) {
	entries := [][]byte{entry(t, "B", "entry-1", "A")}
	for name, change := range map[string]func(*Header){
		"version":       func(h *Header) { h.Version = 2 },
		"no ID":         func(h *Header) { h.BundleID = "" },
		"odd sender":    func(h *Header) { h.Sender = "../B" },
		"to itself":     func(h *Header) { h.Destination = "B" },
		"ends first":    func(h *Header) { h.Expires = h.Created },
		"too long":      func(h *Header) { h.Expires = h.Created + int64(MaxLifetime/time.Second) + 1 },
		"no copies":     func(h *Header) { h.Copies = 0 },
		"many copies":   func(h *Header) { h.Copies = MaxCopies + 1 },
		"no created at": func(h *Header) { h.Created = 0 },
	} {
		h := header()
		change(&h)
		if _, err := Seal(h, entries, signKey(h.Sender)); err == nil {
			t.Errorf("%s: sealed", name)
		}
	}
	if _, err := Seal(header(), nil, signKey("B")); err == nil {
		t.Error("an empty bundle was sealed")
	}
}

func TestMemorySeenForgetsOnlyExpiredBundles(t *testing.T) {
	var s MemorySeen
	exp := now.Add(time.Hour)
	if first, err := s.Add("B", "bundle-1", exp, now); !first || err != nil {
		t.Fatal(first, err)
	}
	if first, _ := s.Add("B", "bundle-1", exp, now.Add(59*time.Minute)); first {
		t.Error("forgotten before it expired")
	}
	if first, _ := s.Add("C", "bundle-1", exp, now); !first {
		t.Error("IDs are per sender")
	}
	s.Add("B", "bundle-2", now.Add(2*time.Hour), exp)
	if n := len(s.seen); n != 1 {
		t.Errorf("kept %d after expiry, want 1", n)
	}
}

// Entries nobody can see arriving are not taken in.
func TestNothingHeldWithoutTheAudit(t *testing.T) {
	e := setup(t)
	e.log.Close()
	if err := e.r.Receive(ctx, bundle(t, nil)); err != ErrRejected {
		t.Fatalf("without the audit: %v", err)
	}
	if got := e.pending(t); got != 0 {
		t.Errorf("held %d entries with no audit line", got)
	}
}
