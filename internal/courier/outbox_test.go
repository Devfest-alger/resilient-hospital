package courier

import (
	"bytes"
	"context"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
	"github.com/Devfest-alger/resilient-hospital/internal/network/queue"
	"github.com/Devfest-alger/resilient-hospital/internal/quarantine"
	"github.com/Devfest-alger/resilient-hospital/internal/store"
)

// site is one hospital's gateway: its own database, audit, queue (#8),
// courier outbox and courier receiver, all real.
type site struct {
	name      string
	dbPath    string
	auditPath string
	db        *sql.DB
	log       *audit.Log
	q         *queue.Queue
	out       *Outbox
	in        *Receiver
	list      *directory.List
	clock     *time.Time
}

func (s *site) members() (Members, error) { return s.list, nil }

// open (or opens again, after a restart) a hospital's gateway at its paths.
func (s *site) open(t *testing.T) {
	t.Helper()
	db, err := store.Open(ctx, s.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	log, err := audit.Open(s.auditPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { log.Close() })
	clock := func() time.Time { return *s.clock }
	log.Now = clock
	s.db, s.log = db, log
	s.q = &queue.Queue{DB: db, Self: s.name, Audit: log, Now: clock}
	s.out = &Outbox{DB: db, Self: s.name, Signer: signKey(s.name), Directory: s.members, Audit: log, Now: clock}
	s.in = &Receiver{Self: s.name, Directory: s.list, Seen: &StoreSeen{DB: db}, Audit: log, Now: clock, Signer: signKey(s.name),
		Quarantine: &Messages{DB: db, Self: s.name, Key: sealKey(s.name), Directory: s.list, Accept: s.q.Accept, Now: clock}}
}

// restart closes the gateway and opens it again on the same files.
func (s *site) restart(t *testing.T) {
	t.Helper()
	s.db.Close()
	s.log.Close()
	s.open(t)
}

func newSite(t *testing.T, name string, list *directory.List, clock *time.Time) *site {
	t.Helper()
	dir := t.TempDir()
	s := &site{name: name, dbPath: filepath.Join(dir, store.File), auditPath: filepath.Join(dir, "audit.db"), list: list, clock: clock}
	s.open(t)
	return s
}

// world is hospitals A, B, C and D on one clock, with the signed list v1
// (D listed) and v2 (D removed).
type world struct {
	clock  time.Time
	v1, v2 *directory.List
	sites  map[string]*site
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{clock: now, sites: map[string]*site{}}
	w.v1, w.v2 = lists(t)
	for _, n := range []string{"A", "B", "C", "D"} {
		w.sites[n] = newSite(t, n, w.v1, &w.clock)
	}
	return w
}

// nebula sends A's queue over a pretend peer port straight into to's
// receiving route, with A as the caller proved by its key.
func (w *world) nebula(from, to string) {
	w.sites[from].q.Call = func(ctx context.Context, dest string, body []byte) ([]byte, error) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, queue.Path, bytes.NewReader(body))
		w.sites[dest].q.Receive(rec, req, from)
		res := rec.Result()
		raw, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("status %d", res.StatusCode)
		}
		return raw, nil
	}
}

func (s *site) send(t *testing.T, to, text string) string {
	t.Helper()
	id, err := s.q.Send(ctx, "staff-001", to, queue.KindNote, []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (s *site) fill(t *testing.T, to string) string {
	t.Helper()
	id, err := s.out.Fill(ctx, to)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// take is a device taking the one bundle waiting for to: the file that
// "hospital courier export" writes on it.
func (s *site) take(t *testing.T, to string) []byte {
	t.Helper()
	paths, err := s.out.Export(ctx, to, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 {
		t.Fatalf("took %d bundles, want 1", len(paths))
	}
	raw, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func (s *site) inbox(t *testing.T) []queue.Incoming {
	t.Helper()
	in, err := queue.Inbox(ctx, s.db, 100)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func (s *site) bundles(t *testing.T) []Bundle {
	t.Helper()
	b, err := s.out.List(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (s *site) state(t *testing.T, id string) string {
	t.Helper()
	for _, b := range s.bundles(t) {
		if b.ID == id {
			return b.State
		}
	}
	t.Fatalf("bundle %s not in the outbox", id)
	return ""
}

// stored says whether the bundle's bytes are still in the outbox.
func (s *site) stored(t *testing.T, id string) bool {
	t.Helper()
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM courier_bundles WHERE bundle_id = ? AND bundle IS NOT NULL`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 1
}

func (s *site) messageState(t *testing.T, id string) string {
	t.Helper()
	var state string
	if err := s.db.QueryRowContext(ctx, `SELECT state FROM outbox WHERE id = ?`, id).Scan(&state); err != nil {
		t.Fatal(err)
	}
	return state
}

func (s *site) auditLines(t *testing.T) []line {
	t.Helper()
	db, err := sql.Open("sqlite", s.auditPath)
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

// refused checks a receipt is refused with the generic answer, the bundle's
// bytes and state stay as they were, and the audit names the reason.
func (s *site) refused(t *testing.T, receipt []byte, bundle, reason string) {
	t.Helper()
	before, lines := s.state(t, bundle), len(s.auditLines(t))
	if err := s.out.Confirm(ctx, receipt); err != ErrRejected {
		t.Fatalf("Confirm: %v, want only the generic rejection", err)
	}
	if !s.stored(t, bundle) || s.state(t, bundle) != before {
		t.Fatalf("bundle %s changed by a refused receipt: %s", bundle, s.state(t, bundle))
	}
	all := s.auditLines(t)
	if len(all) != lines+1 {
		t.Fatalf("audit has %d new lines, want 1", len(all)-lines)
	}
	if last := all[len(all)-1]; last.decision != audit.Denied || !strings.Contains(last.reason, reason) {
		t.Errorf("audit says %s %q, want denied with %q", last.decision, last.reason, reason)
	}
}

// receipt signs a receipt as hospital by, from the fields given.
func receipt(t *testing.T, by string, r Receipt) []byte {
	t.Helper()
	body, err := encMode.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := envelope.SignReceipt(body, by, signKey(by), MaxReceipt)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func goodReceipt(bundleID, sender, destination string, raw []byte) Receipt {
	sum := sha256.Sum256(raw)
	return Receipt{Version: Version, BundleID: bundleID, Sender: sender, Destination: destination, SHA256: sum[:], Received: now.Unix()}
}

// The outbox, its states and the receiver's replay memory survive a restart
// of both gateways.
func TestOutboxSurvivesRestart(t *testing.T) {
	w := newWorld(t)
	a, b := w.sites["A"], w.sites["B"]
	msg := a.send(t, "B", "invented note")
	id := a.fill(t, "B")
	if id == "" {
		t.Fatal("no bundle made for a waiting message")
	}
	raw := a.take(t, "B")

	a.restart(t)
	if got := a.state(t, id); got != StateInTransit {
		t.Fatalf("after a restart the bundle is %q, want in transit", got)
	}
	if again := a.take(t, "B"); !bytes.Equal(again, raw) {
		t.Fatal("after a restart the outbox gives other bytes")
	}
	if again := a.fill(t, "B"); again != "" {
		t.Fatalf("after a restart the same message was bundled again in %s", again)
	}

	rcpt, err := b.in.Accept(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	b.restart(t)
	if repeated, err := b.in.Accept(ctx, raw); err != nil || !bytes.Equal(repeated, rcpt) {
		t.Fatalf("lost receipt retry after restart: %v", err)
	}
	if err := b.in.Receive(ctx, raw); err != ErrRejected {
		t.Fatalf("replayed entries accepted: %v", err)
	}
	if in := b.inbox(t); len(in) != 1 || in[0].ID != msg || in[0].From != "A" || string(in[0].Body) != "invented note" {
		t.Fatalf("inbox %+v", in)
	}

	a.restart(t)
	if err := a.out.Confirm(ctx, rcpt); err != nil {
		t.Fatal(err)
	}
	a.restart(t)
	if got := a.state(t, id); got != StateDelivered || a.stored(t, id) {
		t.Fatalf("after a receipt and a restart: %q, bytes kept %v", got, a.stored(t, id))
	}
	if got := a.messageState(t, msg); got != queue.Delivered {
		t.Errorf("the message is %q, want delivered", got)
	}
}

// When the network returns, a message that went both ways is stored once,
// whichever way arrived first, and is not sent again.
func TestNebulaAndCourierGiveNoDuplicate(t *testing.T) {
	for _, nebulaFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("nebula first %v", nebulaFirst), func(t *testing.T) {
			w := newWorld(t)
			a, b := w.sites["A"], w.sites["B"]
			w.nebula("A", "B")
			msg := a.send(t, "B", "invented note")
			id := a.fill(t, "B")
			raw := a.take(t, "B")

			var rcpt []byte
			viaCourier := func() {
				var err error
				if rcpt, err = b.in.Accept(ctx, raw); err != nil {
					t.Fatal(err)
				}
				if err := a.out.Confirm(ctx, rcpt); err != nil {
					t.Fatal(err)
				}
			}
			if nebulaFirst {
				if _, err := a.q.SendNext(ctx, "B"); err != nil {
					t.Fatal(err)
				}
				viaCourier()
			} else {
				viaCourier()
				// The receipt marked it delivered: nothing is sent again.
				if _, err := a.q.SendNext(ctx, "B"); err == nil {
					t.Fatal("the message was sent again after its receipt")
				}
				// Even if it was sent before the receipt came back, it
				// is stored once.
				if err := b.q.Accept(ctx, "A", queue.Message{ID: msg, To: "B", Kind: queue.KindNote, Body: []byte("invented note")}); err != nil {
					t.Fatal(err)
				}
			}
			var got int
			for _, m := range b.inbox(t) {
				if m.ID == msg {
					got++
				}
			}
			if got != 1 {
				t.Fatalf("message stored %d times, want 1", got)
			}
			received := 0
			for _, l := range b.auditLines(t) {
				if strings.Contains(l.reason, msg) {
					received++
				}
			}
			if received != 1 {
				t.Errorf("audit says message received %d times, want 1", received)
			}
			if a.state(t, id) != StateDelivered || a.messageState(t, msg) != queue.Delivered {
				t.Errorf("bundle %s, message %s", a.state(t, id), a.messageState(t, msg))
			}
		})
	}
}

// A hospital never confirms a bundle that was not made for it.
func TestReceiptNotAddressedToSignerIsRefused(t *testing.T) {
	w := newWorld(t)
	a := w.sites["A"]
	a.send(t, "B", "for B")
	a.send(t, "C", "for C")
	forB := a.fill(t, "B")
	forC := a.fill(t, "C")
	rawB, rawC := a.take(t, "B"), a.take(t, "C")

	// C signs a receipt for B's bundle, as itself.
	a.refused(t, receipt(t, "C", goodReceipt(forB, "A", "C", rawB)), forB, "made for B")
	// C signs a receipt naming B as the destination.
	a.refused(t, receipt(t, "C", goodReceipt(forB, "A", "B", rawB)), forB, "signed by C but names B")
	// B confirms C's bundle.
	a.refused(t, receipt(t, "B", goodReceipt(forC, "A", "B", rawC)), forC, "made for C")
	// A receipt for a bundle another hospital made.
	a.refused(t, receipt(t, "B", goodReceipt(forB, "C", "B", rawB)), forB, "bundle C made")
	// A receipt for a bundle that is not in the outbox.
	a.refused(t, receipt(t, "B", goodReceipt("unknown-bundle", "A", "B", rawB)), forB, "not in the outbox")
	// The right hospital, but other bytes than the bundle.
	a.refused(t, receipt(t, "B", goodReceipt(forB, "A", "B", rawC)), forB, "names other bytes")

	// The real receipts still work.
	for _, s := range []*site{w.sites["B"], w.sites["C"]} {
		raw := rawB
		if s.name == "C" {
			raw = rawC
		}
		rcpt, err := s.in.Accept(ctx, raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := a.out.Confirm(ctx, rcpt); err != nil {
			t.Fatal(err)
		}
	}
	if a.state(t, forB) != StateDelivered || a.state(t, forC) != StateDelivered {
		t.Error("real receipts were not taken")
	}
}

func TestReceiptFromUnknownOrRemovedHospitalIsRefused(t *testing.T) {
	w := newWorld(t)
	a := w.sites["A"]
	a.send(t, "D", "for D")
	forD := a.fill(t, "D")
	raw := a.take(t, "D")

	// Z is in no list: a key of its own.
	a.refused(t, receipt(t, "Z", goodReceipt(forD, "A", "Z", raw)), forD, "bad signature")
	// Z signs with its key but names D.
	body, err := encMode.Marshal(goodReceipt(forD, "A", "D", raw))
	if err != nil {
		t.Fatal(err)
	}
	forged, err := envelope.SignReceipt(body, "D", signKey("Z"), MaxReceipt)
	if err != nil {
		t.Fatal(err)
	}
	a.refused(t, forged, forD, "bad signature")

	// D took the bundle in, then was removed from the list.
	rcpt, err := w.sites["D"].in.Accept(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	a.list = w.v2
	a.refused(t, rcpt, forD, "bad signature")
	a.list = w.v1
	if err := a.out.Confirm(ctx, rcpt); err != nil {
		t.Fatalf("the same receipt while D is listed: %v", err)
	}
}

func TestReceiptReplayedOrAlteredChangesNothing(t *testing.T) {
	w := newWorld(t)
	a, b := w.sites["A"], w.sites["B"]
	msg := a.send(t, "B", "invented note")
	id := a.fill(t, "B")
	raw := a.take(t, "B")
	rcpt, err := b.in.Accept(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}

	for i := range rcpt {
		changed := bytes.Clone(rcpt)
		changed[i] ^= 1
		before := len(a.auditLines(t))
		if err := a.out.Confirm(ctx, changed); err != ErrRejected {
			t.Fatalf("byte %d changed: %v", i, err)
		}
		if !a.stored(t, id) || a.state(t, id) != StateInTransit || a.messageState(t, msg) != queue.Waiting {
			t.Fatalf("byte %d changed and the outbox changed", i)
		}
		if len(a.auditLines(t)) != before+1 {
			t.Fatalf("byte %d: refusal not audited", i)
		}
	}
	for name, bad := range map[string][]byte{
		"empty":       nil,
		"too large":   append(bytes.Clone(rcpt), make([]byte, MaxReceipt)...),
		"not cbor":    []byte("\xff\x00"),
		"the bundle":  raw,
		"an entry":    entry(t, "B", "entry-1", "A"),
		"wrong field": receipt(t, "B", Receipt{Version: 2, BundleID: id, Sender: "A", Destination: "B", SHA256: make([]byte, 32), Received: 1}),
	} {
		t.Run(name, func(t *testing.T) { a.refused(t, bad, id, "") })
	}

	if err := a.out.Confirm(ctx, rcpt); err != nil {
		t.Fatal(err)
	}
	lines := len(a.auditLines(t))
	var deliveredAt int64
	a.db.QueryRowContext(ctx, `SELECT delivered_at FROM courier_bundles WHERE bundle_id = ?`, id).Scan(&deliveredAt)
	w.clock = now.Add(time.Hour)
	if err := a.out.Confirm(ctx, rcpt); err != nil {
		t.Fatalf("a replayed receipt: %v", err)
	}
	var after int64
	a.db.QueryRowContext(ctx, `SELECT delivered_at FROM courier_bundles WHERE bundle_id = ?`, id).Scan(&after)
	if after != deliveredAt || len(a.auditLines(t)) != lines || a.state(t, id) != StateDelivered {
		t.Errorf("a replayed receipt changed something: %d to %d, %d audit lines", deliveredAt, after, len(a.auditLines(t))-lines)
	}
}

func TestExpiredBundleIsNeverDelivered(t *testing.T) {
	w := newWorld(t)
	a, b := w.sites["A"], w.sites["B"]
	msg := a.send(t, "B", "invented note")
	id := a.fill(t, "B")
	raw := a.take(t, "B")

	w.clock = now.Add(DefaultLifetime)
	if got := a.state(t, id); got != StateExpired {
		t.Fatalf("state %q, want expired", got)
	}
	if got, err := a.out.Export(ctx, "B", t.TempDir()); err != nil || len(got) != 0 {
		t.Fatalf("an expired bundle was given to a device: %d, %v", len(got), err)
	}
	if _, err := b.in.Accept(ctx, raw); err != ErrRejected {
		t.Fatalf("an expired bundle was taken in: %v", err)
	}
	if in := b.inbox(t); len(in) != 0 {
		t.Fatalf("delivered from an expired bundle: %+v", in)
	}
	// Still waiting, the message goes into a new bundle.
	next := a.fill(t, "B")
	if next == "" || next == id {
		t.Fatalf("no new bundle after expiry: %q", next)
	}
	if _, err := b.in.Accept(ctx, a.take(t, "B")); err != nil {
		t.Fatal(err)
	}
	if in := b.inbox(t); len(in) != 1 || in[0].ID != msg {
		t.Fatalf("inbox %+v", in)
	}
}

// Nothing leaves the outbox without a valid receipt, and not without an
// audit line either.
func TestNothingDeletedWithoutValidReceipt(t *testing.T) {
	w := newWorld(t)
	a, b := w.sites["A"], w.sites["B"]
	a.send(t, "B", "invented note")
	id := a.fill(t, "B")
	raw := a.take(t, "B")
	rcpt, err := b.in.Accept(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	// The database itself refuses to drop the bytes of a bundle not delivered.
	if _, err := a.db.ExecContext(ctx, `UPDATE courier_bundles SET bundle = NULL WHERE bundle_id = ?`, id); err == nil {
		t.Fatal("bytes removed from a bundle not delivered")
	}
	a.log.Close()
	if err := a.out.Confirm(ctx, rcpt); err != ErrRejected {
		t.Fatalf("without the audit: %v", err)
	}
	if !a.stored(t, id) {
		t.Fatal("deleted with no audit line")
	}
}

func TestStatusShown(t *testing.T) {
	w := newWorld(t)
	a, b := w.sites["A"], w.sites["B"]
	a.send(t, "B", "one")
	a.send(t, "B", "two")
	id := a.fill(t, "B")
	list := a.bundles(t)
	if len(list) != 1 || list[0].State != StateWaiting || list[0].Messages != 2 || list[0].Destination != "B" {
		t.Fatalf("%+v", list)
	}
	raw := a.take(t, "B")
	if got := a.state(t, id); got != StateInTransit {
		t.Fatalf("after a device took it: %q", got)
	}
	rcpt, err := b.in.Accept(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.out.Confirm(ctx, rcpt); err != nil {
		t.Fatal(err)
	}
	if got := a.bundles(t)[0]; got.State != StateDelivered || got.Delivered.IsZero() {
		t.Fatalf("after its receipt: %+v", got)
	}
}

// Only hospitals the network status shows as cut off get bundles, and a
// message is in one live bundle at a time.
func TestRunFillsOnlyForUnreachableHospitals(t *testing.T) {
	w := newWorld(t)
	a := w.sites["A"]
	a.send(t, "B", "for B")
	a.send(t, "C", "for C")
	a.out.Every = time.Millisecond
	a.out.Unreachable = func(context.Context) ([]string, error) { return []string{"B"}, nil }
	run, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { a.out.Run(run); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for len(a.bundles(t)) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond) // more rounds: still one bundle
	stop()
	<-done
	list := a.bundles(t)
	if len(list) != 1 || list[0].Destination != "B" || list[0].Messages != 1 {
		t.Fatalf("%+v", list)
	}
	if id := a.fill(t, "B"); id != "" {
		t.Errorf("a message already in a live bundle was bundled again in %s", id)
	}
	if _, err := a.out.Fill(ctx, "Z"); err == nil {
		t.Error("a bundle was made for a hospital not in the list")
	}
}

// What a courier carries cannot be read without the destination's key.
func TestBundledMessageIsLockedForTheDestinationOnly(t *testing.T) {
	w := newWorld(t)
	a := w.sites["A"]
	a.send(t, "B", "invented secret note")
	a.fill(t, "B")
	raw := a.take(t, "B")
	if bytes.Contains(raw, []byte("invented secret note")) {
		t.Fatal("the note can be read in the bundle")
	}
	body, _, err := envelope.VerifyBundle(raw, w.v1, MaxBundle)
	if err != nil {
		t.Fatal(err)
	}
	var wb wire
	if err := decMode.Unmarshal(body, &wb); err != nil {
		t.Fatal(err)
	}
	e, err := envelope.Verify(wb.Entries[0], w.v1)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Receivers(); len(got) != 1 || got[0] != "B" {
		t.Errorf("locked for %v", got)
	}
	if _, _, err := e.Open("C", sealKey("C"), now); err == nil {
		t.Error("C opened a message for B")
	}
}

// The receiving side checks the message inside, too.
func TestMessagesHolderRefuses(t *testing.T) {
	w := newWorld(t)
	b := w.sites["B"]
	h := b.in.Quarantine.(*Messages)

	// A message entry signed by A, locked for B, but saying it is for C.
	content, err := encMode.Marshal(message{To: "C", Kind: queue.KindNote, At: "", Body: []byte("x")})
	if err != nil {
		t.Fatal(err)
	}
	eh := envelope.Header{Version: 1, EntryID: "01JAAAAAAAAAAAAAAAAAAAAAAA", FileID: messageFile, Type: TypeMessage, Hospital: "A", Author: "gateway", CreatedAt: now.Unix()}
	raw, err := envelope.Seal(eh, content, map[string]hpke.PublicKey{"B": sealKey("B").PublicKey()}, signKey("A"))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Hold(ctx, quarantineIn("A", eh.EntryID, TypeMessage, raw)); err == nil {
		t.Error("a message for C was taken in by B")
	}
	// The field says B wrote it; the signature says A.
	if err := h.Hold(ctx, quarantineIn("B", eh.EntryID, TypeMessage, raw)); err == nil {
		t.Error("the sender was taken from a field")
	}
	// A real message for B, signed by A, but the field claims C sent it.
	forB, err := encMode.Marshal(message{To: "B", Kind: queue.KindNote, Body: []byte("x")})
	if err != nil {
		t.Fatal(err)
	}
	eh.EntryID = "01JBBBBBBBBBBBBBBBBBBBBBBB"
	real, err := envelope.Seal(eh, forB, map[string]hpke.PublicKey{"B": sealKey("B").PublicKey()}, signKey("A"))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Hold(ctx, quarantineIn("C", eh.EntryID, TypeMessage, real)); err == nil {
		t.Fatal("mismatched signed sender accepted")
	}
	for _, m := range b.inbox(t) {
		if m.From != "A" {
			t.Errorf("stored as from %s; the signature says A", m.From)
		}
	}
	// A record that is not a message, with no waiting area: refused.
	if err := h.Hold(ctx, quarantineIn("B", "entry-1", "transfer", entry(t, "B", "entry-1", "B"))); err == nil {
		t.Error("a record was taken in without a waiting area")
	}
}

// Accept with no signing key takes nothing in.
func TestAcceptNeedsASigningKey(t *testing.T) {
	w := newWorld(t)
	a, b := w.sites["A"], w.sites["B"]
	a.send(t, "B", "invented note")
	a.fill(t, "B")
	raw := a.take(t, "B")
	b.in.Signer = nil
	if _, err := b.in.Accept(ctx, raw); err != ErrRejected {
		t.Fatalf("%v", err)
	}
	if len(b.inbox(t)) != 0 {
		t.Fatal("taken in with no receipt possible")
	}
	b.in.Signer = signKey("A")
	if _, err := b.in.Accept(ctx, raw); err != ErrRejected {
		t.Fatalf("wrong signing key accepted: %v", err)
	}
	b.in.Signer = signKey("B")
	if _, err := b.in.Accept(ctx, raw); err != nil {
		t.Fatalf("the same bundle was used up: %v", err)
	}
}

func TestStoreSeenForgetsOnlyExpiredBundles(t *testing.T) {
	w := newWorld(t)
	s := &StoreSeen{DB: w.sites["A"].db}
	exp := now.Add(time.Hour)
	if first, err := s.Add("B", "bundle-1", exp, now); !first || err != nil {
		t.Fatal(first, err)
	}
	if first, err := s.Add("B", "bundle-1", exp, now.Add(59*time.Minute)); first || err != nil {
		t.Error("forgotten before it expired", err)
	}
	if first, _ := s.Add("C", "bundle-1", exp, now); !first {
		t.Error("IDs are per sender")
	}
	if first, _ := s.Add("B", "bundle-1", now.Add(3*time.Hour), exp); !first {
		t.Error("not forgotten once expired")
	}
	if _, err := (&StoreSeen{}).Add("B", "x", exp, now); err == nil {
		t.Error("no database, and no error")
	}
}

func quarantineIn(from, id, typ string, raw []byte) quarantine.Incoming {
	return quarantine.Incoming{From: from, EntryID: id, Type: typ, Payload: raw}
}

// A receipt is signed in one encoding only: the same data written another
// way, even signed by the right hospital, is refused.
func TestReceiptInAnotherEncodingIsRefused(t *testing.T) {
	w := newWorld(t)
	a := w.sites["A"]
	a.send(t, "B", "invented note")
	id := a.fill(t, "B")
	raw := a.take(t, "B")
	body, err := encMode.Marshal(goodReceipt(id, "A", "B", raw))
	if err != nil {
		t.Fatal(err)
	}
	short := []byte("gversion\x01")
	i := bytes.Index(body, short)
	if i < 0 {
		t.Fatal("version not found")
	}
	long := append(append(bytes.Clone(body[:i]), "gversion\x18\x01"...), body[i+len(short):]...)
	signed, err := envelope.SignReceipt(long, "B", signKey("B"), MaxReceipt)
	if err != nil {
		t.Fatal(err)
	}
	a.refused(t, signed, id, "one allowed way")
}

// A signed receipt removes every registered courier copy, including after restart.
func TestReceiptRemovesCourierCopies(t *testing.T) {
	w := newWorld(t)
	a, b := w.sites["A"], w.sites["B"]
	a.send(t, "B", "invented note")
	id := a.fill(t, "B")
	dirs := []string{t.TempDir(), t.TempDir()}
	for _, dir := range dirs {
		if _, err := a.out.Export(ctx, "B", dir); err != nil {
			t.Fatal(err)
		}
	}
	raw := a.take(t, "B")
	a.restart(t)
	rcpt, err := b.in.Accept(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.out.Confirm(ctx, rcpt); err != nil {
		t.Fatal(err)
	}
	for _, dir := range dirs {
		if _, err := os.Stat(filepath.Join(dir, id+".bundle")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("courier copy remains: %v", err)
		}
	}
}

// Cleanup must never delete a replacement file that is not the signed bundle.
func TestReceiptDoesNotDeleteReplacedCourierCopy(t *testing.T) {
	w := newWorld(t)
	a, b := w.sites["A"], w.sites["B"]
	a.send(t, "B", "invented note")
	id := a.fill(t, "B")
	dir := t.TempDir()
	if _, err := a.out.Export(ctx, "B", dir); err != nil {
		t.Fatal(err)
	}
	raw := a.take(t, "B")
	file := filepath.Join(dir, id+".bundle")
	if err := os.WriteFile(file, []byte("unrelated synthetic file"), 0600); err != nil {
		t.Fatal(err)
	}
	rcpt, err := b.in.Accept(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.out.Confirm(ctx, rcpt); err == nil {
		t.Fatal("cleanup silently accepted a changed copy")
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "unrelated synthetic file" {
		t.Fatalf("replacement deleted: %q %v", got, err)
	}
	// Restore the original copy and replay the verified receipt to retry cleanup.
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.out.Confirm(ctx, rcpt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestOutboxDoesNotStarveMessagesBeyondLiveBundles(t *testing.T) {
	w := newWorld(t)
	a := w.sites["A"]
	for i := 0; i < 5*MaxEntries+1; i++ {
		a.send(t, "B", "invented")
	}
	for i := 0; i < 6; i++ {
		if id := a.fill(t, "B"); id == "" {
			t.Fatalf("waiting messages starved at bundle %d", i)
		}
	}
}

func TestMaximumQueueMessageSurvivesCourierAndNebula(t *testing.T) {
	for _, networkFirst := range []bool{true, false} {
		t.Run(fmt.Sprint(networkFirst), func(t *testing.T) {
			w := newWorld(t)
			a, b := w.sites["A"], w.sites["B"]
			b.q.Kinds = map[string]func(context.Context, *sql.Tx, queue.Incoming) error{"binary": nil}
			body := make([]byte, queue.MaxBody)
			if _, err := rand.Read(body); err != nil {
				t.Fatal(err)
			}
			id, err := a.q.Send(ctx, "staff-001", "B", "binary", body)
			if err != nil {
				t.Fatal(err)
			}
			a.fill(t, "B")
			raw := a.take(t, "B")
			w.nebula("A", "B")
			if networkFirst {
				if _, err := a.q.SendNext(ctx, "B"); err != nil {
					t.Fatal(err)
				}
			}
			rcpt, err := b.in.Accept(ctx, raw)
			if err != nil {
				t.Fatal(err)
			}
			if err := a.out.Confirm(ctx, rcpt); err != nil {
				t.Fatal(err)
			}
			if err := b.q.Accept(ctx, "A", queue.Message{ID: id, To: "B", Kind: "binary", Body: body}); err != nil {
				t.Fatal(err)
			}
			got := b.inbox(t)
			if len(got) != 1 || !bytes.Equal(got[0].Body, body) {
				t.Fatal("maximum message lost or duplicated")
			}
		})
	}
}

func TestFragmentsAreDurableBoundedAndBoundToMessage(t *testing.T) {
	w := newWorld(t)
	a, b := w.sites["A"], w.sites["B"]
	a.send(t, "B", strings.Repeat("x", queue.MaxBody))
	a.fill(t, "B")
	raw := a.take(t, "B")
	body, _, err := envelope.VerifyBundle(raw, w.v1, MaxBundle)
	if err != nil {
		t.Fatal(err)
	}
	var bundle wire
	if err := decMode.Unmarshal(body, &bundle); err != nil {
		t.Fatal(err)
	}
	if len(bundle.Entries) != 2 {
		t.Fatalf("fragments %d", len(bundle.Entries))
	}
	hold := func(raw []byte) error {
		e, err := envelope.Verify(raw, w.v1)
		if err != nil {
			return err
		}
		h := e.Header()
		return b.in.Quarantine.Hold(ctx, quarantineIn(h.Hospital, h.EntryID, h.Type, raw))
	}
	if err := hold(bundle.Entries[0]); err != nil {
		t.Fatal(err)
	}
	if len(b.inbox(t)) != 0 {
		t.Fatal("partial message exposed")
	}
	b.restart(t)
	if err := hold(bundle.Entries[1]); err != nil {
		t.Fatal(err)
	}
	if len(b.inbox(t)) != 1 {
		t.Fatal("durable fragments did not assemble")
	}
	e, err := envelope.Verify(bundle.Entries[1], w.v1)
	if err != nil {
		t.Fatal(err)
	}
	content, _, err := e.Open("B", sealKey("B"), now)
	if err != nil {
		t.Fatal(err)
	}
	var original message
	if err := decMode.Unmarshal(content, &original); err != nil {
		t.Fatal(err)
	}
	for name, alter := range map[string]func(*message){
		"destination":        func(m *message) { m.To = "C" },
		"kind":               func(m *message) { m.Kind = "other" },
		"timestamp":          func(m *message) { m.At = "changed" },
		"digest":             func(m *message) { m.Digest = bytes.Repeat([]byte{1}, 32) },
		"part bound":         func(m *message) { m.Parts = 3 },
		"negative part":      func(m *message) { m.Part = -1 },
		"oversized fragment": func(m *message) { m.Body = make([]byte, queue.MaxBody/2+1) },
		"body conflict":      func(m *message) { m.Body = bytes.Repeat([]byte("y"), len(m.Body)) },
		"ID":                 func(m *message) { m.ID = "not-ulid" },
	} {
		t.Run(name, func(t *testing.T) {
			m := original
			m.Body = bytes.Clone(original.Body)
			m.Digest = bytes.Clone(original.Digest)
			alter(&m)
			content, err := encMode.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			changed, err := envelope.Seal(e.Header(), content, map[string]hpke.PublicKey{"B": sealKey("B").PublicKey()}, signKey("A"))
			if err != nil {
				t.Fatal(err)
			}
			if err := hold(changed); err == nil {
				t.Fatal("conflicting or invalid fragment accepted")
			}
		})
	}
}

func TestExportNeverOverwritesDeviceFile(t *testing.T) {
	w := newWorld(t)
	a := w.sites["A"]
	a.send(t, "B", "invented")
	id := a.fill(t, "B")
	dir := t.TempDir()
	path := filepath.Join(dir, id+".bundle")
	if err := os.WriteFile(path, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.out.Export(ctx, "B", dir); err == nil {
		t.Fatal("overwrote device file")
	}
	if got, _ := os.ReadFile(path); string(got) != "unrelated" {
		t.Fatalf("overwritten: %q", got)
	}
}

func TestAcceptRetriesInterruptedIngestionAfterRestart(t *testing.T) {
	for _, failCache := range []bool{false, true} {
		t.Run(fmt.Sprint(failCache), func(t *testing.T) {
			w := newWorld(t)
			a, b := w.sites["A"], w.sites["B"]
			a.send(t, "B", "first")
			a.send(t, "B", "second")
			a.fill(t, "B")
			raw := a.take(t, "B")
			trigger := `CREATE TRIGGER fail_receive BEFORE INSERT ON inbox WHEN NEW.body=x'7365636f6e64' BEGIN SELECT RAISE(ABORT,'synthetic failure'); END`
			if failCache {
				trigger = `CREATE TRIGGER fail_receive BEFORE UPDATE OF receipt ON courier_seen BEGIN SELECT RAISE(ABORT,'synthetic failure'); END`
			}
			if _, err := b.db.ExecContext(ctx, trigger); err != nil {
				t.Fatal(err)
			}
			if _, err := b.in.Accept(ctx, raw); err != ErrRejected {
				t.Fatalf("injected failure ignored: %v", err)
			}
			if _, err := b.db.ExecContext(ctx, `DROP TRIGGER fail_receive`); err != nil {
				t.Fatal(err)
			}
			b.restart(t)
			rcpt, err := b.in.Accept(ctx, raw)
			if err != nil {
				t.Fatalf("retry after restart: %v", err)
			}
			if err := a.out.Confirm(ctx, rcpt); err != nil {
				t.Fatal(err)
			}
			if got := b.inbox(t); len(got) != 2 {
				t.Fatalf("lost or duplicate messages: %+v", got)
			}
			repeated, err := b.in.Accept(ctx, raw)
			if err != nil || !bytes.Equal(repeated, rcpt) {
				t.Fatalf("cached receipt changed: %v", err)
			}
			if err := b.in.Receive(ctx, raw); err != ErrRejected {
				t.Fatalf("Receive accepted replay: %v", err)
			}
		})
	}
}

func TestIncompleteAcceptRefusesChangedBundleBytes(t *testing.T) {
	w := newWorld(t)
	a, b := w.sites["A"], w.sites["B"]
	a.send(t, "B", "synthetic")
	a.fill(t, "B")
	raw := a.take(t, "B")
	if _, err := b.db.ExecContext(ctx, `CREATE TRIGGER fail_receipt BEFORE UPDATE OF receipt ON courier_seen BEGIN SELECT RAISE(ABORT,'synthetic failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := b.in.Accept(ctx, raw); err != ErrRejected {
		t.Fatal(err)
	}
	if _, err := b.db.ExecContext(ctx, `DROP TRIGGER fail_receipt`); err != nil {
		t.Fatal(err)
	}
	body, _, err := envelope.VerifyBundle(raw, w.v1, MaxBundle)
	if err != nil {
		t.Fatal(err)
	}
	var wb wire
	if err := decMode.Unmarshal(body, &wb); err != nil {
		t.Fatal(err)
	}
	wb.Header.Copies++
	changed, err := Seal(wb.Header, wb.Entries, signKey("A"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.in.Accept(ctx, changed); err != ErrRejected {
		t.Fatalf("same ID changed signed bytes accepted: %v", err)
	}
	if _, err := b.in.Accept(ctx, raw); err != nil {
		t.Fatal(err)
	}
}

func TestFragmentDigestAndBoundsBeforeStorage(t *testing.T) {
	for _, bad := range []string{"digest", "parts", "part", "size"} {
		t.Run(bad, func(t *testing.T) {
			w := newWorld(t)
			b := w.sites["B"]
			digest := sha256.Sum256([]byte("synthetic"))
			m := message{ID: "01JAAAAAAAAAAAAAAAAAAAAAAA", Parts: 1, Digest: digest[:], To: "B", Kind: queue.KindNote, Body: []byte("synthetic")}
			switch bad {
			case "digest":
				m.Body = []byte("changed")
			case "parts":
				m.Parts = 3
			case "part":
				m.Part = 2
			case "size":
				m.Body = make([]byte, queue.MaxBody/2+1)
			}
			content, err := encMode.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			h := envelope.Header{Version: 1, EntryID: m.ID + "." + fmt.Sprint(m.Part), FileID: messageFile, Type: TypeMessage, Hospital: "A", Author: "gateway", CreatedAt: now.Unix()}
			raw, err := envelope.Seal(h, content, map[string]hpke.PublicKey{"B": sealKey("B").PublicKey()}, signKey("A"))
			if err != nil {
				t.Fatal(err)
			}
			if err := b.in.Quarantine.Hold(ctx, quarantineIn("A", h.EntryID, TypeMessage, raw)); err == nil {
				t.Fatal("invalid fragment accepted")
			}
			if len(b.inbox(t)) != 0 {
				t.Fatal("invalid fragment exposed")
			}
		})
	}
}

func TestCachedReceiptStillRequiresCurrentSourceMembership(t *testing.T) {
	w := newWorld(t)
	d, b := w.sites["D"], w.sites["B"]
	d.send(t, "B", "synthetic")
	d.fill(t, "B")
	raw := d.take(t, "B")
	if _, err := b.in.Accept(ctx, raw); err != nil {
		t.Fatal(err)
	}
	b.in.Directory = w.v2
	if _, err := b.in.Accept(ctx, raw); err != ErrRejected {
		t.Fatalf("removed source got cached receipt: %v", err)
	}
}

// A bundle taken in by Receive is a replay for Accept: the other way in does
// not take it in again, and gives no receipt.
func TestBundleTakenInByReceiveIsAReplayForAccept(t *testing.T) {
	w := newWorld(t)
	a, b := w.sites["A"], w.sites["B"]
	a.send(t, "B", "invented note")
	a.fill(t, "B")
	raw := a.take(t, "B")
	if err := b.in.Receive(ctx, raw); err != nil {
		t.Fatal(err)
	}
	lines := len(b.auditLines(t))
	if rcpt, err := b.in.Accept(ctx, raw); err != ErrRejected || rcpt != nil {
		t.Fatalf("Accept after Receive: %v, receipt %d bytes", err, len(rcpt))
	}
	all := b.auditLines(t)
	if len(all) != lines+1 || all[len(all)-1].decision != audit.Denied || !strings.Contains(all[len(all)-1].reason, "replayed") {
		t.Fatalf("audit %+v", all[lines:])
	}
	if in := b.inbox(t); len(in) != 1 {
		t.Fatalf("inbox %+v", in)
	}
}

// A valid receipt is written to the audit, as allowed, before the bundle
// leaves the outbox.
func TestValidReceiptIsAudited(t *testing.T) {
	w := newWorld(t)
	a, b := w.sites["A"], w.sites["B"]
	a.send(t, "B", "invented note")
	id := a.fill(t, "B")
	rcpt, err := b.in.Accept(ctx, a.take(t, "B"))
	if err != nil {
		t.Fatal(err)
	}
	lines := len(a.auditLines(t))
	if err := a.out.Confirm(ctx, rcpt); err != nil {
		t.Fatal(err)
	}
	all := a.auditLines(t)
	if len(all) != lines+1 {
		t.Fatalf("%d new audit lines, want 1", len(all)-lines)
	}
	if last := all[len(all)-1]; last.decision != audit.Allowed || !strings.Contains(last.reason, id) || !strings.Contains(last.reason, "from B") {
		t.Errorf("audit says %s %q", last.decision, last.reason)
	}
}
