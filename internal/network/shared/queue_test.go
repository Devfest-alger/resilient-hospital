package shared

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
	"github.com/Devfest-alger/resilient-hospital/internal/store"
)

func waiting(t *testing.T) func(Result, error) Result {
	return func(r Result, err error) Result {
		t.Helper()
		if err != nil || r.Answer != Waiting || r.Position != 0 {
			t.Fatalf("%+v, %v", r, err)
		}
		return r
	}
}

func agreedCount(t *testing.T, l *ledger) int {
	t.Helper()
	var n int
	if err := l.db.QueryRow(`SELECT COUNT(*) FROM entries`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Done when: 10 waiting entries, and two more drops on return, give exactly
// 10 new entries, in the order they were written.
func TestTenWaitingTwoDrops(t *testing.T) {
	l, h := network(t)
	a := h["A"]
	file := opened(t, a)
	before := agreedCount(t, l)
	l.down.Store(true)
	var ids []string
	for i := range 10 {
		ids = append(ids, waiting(t)(a.Share(t.Context(), file, "doctor-1", "remark", fmt.Sprintf("invented %d", i), nil, nil)).EntryID)
	}
	all := entriesOf(t)(a.Read(t.Context(), file))
	for _, e := range all[len(all)-10:] {
		if e.Label != Waiting || !e.Readable {
			t.Fatalf("while cut off: %+v", e)
		}
	}
	if q, _ := a.Queue(t.Context()); q.Waiting != 10 || q.LastRound == nil || !q.LastRound.Finished.IsZero() {
		t.Fatalf("queue: %+v", q)
	}
	// Back, but the connection drops twice, after the entry was agreed.
	l.down.Store(false)
	l.lose.Store(2)
	for range 5 {
		a.Flush(t.Context())
	}
	if got := agreedCount(t, l) - before; got != 10 {
		t.Fatalf("%d new entries, want exactly 10", got)
	}
	all = entriesOf(t)(a.Read(t.Context(), file))
	var got []string
	for _, e := range all[len(all)-10:] {
		if e.Label != "agreed" {
			t.Errorf("%+v", e)
		}
		got = append(got, e.EntryID)
	}
	if !slices.Equal(got, ids) {
		t.Errorf("order %v, want %v", got, ids)
	}
	q, _ := a.Queue(t.Context())
	if q.Waiting != 0 || q.LastRound.Agreed != 10 || q.LastRound.Finished.IsZero() || q.LastConfirmed == 0 {
		t.Errorf("after: %+v", q)
	}
	// B, which has access to nothing, sees the same 10 headers.
	if _, err := h["B"].Read(t.Context(), file); err == nil {
		t.Error("B has no access")
	}
}

// Done when: waiting entries survive a restart.
func TestWaitingSurvivesARestart(t *testing.T) {
	l, h := network(t)
	path := filepath.Join(t.TempDir(), store.File)
	db, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := New(h["A"].keys, l, h["A"].members, db)
	// Cut off from the start: even opening the file waits.
	l.down.Store(true)
	file, r, err := a.Open(t.Context(), "doctor-1", Patient{NameFR: "Invented Patient"}, "")
	waiting(t)(r, err)
	waiting(t)(a.Share(t.Context(), file, "doctor-1", "summary", "invented", nil, nil))
	db.Close() // the machine stops

	db, err = store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a, _ = New(h["A"].keys, l, h["A"].members, db)
	if q, _ := a.Queue(t.Context()); q.Waiting != 2 {
		t.Fatalf("after the restart: %+v", q)
	}
	l.down.Store(false)
	if err := a.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	all := entriesOf(t)(a.Read(t.Context(), file))
	if len(all) != 2 || all[0].Label != "agreed" || all[1].Label != "agreed" || agreedCount(t, l) != 2 {
		t.Fatalf("%+v", all)
	}
	// The backup holds it too.
	if got := entriesOf(t)(h["C"].Read(t.Context(), file)); len(got) != 2 || !got[1].Readable {
		t.Errorf("C: %+v", got)
	}
}

func allergyNames(list []Allergy) []string {
	var out []string
	for _, a := range list {
		out = append(out, fmt.Sprintf("%s:%s:%v", a.Name, a.Hospital, a.Disputed))
	}
	slices.Sort(out)
	return out
}

// Done when: while disputed, allergies from both versions show; the doctor's
// version becomes current, and both old ones stay readable.
func TestADisputeShowsBothAndADoctorSettlesIt(t *testing.T) {
	l, h := network(t)
	a, b := h["A"], h["B"]
	file := opened(t, a)
	allergic := func(names ...string) any {
		var list []any
		for _, n := range names {
			list = append(list, n)
		}
		return map[string]any{"allergies": list}
	}
	s1 := accepted(t)(a.Share(t.Context(), file, "doctor-1", "summary", "first", allergic("penicillin"), nil))
	accepted(t)(a.Grant(t.Context(), file, "doctor-1", "B"))
	// A is cut off and updates the summary; meanwhile B does too.
	l.down.Store(true)
	sA := waiting(t)(a.Share(t.Context(), file, "doctor-1", "summary", "from A", allergic("aspirin"), []string{s1.EntryID}))
	l.down.Store(false)
	sB := accepted(t)(b.Share(t.Context(), file, "doctor-2", "summary", "from B", allergic("latex"), []string{s1.EntryID}))
	a.Flush(t.Context())

	all := entriesOf(t)(a.Read(t.Context(), file))
	byID := map[string]Entry{}
	for _, e := range all {
		byID[e.EntryID] = e
	}
	if e := byID[sA.EntryID]; e.Label != "to_check" || e.State != "disputed" {
		t.Fatalf("A's version: %+v", e)
	}
	if got, want := allergyNames(Allergies(all)), []string{"aspirin:A:true", "latex:B:false"}; !slices.Equal(got, want) {
		t.Errorf("while disputed: %v, want %v", got, want)
	}
	if _, err := b.Settle(t.Context(), "f-nothing", "doctor-2", "x", nil); err == nil {
		t.Error("settled an unknown file")
	}

	// An ordinary new summary does not end the dispute: only a doctor who
	// settles it does.
	accepted(t)(b.Share(t.Context(), file, "doctor-2", "summary", "later, from B", allergic("latex"), nil))
	if e := entryByID(t, b, file, sA.EntryID); e.State != "disputed" {
		t.Fatalf("a plain summary ended the dispute: %+v", e)
	}

	// The doctor writes the right version.
	settled := accepted(t)(b.Settle(t.Context(), file, "doctor-2", "both checked", allergic("aspirin", "latex")))
	all = entriesOf(t)(b.Read(t.Context(), file))
	byID = map[string]Entry{}
	for _, e := range all {
		byID[e.EntryID] = e
	}
	if e := byID[settled.EntryID]; e.State != "current" || e.Version != 4 {
		t.Errorf("settled: %+v", e)
	}
	for _, id := range []string{sA.EntryID, sB.EntryID} {
		if e := byID[id]; e.State != "replaced" || !e.Readable || e.Text == "" {
			t.Errorf("old version %s: %+v", id, e)
		}
	}
	if got, want := allergyNames(Allergies(all)), []string{"aspirin:B:false", "latex:B:false"}; !slices.Equal(got, want) {
		t.Errorf("after: %v, want %v", got, want)
	}
	if _, err := b.Settle(t.Context(), file, "doctor-2", "again", nil); err == nil {
		t.Error("settled with no dispute")
	}
	_ = rules.Accepted
}

func entryByID(t *testing.T, f *Files, file, id string) Entry {
	t.Helper()
	for _, e := range entriesOf(t)(f.Read(t.Context(), file)) {
		if e.EntryID == id {
			return e
		}
	}
	t.Fatalf("no entry %s", id)
	return Entry{}
}
