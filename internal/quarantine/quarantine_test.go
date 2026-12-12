package quarantine

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

var ctx = context.Background()

// Invented patients only.
type fakePatients struct{ byID map[string]Patient }

func (f *fakePatients) FindByNIN(_ context.Context, nin string) (Patient, bool, error) {
	for _, p := range f.byID {
		if p.NIN == nin {
			return p, true, nil
		}
	}
	return Patient{}, false, nil
}
func (f *fakePatients) Get(_ context.Context, id string) (Patient, bool, error) {
	p, ok := f.byID[id]
	return p, ok, nil
}
func (f *fakePatients) Create(_ context.Context, i Identity) (Patient, error) {
	p := Patient{ID: fmt.Sprintf("local-%d", len(f.byID)+1), Identity: i}
	f.byID[p.ID] = p
	return p, nil
}

type fakeOrders map[string]bool

func (f fakeOrders) IsOpen(_ context.Context, patient, order string) (bool, error) {
	return f[patient+"/"+order], nil
}

type fakeAudit struct {
	lines []string
	fail  bool
}

func (a *fakeAudit) Record(_ context.Context, who, role, patient, action, decision, reason string) error {
	if a.fail {
		return errors.New("audit down")
	}
	a.lines = append(a.lines, who+"|"+role+"|"+patient+"|"+action+"|"+decision)
	return nil
}

var amina = Identity{NIN: "000000000000000001", Name: "Amina Test", BirthDate: "1990-04-02", Sex: "F"}

type env struct {
	s      *Store
	p      *fakePatients
	orders fakeOrders
	a      *fakeAudit
}

func setup(t *testing.T) env {
	t.Helper()
	e := env{p: &fakePatients{byID: map[string]Patient{"p1": {ID: "p1", Identity: amina}}}, orders: fakeOrders{"p1/order-1": true}, a: &fakeAudit{}}
	s, err := Open(filepath.Join(t.TempDir(), "q.db"), e.p, e.orders, e.a)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	s.Now = func() time.Time { return time.Unix(1_800_000_000, 0) }
	e.s = s
	return e
}

func referral(id string, who Identity) Incoming {
	return Incoming{From: "B", EntryID: id, Type: "transfer", Claimed: who, Payload: []byte("synthetic")}
}

func TestWrongNationalNumberStaysHeldAndChangesNoFile(t *testing.T) {
	e := setup(t)
	wrong := amina
	wrong.NIN = "000000000000000011" // one digit off
	if err := e.s.Hold(ctx, referral("r1", wrong)); err != nil {
		t.Fatal(err)
	}
	c, err := e.s.Compare(ctx, "B", "r1")
	if err != nil || c.Local != nil {
		t.Fatalf("a wrong number must find nobody: %+v %v", c, err)
	}
	// Linking it to Amina's file is the mistake a tired person could make.
	err = e.s.Decide(ctx, "B", "r1", Decision{Action: Link, PatientID: "p1", By: "staff-1", Role: "clerk"})
	if !errors.Is(err, ErrMismatch) {
		t.Fatalf("linking despite a different national number: %v", err)
	}
	if got, _ := e.s.FileEntries(ctx, "p1"); len(got) != 0 {
		t.Fatalf("file changed: %v", got)
	}
	if pend, _ := e.s.Pending(ctx); len(pend) != 1 {
		t.Fatalf("record left the waiting area: %v", pend)
	}
	if len(e.p.byID) != 1 {
		t.Error("a patient was created")
	}
}

func TestNothingHeldAppearsInTheFile(t *testing.T) {
	e := setup(t)
	if err := e.s.Hold(ctx, referral("r1", amina)); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.s.FileEntries(ctx, "p1"); len(got) != 0 {
		t.Fatalf("held record in the file: %v", got)
	}
	if got, _ := e.s.FileEntries(ctx, ""); len(got) != 0 {
		t.Fatal("empty patient ID matched records")
	}
}

func TestLinkRecordsDecisionAndAuthor(t *testing.T) {
	e := setup(t)
	e.s.Hold(ctx, referral("r1", amina))
	c, _ := e.s.Compare(ctx, "B", "r1")
	if c.Local == nil || len(c.Differences) != 0 {
		t.Fatalf("expected a clean match: %+v", c)
	}
	if err := e.s.Decide(ctx, "B", "r1", Decision{Action: Link, PatientID: "p1", By: "staff-1", Role: "clerk", Note: "checked ID card"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.s.FileEntries(ctx, "p1"); len(got) != 1 {
		t.Fatalf("accepted record missing: %v", got)
	}
	by, role, status, _ := e.s.Decided(ctx, "B", "r1")
	if by != "staff-1" || role != "clerk" || status != "accepted" {
		t.Fatal(by, role, status)
	}
	if len(e.a.lines) != 1 || e.a.lines[0] != "staff-1|clerk|p1|quarantine_link|allowed" {
		t.Fatalf("audit: %v", e.a.lines)
	}
	if err := e.s.Decide(ctx, "B", "r1", Decision{Action: Refuse, By: "staff-2", Role: "clerk"}); !errors.Is(err, ErrAlreadyDecided) {
		t.Fatalf("second decision: %v", err)
	}
}

func TestBirthDateOrSexDifferenceNeedsAConfirmation(t *testing.T) {
	e := setup(t)
	other := amina
	other.BirthDate = "1991-04-02"
	e.s.Hold(ctx, referral("r1", other))
	c, _ := e.s.Compare(ctx, "B", "r1")
	if !slices.Equal(c.Differences, []string{"birth_date"}) {
		t.Fatalf("differences: %v", c.Differences)
	}
	d := Decision{Action: Link, PatientID: "p1", By: "staff-1", Role: "clerk"}
	if err := e.s.Decide(ctx, "B", "r1", d); !errors.Is(err, ErrMismatch) {
		t.Fatalf("different birth date linked: %v", err)
	}
	d.AcceptDiff = true
	if err := e.s.Decide(ctx, "B", "r1", d); err != nil {
		t.Fatalf("a person who checked must be able to link: %v", err)
	}
}

func TestCreateRefusedWhenNumberExists(t *testing.T) {
	e := setup(t)
	e.s.Hold(ctx, referral("r1", amina))
	if err := e.s.Decide(ctx, "B", "r1", Decision{Action: Create, By: "staff-1", Role: "clerk"}); !errors.Is(err, ErrMismatch) {
		t.Fatalf("duplicate patient created: %v", err)
	}
	fresh := Identity{NIN: "000000000000000002", Name: "Karim Test", BirthDate: "1985-01-01", Sex: "M"}
	e.s.Hold(ctx, referral("r2", fresh))
	if err := e.s.Decide(ctx, "B", "r2", Decision{Action: Create, By: "staff-1", Role: "clerk"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.s.FileEntries(ctx, "local-2"); len(got) != 1 {
		t.Fatalf("new patient's file: %v", got)
	}
}

func TestRefuseKeepsItOutOfEveryFile(t *testing.T) {
	e := setup(t)
	e.s.Hold(ctx, referral("r1", amina))
	if err := e.s.Decide(ctx, "B", "r1", Decision{Action: Refuse, By: "staff-1", Role: "clerk", Note: "not our patient"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.s.FileEntries(ctx, "p1"); len(got) != 0 {
		t.Fatal("refused record in the file")
	}
	if pend, _ := e.s.Pending(ctx); len(pend) != 0 {
		t.Fatal("refused record still pending")
	}
}

func TestLabResultMustMatchAnOpenOrder(t *testing.T) {
	e := setup(t)
	lab := Incoming{From: "L", EntryID: "l1", Type: "lab", Claimed: amina, OrderID: "order-9", Payload: []byte("synthetic")}
	e.s.Hold(ctx, lab)
	d := Decision{Action: Link, PatientID: "p1", By: "staff-1", Role: "nurse"}
	if err := e.s.Decide(ctx, "L", "l1", d); !errors.Is(err, ErrNoOpenOrder) {
		t.Fatalf("result without an open order: %v", err)
	}
	if got, _ := e.s.FileEntries(ctx, "p1"); len(got) != 0 {
		t.Fatal("unmatched result in the file")
	}
	lab2 := lab
	lab2.EntryID, lab2.OrderID = "l2", "order-1"
	e.s.Hold(ctx, lab2)
	if err := e.s.Decide(ctx, "L", "l2", d); err != nil {
		t.Fatal(err)
	}
	noOrder := lab
	noOrder.EntryID, noOrder.OrderID = "l3", ""
	e.s.Hold(ctx, noOrder)
	if err := e.s.Decide(ctx, "L", "l3", d); !errors.Is(err, ErrNoOpenOrder) {
		t.Fatalf("result naming no order: %v", err)
	}
}

func TestDecisionFailsClosedWhenAuditFails(t *testing.T) {
	e := setup(t)
	e.s.Hold(ctx, referral("r1", amina))
	e.a.fail = true
	err := e.s.Decide(ctx, "B", "r1", Decision{Action: Link, PatientID: "p1", By: "staff-1", Role: "clerk"})
	if !errors.Is(err, ErrRecorderFailed) {
		t.Fatal(err)
	}
	if got, _ := e.s.FileEntries(ctx, "p1"); len(got) != 0 {
		t.Fatal("an unaudited decision took effect")
	}
}

func TestSameRecordTwiceChangesNothing(t *testing.T) {
	e := setup(t)
	in := referral("r1", amina)
	for range 3 {
		if err := e.s.Hold(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	if pend, _ := e.s.Pending(ctx); len(pend) != 1 {
		t.Fatalf("%d copies waiting", len(pend))
	}
	changed := in
	changed.Claimed.NIN = "000000000000000099"
	if err := e.s.Hold(ctx, changed); err == nil {
		t.Fatal("same ID with another identity was accepted")
	}
	// A decided record does not come back when it is received again.
	e.s.Decide(ctx, "B", "r1", Decision{Action: Refuse, By: "s", Role: "clerk"})
	e.s.Hold(ctx, in)
	if pend, _ := e.s.Pending(ctx); len(pend) != 0 {
		t.Fatal("a refused record returned to the waiting area")
	}
}

func TestBadInput(t *testing.T) {
	e := setup(t)
	if err := e.s.Hold(ctx, Incoming{}); !errors.Is(err, ErrInvalid) {
		t.Error(err)
	}
	e.s.Hold(ctx, referral("r1", amina))
	for name, d := range map[string]Decision{
		"no author":       {Action: Refuse},
		"unknown action":  {Action: "merge", By: "s", Role: "clerk"},
		"unknown patient": {Action: Link, PatientID: "nobody", By: "s", Role: "clerk"},
	} {
		if err := e.s.Decide(ctx, "B", "r1", d); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := e.s.Decide(ctx, "B", "missing", Decision{Action: Refuse, By: "s", Role: "clerk"}); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	if got, _ := e.s.FileEntries(ctx, "p1"); len(got) != 0 {
		t.Error("bad input changed a file")
	}
}

// A staff screen asks one bounded page at a time (issue #51). Out of bounds
// is invalid, and Pending still gives everything.
func TestPendingPageIsBounded(t *testing.T) {
	e := setup(t)
	for _, id := range []string{"r1", "r2", "r3"} {
		if err := e.s.Hold(ctx, referral(id, amina)); err != nil {
			t.Fatal(err)
		}
	}
	for _, b := range [][2]int{{0, 0}, {101, 0}, {-1, 0}, {1, -1}, {1, 10001}} {
		if _, err := e.s.PendingPage(ctx, b[0], b[1]); !errors.Is(err, ErrInvalid) {
			t.Errorf("limit %d offset %d: %v, want invalid", b[0], b[1], err)
		}
	}
	page, err := e.s.PendingPage(ctx, 2, 1)
	if err != nil || len(page) != 2 || page[0].EntryID != "r2" || page[1].EntryID != "r3" {
		t.Fatalf("page: %+v %v", page, err)
	}
	if all, err := e.s.Pending(ctx); err != nil || len(all) != 3 {
		t.Fatalf("pending: %d %v", len(all), err)
	}
}
