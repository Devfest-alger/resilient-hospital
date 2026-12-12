package transfer

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
	"github.com/Devfest-alger/resilient-hospital/internal/network/queue"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
	"github.com/Devfest-alger/resilient-hospital/internal/network/shared"
	"github.com/Devfest-alger/resilient-hospital/internal/store"
)

// files stands in for the shared file of every hospital: one invented
// patient's file, readable only by the hospitals granted access.
type files struct {
	mu      sync.Mutex
	access  map[string][]string // file → hospitals
	written []string            // types written
}

type fileView struct {
	*files
	self string
}

func (f fileView) Grant(_ context.Context, file, _ string, to string) (shared.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Contains(f.access[file], f.self) {
		return shared.Result{}, shared.ErrNoAccess
	}
	f.access[file] = append(f.access[file], to)
	return shared.Result{Decision: rules.Decision{Answer: rules.Accepted}}, nil
}

func (f fileView) Share(_ context.Context, file, _, typ, _ string, _ any, _ []string) (shared.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.written = append(f.written, typ)
	return shared.Result{Decision: rules.Decision{Answer: rules.Accepted}}, nil
}

func (f fileView) Read(_ context.Context, file string) ([]shared.Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Contains(f.access[file], f.self) {
		return nil, shared.ErrNoAccess
	}
	return []shared.Entry{{Type: "access_grant", Patient: &shared.Patient{NameFR: "Invented Patient", Sex: "F", BirthYear: 1992}}}, nil
}

// records stands in for one hospital's own patients and stays.
type records struct {
	patients map[string]hospital.Patient
	stays    []hospital.StayIn
	here     bool // admission runs on this machine
}

func (r *records) Get(_ context.Context, id string) (hospital.Detail, error) {
	p, ok := r.patients[id]
	if !ok {
		return hospital.Detail{}, hospital.ErrNotFound
	}
	return hospital.Detail{Patient: p}, nil
}

func (r *records) add(in hospital.Identity, confirmed bool) hospital.Patient {
	p := hospital.Patient{ID: fmt.Sprintf("P%d", len(r.patients)+1), Identity: in, Confirmed: confirmed}
	r.patients[p.ID] = p
	return p
}

func (r *records) Register(_ context.Context, _ string, in hospital.Identity) (hospital.Patient, error) {
	if !r.here {
		return hospital.Patient{}, hospital.ErrNotHere
	}
	return r.add(in, true), nil
}

func (r *records) Provisional(_ context.Context, _ string, in hospital.Identity) (hospital.Patient, error) {
	if !r.here {
		return hospital.Patient{}, hospital.ErrNotHere
	}
	return r.add(in, false), nil
}

func (r *records) Admit(_ context.Context, _ string, in hospital.StayIn) (hospital.Stay, error) {
	if !r.here {
		return hospital.Stay{}, hospital.ErrNotHere
	}
	r.stays = append(r.stays, in)
	return hospital.Stay{Patient: in.Patient, Reason: in.Reason}, nil
}

type side struct {
	*Service
	q       *queue.Queue
	records *records
}

// pair makes hospitals A and B, each with its own database. A has one
// invented patient, P1, whose file f-1 only A can read.
func pair(t *testing.T) (a, b side) {
	shared := &files{access: map[string][]string{"f-1": {"A"}}}
	make := func(name string) side {
		db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), store.File))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		r := &records{patients: map[string]hospital.Patient{}, here: true}
		s := &Service{DB: db, Self: name, Files: fileView{shared, name}, Hospital: r,
			FileOf:    func(context.Context, string, bool) (string, error) { return "f-1", nil },
			Hospitals: func() ([]string, error) { return []string{"A", "B", "C"}, nil }}
		q := &queue.Queue{DB: db, Self: name, Kinds: s.Kinds()}
		return side{s, q, r}
	}
	a, b = make("A"), make("B")
	a.records.add(hospital.Identity{NameFR: "Invented Patient", Sex: "F", BirthYear: 1992}, true)
	return a, b
}

// deliver hands every message waiting in from's outbox to the hospital to.
func deliver(t *testing.T, from, to side) int {
	t.Helper()
	out, err := queue.Outbox(t.Context(), from.DB, 100)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, m := range out {
		if m.State != queue.Waiting || m.To != to.Self {
			continue
		}
		if err := to.q.Accept(t.Context(), from.Self, queue.Message{ID: m.ID, To: m.To, Kind: m.Kind, At: m.CreatedAt, Body: m.Body}); err != nil {
			t.Fatalf("%s: %v", m.Kind, err)
		}
		tx, _ := from.DB.Begin()
		if err := queue.MarkDelivered(t.Context(), tx, m.To, []string{m.ID}, time.Now()); err != nil {
			t.Fatal(err)
		}
		tx.Commit()
		n++
	}
	return n
}

var ask = AskIn{Patient: "P1", To: "B", Reason: "Invented: needs an intensive care bed", Condition: "Invented: stable, conscious",
	Needs: "Invented: oxygen", Urgency: "very_urgent"}

func must(t *testing.T) func(Transfer, error) Transfer {
	return func(v Transfer, err error) Transfer {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// The request shows reason, state, needs and urgency, and names no one.
func TestTheRequestTellsWhyButNotWho(t *testing.T) {
	a, b := pair(t)
	out := must(t)(a.Ask(t.Context(), "doctor-1", ask))
	if out.State != Asked {
		t.Fatalf("state %s", out.State)
	}
	if deliver(t, a, b) != 1 {
		t.Fatal("the request did not travel")
	}
	in := must(t)(b.Get(t.Context(), "in", out.ID))
	r := in.Request
	if r.Reason != ask.Reason || r.Condition != ask.Condition || r.Needs != ask.Needs || r.Urgency != ask.Urgency || r.Sex != "F" || r.Age == 0 {
		t.Fatalf("request %+v", r)
	}
	raw, _ := queue.Outbox(t.Context(), a.DB, 10)
	if strings.Contains(string(raw[0].Body), "Invented Patient") {
		t.Fatal("the request carries the patient's name")
	}
	if in.FileID != "" {
		t.Fatal("the receiver knows the file before the confirmation")
	}
}

// Done when: confirming gives the receiving hospital access to the file.
func TestConfirmingGivesTheReceiverAccess(t *testing.T) {
	a, b := pair(t)
	out := must(t)(a.Ask(t.Context(), "doctor-1", ask))
	deliver(t, a, b)
	if _, err := a.Confirm(t.Context(), "director-1", out.ID); !errors.Is(err, ErrState) {
		t.Fatalf("confirmed before any agreement: %v", err)
	}
	must(t)(b.Answer(t.Context(), "doctor-b", out.ID, true, ""))
	deliver(t, b, a)
	if got := must(t)(a.Get(t.Context(), "out", out.ID)); got.State != Agreed || got.Agreement.How != "screen" {
		t.Fatalf("after the answer: %+v", got)
	}
	if _, err := b.Files.Read(t.Context(), "f-1"); !errors.Is(err, shared.ErrNoAccess) {
		t.Fatal("B reads the file before the confirmation")
	}
	must(t)(a.Confirm(t.Context(), "director-1", out.ID))
	deliver(t, a, b)
	if _, err := b.Files.Read(t.Context(), "f-1"); err != nil {
		t.Fatalf("B cannot read the file after the confirmation: %v", err)
	}
	if got := must(t)(b.Get(t.Context(), "in", out.ID)); got.State != Confirmed || got.FileID != "f-1" {
		t.Fatalf("B sees %+v", got)
	}
	if !slices.Contains(a.Files.(fileView).written, "transfer") {
		t.Fatal("the transfer is not in the shared file")
	}
}

// Done when: network down, the phone agreement is recorded with who, when
// and number.
func TestNetworkDownThePhoneAgreementIsRecorded(t *testing.T) {
	a, _ := pair(t)
	out := must(t)(a.Ask(t.Context(), "doctor-1", ask)) // never delivered: B is cut off
	call := time.Now().Add(-5 * time.Minute).UTC().Truncate(time.Second)
	got := must(t)(a.Phone(t.Context(), "doctor-1", out.ID, PhoneIn{Who: "Invented doctor, emergency B", Number: "+213 21 00 00 00", At: call.Format(time.RFC3339)}))
	if got.State != Agreed || got.Agreement.How != "phone" || got.Agreement.Who == "" || got.Agreement.Number != "+213 21 00 00 00" || got.Agreement.At != call.Format(time.RFC3339) {
		t.Fatalf("%+v", got.Agreement)
	}
	for _, bad := range []PhoneIn{{Who: "", Number: "0550"}, {Who: "x", Number: "call me"}, {Who: "x", Number: "021000000", At: time.Now().Add(time.Hour).Format(time.RFC3339)}} {
		b := must(t)(a.Ask(t.Context(), "doctor-1", ask))
		if _, err := a.Phone(t.Context(), "doctor-1", b.ID, bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%+v accepted: %v", bad, err)
		}
	}
	must(t)(a.Confirm(t.Context(), "director-1", out.ID)) // and the director may confirm
}

// Without agreement, only in a life-threatening emergency, with its reason.
func TestNoAgreementOnlyForALifeThreateningEmergency(t *testing.T) {
	a, _ := pair(t)
	out := must(t)(a.Ask(t.Context(), "doctor-1", ask))
	if _, err := a.Phone(t.Context(), "doctor-1", out.ID, PhoneIn{Emergency: "Invented: no answer"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("went on without agreement for a very urgent case: %v", err)
	}
	life := ask
	life.Urgency = "life_threatening"
	out = must(t)(a.Ask(t.Context(), "doctor-1", life))
	got := must(t)(a.Phone(t.Context(), "doctor-1", out.ID, PhoneIn{Emergency: "Invented: haemorrhage, no line answers"}))
	if got.State != Agreed || got.Agreement.How != "none" || got.Agreement.Note == "" {
		t.Fatalf("%+v", got.Agreement)
	}
}

// M4-03: the patient arrives, her identity matches, a stay opens with her
// identity from the file, and A sees "arrived".
func TestArrivalAdmitsHerWithHerInformation(t *testing.T) {
	a, b := pair(t)
	out := must(t)(a.Ask(t.Context(), "doctor-1", ask))
	deliver(t, a, b)
	must(t)(b.Answer(t.Context(), "doctor-b", out.ID, true, "Invented: bed 4 ready"))
	deliver(t, b, a)
	if _, err := b.Arrive(t.Context(), "nurse-b", out.ID, ArriveIn{Matches: true, Department: "maternity"}); !errors.Is(err, ErrState) {
		t.Fatalf("admitted before the confirmation: %v", err)
	}
	must(t)(a.Confirm(t.Context(), "director-1", out.ID))
	deliver(t, a, b)
	got := must(t)(b.Arrive(t.Context(), "nurse-b", out.ID, ArriveIn{Matches: true, Department: "maternity", State: "Invented: stable"}))
	p := b.records.patients[got.Patient]
	if got.State != Arrived || p.NameFR != "Invented Patient" || !p.Confirmed || len(b.records.stays) != 1 {
		t.Fatalf("transfer %+v, patient %+v, stays %v", got, p, b.records.stays)
	}
	deliver(t, b, a)
	if got := must(t)(a.Get(t.Context(), "out", out.ID)); got.State != Arrived {
		t.Fatalf("A sees %s", got.State)
	}
}

// Edge case: the identity does not match. A provisional patient opens, and
// the transfer stays "to check" on both sides.
func TestAWrongIdentityStaysToCheck(t *testing.T) {
	a, b := pair(t)
	out := must(t)(a.Ask(t.Context(), "doctor-1", ask))
	deliver(t, a, b)
	must(t)(b.Answer(t.Context(), "doctor-b", out.ID, true, ""))
	deliver(t, b, a)
	must(t)(a.Confirm(t.Context(), "director-1", out.ID))
	deliver(t, a, b)
	got := must(t)(b.Arrive(t.Context(), "nurse-b", out.ID, ArriveIn{Matches: false, Department: "maternity"}))
	if got.State != ToCheck || b.records.patients[got.Patient].Confirmed || b.records.patients[got.Patient].NameFR != "" {
		t.Fatalf("%+v %+v", got, b.records.patients[got.Patient])
	}
	deliver(t, b, a)
	if got := must(t)(a.Get(t.Context(), "out", out.ID)); got.State != ToCheck {
		t.Fatalf("A sees %s", got.State)
	}
}

// Security: a hospital cannot answer, confirm or close a transfer that is
// another hospital's. C sends messages about A's transfer to B: nothing
// changes.
func TestAnotherHospitalCannotTouchATransfer(t *testing.T) {
	a, b := pair(t)
	out := must(t)(a.Ask(t.Context(), "doctor-1", ask))
	deliver(t, a, b)
	for _, m := range []struct {
		to   side
		kind string
		body string
	}{
		{a, KindAnswer, fmt.Sprintf(`{"id":%q,"agreed":true,"agreement":{"how":"screen","at":"2026-01-01T00:00:00Z"}}`, out.ID)},
		{b, KindConfirmed, fmt.Sprintf(`{"id":%q,"file_id":"f-1"}`, out.ID)},
		{a, KindArrived, fmt.Sprintf(`{"id":%q,"matched":true}`, out.ID)},
	} {
		if err := m.to.q.Accept(t.Context(), "C", queue.Message{ID: newID(), To: m.to.Self, Kind: m.kind, Body: []byte(m.body)}); err != nil {
			t.Fatalf("%s: %v", m.kind, err)
		}
	}
	if got := must(t)(a.Get(t.Context(), "out", out.ID)); got.State != Asked || len(got.Steps) != 1 {
		t.Fatalf("C changed A's transfer: %+v", got)
	}
	if got := must(t)(b.Get(t.Context(), "in", out.ID)); got.State != Asked || got.FileID != "" {
		t.Fatalf("C changed B's transfer: %+v", got)
	}
}

// Security: a malformed message is refused, and stores nothing.
func TestAMalformedRequestIsRefused(t *testing.T) {
	_, b := pair(t)
	for _, body := range []string{
		`{"id":"not-an-id","request":{"reason":"x","condition":"y","urgency":"urgent"}}`,
		`{"id":"T01HZZZZZZZZZZZZZZZZZZZZZZ","request":{"reason":"x","urgency":"whenever"}}`,
		`{"id":"T01HZZZZZZZZZZZZZZZZZZZZZZ","request":{"reason":"x","urgency":"urgent","age":-1}}`,
		`{"id":"T01HZZZZZZZZZZZZZZZZZZZZZZ","request":{"reason":"x","urgency":"urgent"},"extra":1}`,
		`{"id":"T01HZZZZZZZZZZZZZZZZZZZZZZ"}`,
	} {
		if err := b.q.Accept(t.Context(), "A", queue.Message{ID: newID(), To: "B", Kind: KindRequest, Body: []byte(body)}); err == nil {
			t.Fatalf("accepted %s", body)
		}
	}
	if l, _ := b.List(t.Context(), ""); len(l) != 0 {
		t.Fatalf("stored %v", l)
	}
}

// Receiving the same message twice changes nothing.
func TestTheSameMessageTwiceChangesNothing(t *testing.T) {
	a, b := pair(t)
	out := must(t)(a.Ask(t.Context(), "doctor-1", ask))
	msgs, _ := queue.Outbox(t.Context(), a.DB, 10)
	m := queue.Message{ID: msgs[0].ID, To: "B", Kind: msgs[0].Kind, Body: msgs[0].Body}
	for range 2 {
		if err := b.q.Accept(t.Context(), "A", m); err != nil {
			t.Fatal(err)
		}
	}
	if l, _ := b.List(t.Context(), ""); len(l) != 1 || len(l[0].Steps) != 1 || l[0].ID != out.ID {
		t.Fatalf("%+v", l)
	}
}

// The request goes only to a hospital of the signed list.
func TestOnlyToAListedHospital(t *testing.T) {
	a, _ := pair(t)
	for _, to := range []string{"A", "Z", ""} {
		in := ask
		in.To = to
		if _, err := a.Ask(t.Context(), "doctor-1", in); !errors.Is(err, ErrInvalid) {
			t.Fatalf("to %q: %v", to, err)
		}
	}
}

// On a machine without admission (A's gateway), arrival says so and changes
// nothing.
func TestArrivalWhereAdmissionDoesNotRun(t *testing.T) {
	a, b := pair(t)
	b.records.here = false
	out := must(t)(a.Ask(t.Context(), "doctor-1", ask))
	deliver(t, a, b)
	must(t)(b.Answer(t.Context(), "doctor-b", out.ID, true, ""))
	deliver(t, b, a)
	must(t)(a.Confirm(t.Context(), "director-1", out.ID))
	deliver(t, a, b)
	if _, err := b.Arrive(t.Context(), "nurse-b", out.ID, ArriveIn{Matches: true, Department: "maternity"}); !errors.Is(err, hospital.ErrNotHere) {
		t.Fatal(err)
	}
	if got := must(t)(b.Get(t.Context(), "in", out.ID)); got.State != Confirmed {
		t.Fatalf("%s", got.State)
	}
}

var idCount int

func newID() string {
	idCount++
	return fmt.Sprintf("01HZZZZZZZZZZZZZZZZZZZZZ%02d", idCount)
}
