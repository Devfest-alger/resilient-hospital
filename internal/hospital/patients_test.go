package hospital

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
	"github.com/Devfest-alger/resilient-hospital/internal/store"
)

// Invented people only.
func age(n int) *int { return &n }

var amina = Identity{NameFR: "Amina Benali", NameAR: "أمينة بن علي", Sex: "F", BirthDate: "1998-03-14", NIN: "109980314000123"}

// tnode is one node of hospital "H", with its own database and feed.
type tnode struct {
	*Service
	db    *sql.DB
	dir   string
	log   *feed.Log
	staff *staff.Service
	trail *audit.Log
	clock *time.Time // zero: the real time
}

func newNode(t *testing.T, cfg *config.Config) *tnode {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	cfg.Data = dir
	if cfg.Hospital == "" {
		cfg.Hospital = "H"
	}
	db, err := store.Open(ctx, filepath.Join(dir, store.File))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	clock := new(time.Time)
	now := func() time.Time {
		if clock.IsZero() {
			return time.Now()
		}
		return *clock
	}
	log, err := feed.OpenLog(ctx, db, cfg.Hospital, cfg.Name(), now)
	if err != nil {
		t.Fatal(err)
	}
	trail, err := audit.Open(filepath.Join(dir, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { trail.Close() })
	st := staff.New(cfg, db, log, trail, nil)
	s := New(cfg, db, log, st, trail, nil)
	s.now = now
	return &tnode{Service: s, db: db, dir: dir, log: log, staff: st, trail: trail, clock: clock}
}

func (n *tnode) count(t *testing.T) int {
	t.Helper()
	var c int
	if err := n.db.QueryRow(`SELECT COUNT(*) FROM patients`).Scan(&c); err != nil {
		t.Fatal(err)
	}
	return c
}

// whole is a hospital on one machine, as B and C are.
func whole(t *testing.T) *tnode {
	return newNode(t, &config.Config{Gateway: true, Departments: config.Departments})
}

func department(t *testing.T, name string) *tnode {
	return newNode(t, &config.Config{Departments: []string{name}})
}

func TestRegisterAndFindByEveryField(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	in := amina
	in.HospitalNumber = "H-2026-0042"
	p, err := n.Register(ctx, "clerk-1", in)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Confirmed || p.ID == "" || p.By != "clerk-1" {
		t.Fatalf("got %+v", p)
	}
	for _, q := range []string{
		"amina", "BENALI", "Amina Benali", // French letters, any case
		"أمينة", "امينه بن علي", // Arabic, with or without hamza and ta marbuta
		"1998-03-14", "109980314000123", "H-2026-0042",
	} {
		got, err := n.Search(ctx, q)
		if err != nil {
			t.Fatalf("%q: %v", q, err)
		}
		if len(got) != 1 || got[0].ID != p.ID {
			t.Errorf("%q found %d", q, len(got))
		}
	}
	if got, _ := n.Search(ctx, "karim"); len(got) != 0 {
		t.Errorf("an unrelated name found %d", len(got))
	}
}

func TestANINAlreadyUsedShowsTheExistingPatient(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	first, err := n.Register(ctx, "clerk-1", amina)
	if err != nil {
		t.Fatal(err)
	}
	again := amina
	again.NameFR = "A. Benali"
	_, err = n.Register(ctx, "clerk-1", again)
	var exists *ExistsError
	if !errors.As(err, &exists) || exists.Patient.ID != first.ID {
		t.Fatalf("got %v", err)
	}
	if got, _ := n.Search(ctx, "benali"); len(got) != 1 {
		t.Fatalf("a second patient was created: %d", len(got))
	}
}

func TestTwoPeopleWithTheSameNameAndBirthDateAreBothShown(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	other := amina
	other.NIN = ""
	for _, in := range []Identity{amina, other} {
		if _, err := n.Register(ctx, "clerk-1", in); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := n.Search(ctx, "Amina Benali"); len(got) != 2 {
		t.Fatalf("got %d, want both", len(got))
	}
}

func TestProvisionalPatientNeedsOnlySexAndApproximateAge(t *testing.T) {
	n := department(t, "maternity")
	p, err := n.Provisional(context.Background(), "midwife-1", Identity{Sex: "F", ApproxAge: age(27)})
	if err != nil {
		t.Fatal(err)
	}
	if p.Confirmed {
		t.Error("a provisional patient is marked as confirmed")
	}
	if want := time.Now().Year() - 27; p.BirthYear != want {
		t.Errorf("birth year %d, want %d", p.BirthYear, want)
	}
	if _, err := n.Provisional(context.Background(), "midwife-1", Identity{ApproxAge: age(27)}); !errors.Is(err, ErrInvalid) {
		t.Errorf("without sex: %v", err)
	}
	if _, err := n.Provisional(context.Background(), "midwife-1", Identity{Sex: "F"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("without age: %v", err)
	}
}

func TestInvalidIdentitiesAreRefused(t *testing.T) {
	n := whole(t)
	for name, in := range map[string]Identity{
		"no name":            {Sex: "F", BirthDate: "1998-03-14"},
		"no birth":           {NameFR: "X", Sex: "F"},
		"unknown sex":        {NameFR: "X", Sex: "Q", BirthDate: "1998-03-14"},
		"birth in future":    {NameFR: "X", Sex: "F", BirthDate: "2999-01-01"},
		"bad date":           {NameFR: "X", Sex: "F", BirthDate: "14/03/1998"},
		"letters in the NIN": {NameFR: "X", Sex: "F", BirthDate: "1998-03-14", NIN: "10998A"},
		"control character":  {NameFR: "X\x00", Sex: "F", BirthDate: "1998-03-14"},
		"age and date":       {NameFR: "X", Sex: "F", BirthDate: "1998-03-14", ApproxAge: age(27)},
		"age of 200":         {NameFR: "X", Sex: "F", ApproxAge: age(200)},
	} {
		if _, err := n.Register(context.Background(), "clerk-1", in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestConfirmRemovesTheMarkAndRefusesAUsedNIN(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	known, err := n.Register(ctx, "clerk-1", amina)
	if err != nil {
		t.Fatal(err)
	}
	p, err := n.Provisional(ctx, "midwife-1", Identity{Sex: "F", ApproxAge: age(30)})
	if err != nil {
		t.Fatal(err)
	}
	var exists *ExistsError
	if _, err := n.Confirm(ctx, "clerk-1", p.ID, amina); !errors.As(err, &exists) || exists.Patient.ID != known.ID {
		t.Fatalf("a used NIN: %v", err)
	}
	other := Identity{NameFR: "Leila Haddad", Sex: "F", BirthDate: "1995-07-01"}
	got, err := n.Confirm(ctx, "clerk-1", p.ID, other)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Confirmed || got.NameFR != "Leila Haddad" || got.ID != p.ID {
		t.Fatalf("got %+v", got)
	}
	if _, err := n.Confirm(ctx, "clerk-1", "nobody", other); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown patient: %v", err)
	}
}

func TestLinkShowsBothRecordsAndCanBeUndone(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	a, _ := n.Register(ctx, "clerk-1", amina)
	b, _ := n.Provisional(ctx, "midwife-1", Identity{Sex: "F", ApproxAge: age(28)})
	if err := n.Link(ctx, "clerk-1", a.ID, b.ID, true); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{a.ID, b.ID} {
		d, err := n.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if len(d.Linked) != 1 {
			t.Fatalf("%s: linked %d", id, len(d.Linked))
		}
	}
	if err := n.Link(ctx, "clerk-1", a.ID, b.ID, false); err != nil {
		t.Fatal(err)
	}
	if d, _ := n.Get(ctx, a.ID); len(d.Linked) != 0 {
		t.Fatal("the link was not undone")
	}
	if err := n.Link(ctx, "clerk-1", a.ID, a.ID, true); !errors.Is(err, ErrInvalid) {
		t.Errorf("linked to itself: %v", err)
	}
	if err := n.Link(ctx, "clerk-1", a.ID, "nobody", true); !errors.Is(err, ErrNotFound) {
		t.Errorf("linked to nobody: %v", err)
	}
}

// Events from one node, applied on another as the feed would.
func copyEvents(t *testing.T, from, to *tnode) {
	t.Helper()
	ctx := context.Background()
	events, err := from.log.Events(ctx, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		tx, err := to.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := to.Apply(ctx, tx, e); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOnlyAdmissionAndMaternityWritePatients(t *testing.T) {
	ctx := context.Background()
	admission, maternity, pharmacy := department(t, "admission"), department(t, "maternity"), department(t, "pharmacy")
	if _, err := admission.Register(ctx, "clerk-1", amina); err != nil {
		t.Fatal(err)
	}
	if _, err := maternity.Provisional(ctx, "midwife-1", Identity{Sex: "F", ApproxAge: age(30)}); err != nil {
		t.Fatal(err)
	}
	// A pharmacy that writes patient events anyway is ignored by everyone,
	// in its own name or claiming to be admission. So is maternity claiming
	// a full registration.
	forge := func(n *tnode, subject, claim string) {
		t.Helper()
		if _, err := n.log.Write(ctx, feed.Draft{Type: "patient.registered", By: "x", To: config.Departments, Subject: subject,
			Data: json.RawMessage(`{"name_fr":"Fake","sex":"F","birth_date":"1990-01-01","approx_birth_year":1990,"department":"` + claim + `"}`)}); err != nil {
			t.Fatal(err)
		}
	}
	forge(pharmacy, "P-FAKE1", "pharmacy")
	forge(pharmacy, "P-FAKE2", "admission")
	forge(maternity, "P-FAKE3", "maternity")
	forge(maternity, "P-FAKE4", "admission")
	surgery := department(t, "surgery")
	for _, from := range []*tnode{admission, maternity, pharmacy} {
		copyEvents(t, from, surgery)
	}
	all, err := surgery.Search(ctx, "1990-01-01")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 0 {
		t.Fatalf("accepted %d forged patients", len(all))
	}
	if got, _ := surgery.Search(ctx, "benali"); len(got) != 1 {
		t.Fatalf("admission's patient did not arrive: %d", len(got))
	}
	if got := surgery.count(t); got != 2 {
		t.Fatalf("surgery knows %d patients, want 2", got)
	}
	// The forged events were refused for who wrote them: from admission,
	// the same one is accepted.
	if _, err := admission.log.Write(ctx, feed.Draft{Type: "patient.registered", By: "x", To: config.Departments, Subject: "P-REAL",
		Data: json.RawMessage(`{"name_fr":"Fake","sex":"F","birth_date":"1990-01-01","approx_birth_year":1990,"department":"admission"}`)}); err != nil {
		t.Fatal(err)
	}
	copyEvents(t, admission, surgery)
	if got, _ := surgery.Search(ctx, "1990-01-01"); len(got) != 1 || got[0].ID != "P-REAL" {
		t.Fatalf("the control event was not accepted: %+v", got)
	}
}

func TestConfirmArrivingBeforeTheProvisionalIsKept(t *testing.T) {
	ctx := context.Background()
	admission, maternity, pharmacy := department(t, "admission"), department(t, "maternity"), department(t, "pharmacy")
	p, err := maternity.Provisional(ctx, "midwife-1", Identity{Sex: "F", ApproxAge: age(30)})
	if err != nil {
		t.Fatal(err)
	}
	copyEvents(t, maternity, admission)
	if _, err := admission.Confirm(ctx, "clerk-1", p.ID, amina); err != nil {
		t.Fatal(err)
	}
	copyEvents(t, admission, pharmacy) // the confirmation first
	copyEvents(t, maternity, pharmacy) // then the old provisional
	d, err := pharmacy.Get(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !d.Confirmed || d.NameFR != amina.NameFR {
		t.Fatalf("the late provisional undid the confirmation: %+v", d.Patient)
	}
	copyEvents(t, admission, pharmacy) // the same page twice changes nothing
	if pharmacy.count(t) != 1 {
		t.Fatal("repeated events made a second patient")
	}
}

func TestPossibleDuplicatesAreShownAndNeverMerged(t *testing.T) {
	ctx := context.Background()
	admission, maternity := department(t, "admission"), department(t, "maternity")
	// During an outage, each side opens the same woman.
	a, _ := admission.Register(ctx, "clerk-1", amina)
	m, _ := maternity.Provisional(ctx, "midwife-1", Identity{NameFR: "amina benali", Sex: "F", ApproxAge: age(28)})
	copyEvents(t, admission, maternity)
	copyEvents(t, maternity, admission)
	for _, n := range []*tnode{admission, maternity} {
		d, err := n.Get(ctx, m.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(d.Duplicates) != 1 || d.Duplicates[0].ID != a.ID {
			t.Fatalf("possible duplicates: %+v", d.Duplicates)
		}
		if len(d.Linked) != 0 || n.count(t) != 2 {
			t.Fatal("something merged by itself")
		}
		found, _ := n.Search(ctx, "benali")
		for _, p := range found {
			if !p.PossibleDuplicate {
				t.Errorf("%s is not marked in the search", p.ID)
			}
		}
	}
	// Once linked, they are no longer a question.
	if err := admission.Link(ctx, "clerk-1", a.ID, m.ID, true); err != nil {
		t.Fatal(err)
	}
	if d, _ := admission.Get(ctx, m.ID); len(d.Duplicates) != 0 {
		t.Fatal("linked records are still shown as possible duplicates")
	}
	// Different sex or a distant age is someone else.
	other := Identity{NameFR: "Amina Benali", Sex: "F", BirthDate: "1960-01-01"}
	o, _ := admission.Register(ctx, "clerk-1", other)
	if d, _ := admission.Get(ctx, o.ID); len(d.Duplicates) != 0 {
		t.Fatalf("a woman 38 years older is a possible duplicate: %+v", d.Duplicates)
	}
}

// --- through HTTP, with real accounts and sessions ---

type client struct {
	t      *testing.T
	h      http.Handler
	cookie *http.Cookie
}

// signIn makes an account on a whole hospital and signs it in.
func signIn(t *testing.T, n *tnode, id string, roles ...staff.RoleIn) *client {
	t.Helper()
	ctx := context.Background()
	if err := n.staff.First(ctx, "admin-001", "Invented Admin", "admin invented 1"); err != nil && !errors.Is(err, staff.ErrHasAdmin) {
		t.Fatal(err)
	}
	if err := n.staff.Save(ctx, "admin-001", staff.Account{ID: id, Name: "Invented " + id, Roles: roles}, "password invented 1", false); err != nil {
		t.Fatal(err)
	}
	token, _, err := n.staff.SignIn(ctx, id, "password invented 1")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	n.staff.Routes(mux)
	n.Routes(mux)
	return &client{t, mux, &http.Cookie{Name: "session-H-gateway", Value: token}}
}

func (c *client) do(method, path, body string) (int, string) {
	c.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if c.cookie != nil {
		r.AddCookie(c.cookie)
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	out, _ := io.ReadAll(w.Body)
	return w.Code, string(out)
}

func TestHTTPRegisterSearchAndRefusals(t *testing.T) {
	n := whole(t)
	clerk := signIn(t, n, "clerk-1", staff.RoleIn{Role: "admission_clerk", Department: "admission"})
	midwife := signIn(t, n, "midwife-1", staff.RoleIn{Role: "nurse", Department: "maternity"})
	pharmacist := signIn(t, n, "pharma-1", staff.RoleIn{Role: "pharmacist", Department: "pharmacy"})
	nobody := &client{t, clerk.h, nil}

	code, body := clerk.do("POST", "/api/patients", `{"name_fr":"Amina Benali","sex":"F","birth_date":"1998-03-14","nin":"109980314000123"}`)
	if code != 200 || !strings.Contains(body, `"identity_confirmed":true`) {
		t.Fatalf("clerk registers: %d %s", code, body)
	}
	if code, body = clerk.do("POST", "/api/patients", `{"name_fr":"Other","sex":"F","birth_date":"1990-01-01","nin":"109980314000123"}`); code != 409 || !strings.Contains(body, "Amina Benali") {
		t.Fatalf("used NIN: %d %s", code, body)
	}
	if code, body = midwife.do("POST", "/api/patients", `{"provisional":true,"sex":"F","approx_age":27}`); code != 200 || !strings.Contains(body, `"identity_confirmed":false`) ||
		!strings.Contains(body, `"registered_in":"maternity"`) {
		t.Fatalf("midwife opens a provisional patient: %d %s", code, body)
	}
	if code, _ = midwife.do("POST", "/api/patients", `{"name_fr":"X","sex":"F","birth_date":"1990-01-01"}`); code != 403 {
		t.Errorf("midwife registers a full identity: %d", code)
	}
	if code, _ = pharmacist.do("POST", "/api/patients", `{"provisional":true,"sex":"F","approx_age":27}`); code != 403 {
		t.Errorf("pharmacist opens a patient: %d", code)
	}
	if code, body = pharmacist.do("GET", "/api/patients?q=benali", ""); code != 200 || !strings.Contains(body, "Amina Benali") {
		t.Errorf("pharmacist searches: %d %s", code, body)
	}
	if code, _ = nobody.do("GET", "/api/patients?q=benali", ""); code != 401 {
		t.Errorf("signed out: %d", code)
	}
	if code, _ = clerk.do("GET", "/api/patients?q=", ""); code != 400 {
		t.Errorf("empty search: %d", code)
	}
	if code, _ = clerk.do("POST", "/api/patients", `{"name_fr":"X","sex":"F","birth_date":"1990-01-01","admin":true}`); code != 400 {
		t.Errorf("unknown field: %d", code)
	}
	if code, _ = clerk.do("GET", "/api/patients/nobody", ""); code != 404 {
		t.Errorf("unknown patient: %d", code)
	}
	trail, err := sql.Open("sqlite", filepath.Join(n.dir, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer trail.Close()
	var denied int
	if err := trail.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE who = 'pharma-1' AND decision = ? AND action = ?`,
		audit.Denied, string(staff.OpenProvisional)).Scan(&denied); err != nil {
		t.Fatal(err)
	}
	if denied == 0 {
		t.Error("the pharmacist's refusal was not recorded")
	}
}
