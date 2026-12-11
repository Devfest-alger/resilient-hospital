package staff

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/store"
)

// Invented people and passwords only.
const (
	adminPassword = "admin invented 1"
	password      = "nurse invented 1"
)

var ctx = context.Background()

var realMemory = argonMemory

func TestMain(m *testing.M) {
	argonMemory = 64 // quick: these tests are not about the hash's strength
	m.Run()
}

type tnode struct {
	*Service
	path string // of the audit log
	mux  *http.ServeMux
}

func newNode(t *testing.T, name string) *tnode {
	t.Helper()
	cfg := &config.Config{Hospital: "A", Departments: []string{name}}
	if name == config.Gateway {
		cfg.Departments, cfg.Gateway = nil, true
	}
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, store.File))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	log, err := feed.OpenLog(ctx, db, "A", name, nil)
	if err != nil {
		t.Fatal(err)
	}
	trail, err := audit.Open(filepath.Join(dir, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { trail.Close() })
	n := &tnode{New(cfg, db, log, trail, nil), filepath.Join(dir, "audit.db"), http.NewServeMux()}
	n.Routes(n.mux)
	return n
}

// deliver gives n every event of the gateway addressed to it, from the start.
func (n *tnode) deliver(t *testing.T, g *tnode) {
	t.Helper()
	_, name, _, _ := feed.ParseSource(n.log.Source())
	page, err := g.log.Page(ctx, name, 0, 400)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range page.Events {
		n.apply(t, e)
	}
}

func (n *tnode) apply(t *testing.T, e feed.Event) {
	t.Helper()
	tx, err := n.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := n.Apply(ctx, tx, e); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func hospital(t *testing.T) (gateway, maternity, pharmacy *tnode) {
	t.Helper()
	g, m, p := newNode(t, config.Gateway), newNode(t, "maternity"), newNode(t, "pharmacy")
	if err := g.First(ctx, "admin-001", "Invented Admin", adminPassword); err != nil {
		t.Fatal(err)
	}
	g.saveNurse(t, RoleIn{"nurse", "maternity"})
	m.deliver(t, g)
	p.deliver(t, g)
	return g, m, p
}

func (n *tnode) saveNurse(t *testing.T, in ...RoleIn) {
	t.Helper()
	if err := n.Save(ctx, "admin-001", Account{ID: "staff-017", Name: "Invented Nurse", Roles: in}, password, false); err != nil {
		t.Fatal(err)
	}
}

func (n *tnode) signIn(id, pw string) error {
	_, _, err := n.SignIn(ctx, id, pw)
	return err
}

// audited returns the last line of the node's audit log, as JSON-like text.
func (n *tnode) audited(t *testing.T) string {
	t.Helper()
	db, err := sql.Open("sqlite", n.path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var s string
	if err := db.QueryRow(`SELECT who||'|'||role||'|'||action||'|'||decision FROM audit_log ORDER BY seq DESC LIMIT 1`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestNurseSignsInOnMaternityOnly(t *testing.T) {
	_, m, p := hospital(t)
	if err := m.signIn(" Staff-017 ", password); err != nil {
		t.Errorf("maternity: %v", err)
	}
	if got := m.audited(t); got != "staff-017|nurse|sign_in|allowed" {
		t.Errorf("audit = %s", got)
	}
	if err := p.signIn("staff-017", password); err != ErrSignIn {
		t.Errorf("pharmacy: %v", err)
	}
	// The pharmacy does not even hold the password's hash.
	var n int
	if err := p.db.QueryRow(`SELECT COUNT(*) FROM staff`).Scan(&n); err != nil || n != 0 {
		t.Errorf("the pharmacy holds %d accounts, %v", n, err)
	}
}

func TestMovedNurse(t *testing.T) {
	g, m, p := hospital(t)
	token, _, err := m.SignIn(ctx, "staff-017", password)
	if err != nil {
		t.Fatal(err)
	}
	g.saveNurse(t, RoleIn{"pharmacist", "pharmacy"})
	m.deliver(t, g)
	p.deliver(t, g)
	if err := m.signIn("staff-017", password); err != ErrSignIn {
		t.Errorf("old department: %v", err)
	}
	if _, err := m.who(ctx, token, true); err != ErrSignedOut {
		t.Errorf("old session: %v", err)
	}
	if err := p.signIn("staff-017", password); err != nil {
		t.Errorf("new department: %v", err)
	}
}

func TestTwoDepartments(t *testing.T) {
	g, m, p := hospital(t)
	g.saveNurse(t, RoleIn{"nurse", "maternity"}, RoleIn{"pharmacist", "pharmacy"})
	m.deliver(t, g)
	p.deliver(t, g)
	_, who, err := m.SignIn(ctx, "staff-017", password)
	if err != nil || !who.Can(GiveMedicine) || who.Can(Dispense) {
		t.Errorf("in maternity: %+v, %v", who, err)
	}
	if _, who, err = p.SignIn(ctx, "staff-017", password); err != nil || who.Can(GiveMedicine) || !who.Can(Dispense) {
		t.Errorf("in pharmacy: %+v, %v", who, err)
	}
}

func TestDisabled(t *testing.T) {
	g, m, _ := hospital(t)
	token, _, err := m.SignIn(ctx, "staff-017", password)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Disable(ctx, "admin-001", "staff-017"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.who(ctx, token, true); err != nil {
		t.Errorf("cut off, so still working: %v", err)
	}
	m.deliver(t, g)
	if _, err := m.who(ctx, token, true); err != ErrSignedOut {
		t.Errorf("open session: %v", err)
	}
	if err := m.signIn("staff-017", password); err != ErrSignIn {
		t.Errorf("signing in: %v", err)
	}
	a := Account{ID: "staff-017", Name: "x", Roles: []RoleIn{{"nurse", "maternity"}}}
	if err := g.Save(ctx, "admin-001", a, "", false); err != ErrDisabled {
		t.Errorf("an edit brought the account back: %v", err)
	}
	if err := g.Save(ctx, "admin-001", a, "", true); err != nil {
		t.Error(err)
	}
	m.deliver(t, g)
	if err := m.signIn("staff-017", password); err != nil {
		t.Errorf("enabled again: %v", err)
	}
}

func TestSixthTryWaits(t *testing.T) {
	_, m, _ := hospital(t)
	now := time.Unix(1_800_000_000, 0)
	m.now = func() time.Time { return now }
	for range 5 {
		if err := m.signIn("staff-017", "wrong"); err != ErrSignIn {
			t.Fatal(err)
		}
	}
	if err := m.signIn("staff-017", password); err != ErrWait {
		t.Fatalf("sixth try, right password: %v", err)
	}
	if got := m.audited(t); got != "staff-017|none|sign_in|denied" {
		t.Errorf("audit = %s", got)
	}
	now = now.Add(5*time.Minute - time.Second)
	if err := m.signIn("staff-017", password); err != ErrWait {
		t.Errorf("a second early: %v", err)
	}
	now = now.Add(time.Second)
	if err := m.signIn("staff-017", password); err != nil {
		t.Errorf("after 5 minutes: %v", err)
	}
	// The right password cleared the count.
	for range 4 {
		m.signIn("staff-017", "wrong")
	}
	if err := m.signIn("staff-017", password); err != nil {
		t.Errorf("fifth try: %v", err)
	}
}

func TestManyTriesAtOnce(t *testing.T) {
	_, m, _ := hospital(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	checked := 0
	for range 30 {
		wg.Go(func() {
			if m.signIn("staff-017", "wrong") == ErrSignIn {
				mu.Lock()
				checked++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if checked != 5 {
		t.Fatalf("%d passwords were checked, want 5", checked)
	}
}

// Nothing in the answers says whether an account exists.
func TestUnknownAccountLooksTheSame(t *testing.T) {
	_, m, _ := hospital(t)
	for i := range 6 {
		a, b := m.signIn("staff-017", "wrong"), m.signIn("staff-999", "wrong")
		if a != b {
			t.Fatalf("try %d: %v but %v", i+1, a, b)
		}
	}
	if err := m.signIn("my secret password", "x"); err != ErrSignIn {
		t.Fatal(err)
	}
	if got := m.audited(t); strings.Contains(got, "secret") {
		t.Errorf("what was typed as a number is in the log: %s", got)
	}
}

func TestIdleLocks(t *testing.T) {
	_, m, _ := hospital(t)
	now := time.Unix(1_800_000_000, 0)
	m.now = func() time.Time { return now }
	token, _, err := m.SignIn(ctx, "staff-017", password)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 { // working: nine minutes between two actions
		now = now.Add(9 * time.Minute)
		if _, err := m.who(ctx, token, true); err != nil {
			t.Fatal(err)
		}
	}
	// A screen that only refreshes does not keep it open.
	now = now.Add(9 * time.Minute)
	if _, err := m.who(ctx, token, false); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	for range 2 {
		if _, err := m.who(ctx, token, true); err != ErrLocked {
			t.Fatalf("after 10 idle minutes: %v", err)
		}
	}
}

func TestSessionEnds(t *testing.T) {
	_, m, _ := hospital(t)
	now := time.Unix(1_800_000_000, 0)
	m.now = func() time.Time { return now }
	token, _, _ := m.SignIn(ctx, "staff-017", password)
	for range 80 {
		now = now.Add(9 * time.Minute)
		if _, err := m.who(ctx, token, true); err == ErrSignedOut {
			return
		}
	}
	t.Fatal("still signed in after 12 hours")
}

func TestNewPasswordEndsSessions(t *testing.T) {
	g, m, _ := hospital(t)
	token, _, _ := m.SignIn(ctx, "staff-017", password)
	if err := g.Save(ctx, "admin-001", Account{ID: "staff-017", Name: "x", Roles: []RoleIn{{"nurse", "maternity"}}}, "another invented", false); err != nil {
		t.Fatal(err)
	}
	m.deliver(t, g)
	if _, err := m.who(ctx, token, true); err != ErrSignedOut {
		t.Fatal(err)
	}
}

// A stolen pharmacy machine must not make itself an administrator.
func TestOnlyTheGatewaySpeaksAboutStaff(t *testing.T) {
	g, m, _ := hospital(t)
	hash, err := hashPassword(ctx, "attacker invented")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(saved{"intruder", "x", hash, []RoleIn{{"doctor", "maternity"}}})
	e := feed.Event{Source: "A.pharmacy.1", Type: eventSaved, Subject: "intruder", Data: data}
	m.apply(t, e)
	if err := m.signIn("intruder", "attacker invented"); err != ErrSignIn {
		t.Errorf("an account made by the pharmacy signs in: %v", err)
	}
	m.apply(t, feed.Event{Source: "A.pharmacy.1", Type: eventDisabled, Subject: "staff-017", Data: []byte(`{}`)})
	if err := m.signIn("staff-017", password); err != nil {
		t.Errorf("the pharmacy disabled a nurse: %v", err)
	}
	// Nor may a department change the gateway's own accounts.
	e.Source = "A.maternity.1"
	g.apply(t, e)
	if all, _ := list(ctx, g.db); len(all) != 2 {
		t.Errorf("the gateway took an account from a department: %+v", all)
	}
	// Bad events from the gateway do not stop the feed.
	for _, bad := range []string{`{}`, `{"id":"staff-017","name":"x","hash":"plain","roles":[]}`, `{"id":"other"}`} {
		m.apply(t, feed.Event{Source: "A.gateway.1", Type: eventSaved, Subject: "staff-017", Data: []byte(bad)})
	}
	if err := m.signIn("staff-017", password); err != nil {
		t.Errorf("a bad event broke the account: %v", err)
	}
}

func TestSaveRefuses(t *testing.T) {
	g, m, _ := hospital(t)
	nurse := []RoleIn{{"nurse", "maternity"}}
	for name, tt := range map[string]struct {
		a  Account
		pw string
	}{
		"bad number":          {Account{ID: "A B", Name: "x", Roles: nurse}, password},
		"no name":             {Account{ID: "staff-1", Name: " ", Roles: nurse}, password},
		"no role":             {Account{ID: "staff-1", Name: "x"}, password},
		"invented role":       {Account{ID: "staff-1", Name: "x", Roles: []RoleIn{{"god", "maternity"}}}, password},
		"role elsewhere":      {Account{ID: "staff-1", Name: "x", Roles: []RoleIn{{"pharmacist", "maternity"}}}, password},
		"admin and doctor":    {Account{ID: "staff-1", Name: "x", Roles: []RoleIn{{Administrator, "gateway"}, {"doctor", "maternity"}}}, password},
		"no password":         {Account{ID: "staff-1", Name: "x", Roles: nurse}, ""},
		"short password":      {Account{ID: "staff-1", Name: "x", Roles: nurse}, "short"},
		"very long password":  {Account{ID: "staff-1", Name: "x", Roles: nurse}, strings.Repeat("x", 1000)},
		"last admin, changed": {Account{ID: "admin-001", Name: "x", Roles: nurse}, ""},
	} {
		if err := g.Save(ctx, "admin-001", tt.a, tt.pw, false); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := g.Disable(ctx, "admin-001", "admin-001"); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("last administrator disabled: %v", err)
	}
	if err := g.First(ctx, "admin-002", "x", adminPassword); !errors.Is(err, ErrHasAdmin) {
		t.Errorf("a second first administrator: %v", err)
	}
	if err := m.Save(ctx, "x", Account{}, "", false); err != ErrNotGateway {
		t.Errorf("accounts made on a department: %v", err)
	}
	if err := g.signIn("admin-001", adminPassword); err != nil {
		t.Errorf("the administrator lost access: %v", err)
	}
}

type brokenLog struct{}

func (brokenLog) Append(context.Context, audit.Record) (audit.Line, error) {
	return audit.Line{}, errors.New("disk full")
}

func TestNoLogNoChange(t *testing.T) {
	g, m, _ := hospital(t)
	g.Service.audit, m.Service.audit = brokenLog{}, brokenLog{}
	if err := m.signIn("staff-017", password); err == nil {
		t.Error("signed in without a log")
	}
	if err := g.Disable(ctx, "admin-001", "staff-017"); err == nil {
		t.Error("disabled without a log")
	}
	if a, _, _ := load(ctx, g.db, "staff-017"); a.Disabled {
		t.Error("the change was kept")
	}
}

func TestPasswordHash(t *testing.T) {
	defer func(m uint32) { argonMemory = m }(argonMemory)
	argonMemory = realMemory
	a, _ := hashPassword(ctx, password)
	b, _ := hashPassword(ctx, password)
	if a == b || strings.Contains(a, password) || !strings.HasPrefix(a, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("%s\n%s", a, b)
	}
	if ok, _ := verifyPassword(ctx, password, a); !ok {
		t.Error("right password refused")
	}
	for _, h := range []string{a, "", "$argon2id$v=19$m=99999999,t=2,p=1$AAAA$AAAA", hashPrefix() + "$", hashPrefix()} {
		if ok, _ := verifyPassword(ctx, password+"x", h); ok {
			t.Errorf("wrong password accepted with %q", h)
		}
	}
}

// --- over HTTP

type browser struct {
	t      *testing.T
	h      http.Handler
	cookie *http.Cookie
}

func (b *browser) do(method, path, body string) (int, string) {
	b.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if b.cookie != nil {
		r.AddCookie(b.cookie)
	}
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		b.cookie = c
	}
	return w.Code, w.Body.String()
}

// No patient screen exists yet (#29): this stands for one.
func TestClerkSeesNoResult(t *testing.T) {
	g, m, _ := hospital(t)
	ad := newNode(t, "admission")
	if err := g.Save(ctx, "admin-001", Account{ID: "clerk-1", Name: "Invented Clerk", Roles: []RoleIn{{"admission_clerk", "admission"}}}, password, false); err != nil {
		t.Fatal(err)
	}
	ad.deliver(t, g)
	for _, n := range []*tnode{ad, m} {
		n.mux.Handle("GET /identity", n.Require(ReadIdentity, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("Amina")) })))
		n.mux.Handle("GET /result", n.Require(ReadClinical, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("diagnosis")) })))
	}
	clerk := &browser{t: t, h: ad.mux}
	if code, _ := clerk.do("GET", "/identity", ""); code != 401 {
		t.Errorf("not signed in: %d", code)
	}
	if code, body := clerk.do("POST", "/api/session", `{"id":"clerk-1","password":"`+password+`"}`); code != 200 {
		t.Fatal(body)
	}
	if code, _ := clerk.do("GET", "/identity", ""); code != 200 {
		t.Errorf("identity: %d", code)
	}
	code, body := clerk.do("GET", "/result", "")
	if code != 403 || strings.Contains(body, "diagnosis") || !strings.Contains(body, "no_access") {
		t.Errorf("result: %d %s", code, body)
	}
	if got := ad.audited(t); got != "clerk-1|admission_clerk|patient.clinical.read|denied" {
		t.Errorf("audit = %s", got)
	}
	nurse := &browser{t: t, h: m.mux}
	nurse.do("POST", "/api/session", `{"id":"staff-017","password":"`+password+`"}`)
	if code, _ := nurse.do("GET", "/result", ""); code != 200 {
		t.Errorf("a nurse sees no result: %d", code)
	}
}

func TestAdministratorSeesNothingMedical(t *testing.T) {
	for _, a := range roles[Administrator].actions {
		for _, p := range []string{"patient.", "care.", "result.", "medicine.", "file."} {
			if strings.HasPrefix(string(a), p) {
				t.Errorf("an administrator may %s", a)
			}
		}
	}
	for name, r := range roles {
		if name != Administrator && slices.Contains(r.actions, ManageStaff) {
			t.Errorf("%s manages staff", name)
		}
	}
}

func TestStaffRoutes(t *testing.T) {
	g, m, _ := hospital(t)
	b := &browser{t: t, h: g.mux}
	if code, _ := b.do("GET", "/api/staff", ""); code != 401 {
		t.Errorf("not signed in: %d", code)
	}
	if code, body := b.do("POST", "/api/session", `{"id":"admin-001","password":"`+adminPassword+`"}`); code != 200 {
		t.Fatal(body)
	}
	c := b.cookie
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Name != "session-A-gateway" {
		t.Errorf("cookie = %+v", c)
	}
	if code, body := b.do("POST", "/api/staff", `{"id":"staff-020","name":"Invented","password":"`+password+`","roles":[{"role":"nurse","department":"maternity"}]}`); code != 200 {
		t.Errorf("create: %d %s", code, body)
	}
	code, body := b.do("GET", "/api/staff", "")
	if code != 200 || !strings.Contains(body, "staff-020") || strings.Contains(body, "argon2") {
		t.Errorf("list: %d %s", code, body)
	}
	if code, _ := b.do("POST", "/api/staff/staff-020/disable", ""); code != 200 {
		t.Errorf("disable: %d", code)
	}
	if code, _ := b.do("POST", "/api/staff/admin-001/disable", ""); code != 409 {
		t.Errorf("last administrator: %d", code)
	}
	// Locked, then signed out.
	b.do("POST", "/api/session/lock", "")
	if code, body := b.do("GET", "/api/staff", ""); code != 401 || !strings.Contains(body, "locked") {
		t.Errorf("locked: %d %s", code, body)
	}
	old := b.cookie
	if code, _ := b.do("POST", "/api/session", `{"id":"admin-001","password":"`+adminPassword+`"}`); code != 200 {
		t.Errorf("unlock: %d", code)
	}
	b.do("DELETE", "/api/session", "")
	for _, c := range []*http.Cookie{old, b.cookie} {
		b.cookie = c
		if code, _ := b.do("GET", "/api/session", ""); code != 401 {
			t.Errorf("a finished session still works: %d", code)
		}
	}

	// A nurse manages nobody, and a department has no such route.
	n := &browser{t: t, h: m.mux}
	n.do("POST", "/api/session", `{"id":"staff-017","password":"`+password+`"}`)
	if code, _ := n.do("POST", "/api/staff", `{}`); code != 404 {
		t.Errorf("staff on a department: %d", code)
	}
	for _, bad := range []string{``, `{`, `{"id":"a","x":1}`, `{"id":"a"} {}`, `{"id":"` + strings.Repeat("a", 9000) + `"}`} {
		if code, _ := n.do("POST", "/api/session", bad); code != 400 {
			t.Errorf("%.20q: %d", bad, code)
		}
	}
}

func TestGuardDirectorManagesNobody(t *testing.T) {
	g, _, _ := hospital(t)
	if err := g.Save(ctx, "admin-001", Account{ID: "guard-1", Name: "Invented", Roles: []RoleIn{{"guard_director", "gateway"}}}, password, false); err != nil {
		t.Fatal(err)
	}
	b := &browser{t: t, h: g.mux}
	b.do("POST", "/api/session", `{"id":"guard-1","password":"`+password+`"}`)
	if code, _ := b.do("GET", "/api/staff", ""); code != 403 {
		t.Errorf("list: %d", code)
	}
	if code, _ := b.do("POST", "/api/staff/staff-017/disable", ""); code != 403 {
		t.Errorf("disable: %d", code)
	}
	if got := g.audited(t); got != "guard-1|guard_director|staff.manage|denied" {
		t.Errorf("audit = %s", got)
	}
}
