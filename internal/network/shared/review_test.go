package shared

import (
	"bytes"
	"errors"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
	"github.com/Devfest-alger/resilient-hospital/internal/network/agree"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
)

// An entry that can never be agreed never blocks the ones behind it (#135).
func TestOneBadEntryDoesNotBlockTheQueue(t *testing.T) {
	l, h := network(t)
	a := h["A"]
	file := opened(t, a)
	big := bytes.Repeat([]byte{1}, agree.MaxEntry+1)
	if _, err := a.queue(t.Context(), "e-big", file, big); !errors.Is(err, ErrInvalid) {
		t.Fatalf("too large, refused before saving: %v", err)
	}
	// One saved before that check existed: refused when sent, and the next goes.
	if _, err := a.db.Exec(`INSERT INTO shared_queue (entry_id, file_id, sealed, queued_at) VALUES ('e-old', ?, ?, 1)`, file, big); err != nil {
		t.Fatal(err)
	}
	l.down.Store(true)
	next := waiting(t)(a.Share(t.Context(), file, "doctor-1", "remark", "behind it", nil, nil))
	l.down.Store(false)
	if err := a.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	q, _ := a.Queue(t.Context())
	if q.Waiting != 0 {
		t.Fatalf("still waiting: %+v", q)
	}
	for _, e := range q.Entries {
		if e.EntryID == "e-old" && (e.Answer != rules.Rejected || e.Reason != rules.TooLarge) {
			t.Errorf("the bad one: %+v", e)
		}
		if e.EntryID == next.EntryID && e.Answer != rules.Accepted {
			t.Errorf("the one behind it: %+v", e)
		}
	}
}

// Agreed, but not yet marked sent: shown once, as agreed (#135).
func TestAnEntryIsNeverShownTwice(t *testing.T) {
	l, h := network(t)
	a := h["A"]
	file := opened(t, a)
	l.down.Store(true)
	r := waiting(t)(a.Share(t.Context(), file, "doctor-1", "remark", "invented", nil, nil))
	var sealed []byte
	a.db.QueryRow(`SELECT sealed FROM shared_queue WHERE entry_id = ?`, r.EntryID).Scan(&sealed)
	l.down.Store(false)
	if _, err := l.Propose(t.Context(), sealed); err != nil { // as if the answer never came back
		t.Fatal(err)
	}
	n := 0
	for _, e := range entriesOf(t)(a.Read(t.Context(), file)) {
		if e.EntryID == r.EntryID {
			n++
			if e.Label != "agreed" {
				t.Errorf("%+v", e)
			}
		}
	}
	if n != 1 {
		t.Errorf("shown %d times", n)
	}
}

// A file whose opening the others refused is known as such, so the patient's
// link to it is dropped (#135). The spec's case: A is removed from the network
// while cut off, and its waiting opening is refused.
func TestARefusedOpeningIsSeen(t *testing.T) {
	l, h := network(t)
	a := h["A"]
	used := opened(t, a)
	l.down.Store(true)
	file, r, err := a.Open(t.Context(), "doctor-1", Patient{NameFR: "Invented"}, "")
	waiting(t)(r, err)
	if a.refusedOpening(t.Context(), file) {
		t.Error("a waiting opening seen as refused")
	}
	l.dir = members{t, []string{"B", "C"}} // the others removed A
	l.down.Store(false)
	a.Flush(t.Context())
	if all, _ := a.entries(t.Context(), members{t, []string{"A", "B", "C"}}, file); len(all) != 1 || all[0].Reason != rules.BadSignature {
		t.Fatalf("%+v", all)
	}
	if !a.refusedOpening(t.Context(), file) {
		t.Error("a refused opening not seen")
	}
	if a.refusedOpening(t.Context(), used) {
		t.Error("an agreed file seen as refused")
	}
}

// Two settles of one dispute could make two summaries current: the second is
// refused while the first waits (#135).
func TestNoSecondSettleWhileOneWaits(t *testing.T) {
	l, h := network(t)
	a, b := h["A"], h["B"]
	file := opened(t, a)
	s1 := accepted(t)(a.Share(t.Context(), file, "doctor-1", "summary", "first", nil, nil))
	accepted(t)(a.Grant(t.Context(), file, "doctor-1", "B"))
	accepted(t)(b.Share(t.Context(), file, "doctor-2", "summary", "from B", nil, []string{s1.EntryID}))
	if r, _ := a.Share(t.Context(), file, "doctor-1", "summary", "from A", nil, []string{s1.EntryID}); r.Answer != rules.Disputed {
		t.Fatalf("%+v", r)
	}
	l.down.Store(true)
	waiting(t)(a.Settle(t.Context(), file, "doctor-1", "settled", nil))
	if _, err := a.Settle(t.Context(), file, "doctor-1", "settled again", nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a second settle: %v", err)
	}
	l.down.Store(false)
	a.Flush(t.Context())
	current := 0
	for _, e := range entriesOf(t)(a.Read(t.Context(), file)) {
		if e.Type == "summary" && e.State == "current" {
			current++
		}
	}
	if current != 1 {
		t.Errorf("%d summaries current", current)
	}
}

// The link of a patient to a file whose opening was refused is dropped: the
// patient has no file again (#135).
func TestTheLinkToARefusedFileIsDropped(t *testing.T) {
	l, h := network(t)
	n, err := node.Open(t.Context(), &config.Config{Hospital: "A", Gateway: true, Departments: config.Departments, Data: t.TempDir()}, nil, node.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { n.Close() })
	a, _ := New(h["A"].keys, l, h["A"].members, n.DB)
	s := &Server{Files: a, DB: n.DB, Staff: n.Staff, Hospital: n.Hospital, Audit: n.Audit}
	p, err := n.Hospital.Register(t.Context(), "doctor-1", hospital.Identity{NameFR: "Invented Patient", Sex: "F", BirthDate: "1998-03-14"})
	if err != nil {
		t.Fatal(err)
	}
	l.down.Store(true)
	file, r, err := a.Open(t.Context(), "doctor-1", Patient{NameFR: "Invented Patient"}, "")
	waiting(t)(r, err)
	n.DB.Exec(`INSERT INTO shared_files (patient, file_id) VALUES (?, ?)`, p.ID, file)
	if got, err := s.fileOf(t.Context(), p.ID, false); err != nil || got != file {
		t.Fatalf("while waiting: %q %v", got, err)
	}
	l.dir = members{t, []string{"B", "C"}}
	l.down.Store(false)
	a.Flush(t.Context())
	if got, err := s.fileOf(t.Context(), p.ID, false); !errors.Is(err, ErrNoFile) {
		t.Fatalf("after the refusal: %q %v", got, err)
	}
}
