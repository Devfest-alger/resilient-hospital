package shared

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

type screen struct {
	t      *testing.T
	url    string
	client *http.Client
}

func (s screen) call(method, path string, in any) (int, map[string]any) {
	s.t.Helper()
	var body bytes.Buffer
	if in != nil {
		json.NewEncoder(&body).Encode(in)
	}
	req, _ := http.NewRequest(method, s.url+path, &body)
	req.Header.Set("Content-Type", "application/json")
	res, err := s.client.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func signIn(t *testing.T, url, id, password string) screen {
	jar, _ := cookiejar.New(nil)
	s := screen{t, url, &http.Client{Jar: jar, Timeout: 30 * time.Second}}
	if status, out := s.call(http.MethodPost, "/api/session", map[string]string{"id": id, "password": password}); status != http.StatusOK {
		t.Fatalf("sign in %s: %d %v", id, status, out)
	}
	return s
}

func count(t *testing.T, l *ledger) int {
	var n int
	l.db.QueryRow(`SELECT COUNT(*) FROM entries`).Scan(&n)
	return n
}

// Done when: nothing leaves without a person pressing share. A real gateway of
// hospital A, with its screens' routes.
func TestNothingLeavesWithoutPressingShare(t *testing.T) {
	ctx := context.Background()
	l, h := network(t)
	n, err := node.Open(ctx, &config.Config{Hospital: "A", Gateway: true, Departments: config.Departments, Data: t.TempDir()}, nil, node.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { n.Close() })
	if err := n.Staff.First(ctx, "admin-001", "Invented Admin", "admin invented 1"); err != nil {
		t.Fatal(err)
	}
	for id, role := range map[string]string{"doctor-1": "doctor", "nurse-1": "nurse"} {
		if err := n.Staff.Save(ctx, "admin-001", staff.Account{ID: id, Name: "Invented " + role,
			Roles: []staff.RoleIn{{Role: role, Department: "maternity"}}}, role+" invented 1", false); err != nil {
			t.Fatal(err)
		}
	}
	a, err := New(h["A"].keys, l, h["A"].members, n.DB) // A's gateway, with its own database
	if err != nil {
		t.Fatal(err)
	}
	h["A"] = a
	mux := http.NewServeMux()
	n.Staff.Routes(mux)
	(&Server{Files: h["A"], DB: n.DB, Staff: n.Staff, Hospital: n.Hospital, Audit: n.Audit}).Routes(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	// Local work: a patient, a lab request. Nothing is shared.
	p, err := n.Hospital.Register(ctx, "doctor-1", hospital.Identity{NameFR: "Invented Patient", Sex: "F", BirthDate: "1998-03-14", NIN: "109980314000123"})
	if err != nil {
		t.Fatal(err)
	}
	lab, err := n.Hospital.Send(ctx, "doctor-1", hospital.RequestIn{Patient: p.ID, Kind: "lab", From: "maternity", Priority: "urgent", Reason: "invented"})
	if err != nil {
		t.Fatal(err)
	}
	doctor := signIn(t, srv.URL, "doctor-1", "doctor invented 1")
	nurse := signIn(t, srv.URL, "nurse-1", "nurse invented 1")
	if status, _ := doctor.call(http.MethodGet, "/api/shared/"+p.ID, nil); status != http.StatusNotFound {
		t.Errorf("no file yet: %d", status)
	}
	path := "/api/shared/" + p.ID + "/entries"
	// The nurse may not share; an unreleased result may not be shared.
	if status, _ := nurse.call(http.MethodPost, path, ShareIn{Type: "summary", Text: "invented"}); status != http.StatusForbidden {
		t.Errorf("nurse: %d", status)
	}
	if status, out := doctor.call(http.MethodPost, path, ShareIn{Type: "lab", Source: lab.ID}); status != http.StatusConflict {
		t.Errorf("unreleased lab: %d %v", status, out)
	}
	other, err := n.Hospital.Register(ctx, "doctor-1", hospital.Identity{NameFR: "Other Invented", Sex: "M", BirthDate: "1970-01-02"})
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := doctor.call(http.MethodPost, "/api/shared/"+other.ID+"/entries", ShareIn{Type: "lab", Source: lab.ID}); status != http.StatusBadRequest {
		t.Errorf("another patient's lab: %d", status)
	}
	for _, in := range []ShareIn{{Type: "summary"}, {Type: "access_grant", Text: "x"}, {Type: "lab", Source: "nothing"}} {
		if status, _ := doctor.call(http.MethodPost, path, in); status != http.StatusBadRequest {
			t.Errorf("%+v: %d", in, status)
		}
	}
	if got := count(t, l); got != 0 {
		t.Fatalf("%d entries left without anyone pressing share", got)
	}

	// The doctor presses share: the file opens (one entry), then the summary.
	status, out := doctor.call(http.MethodPost, path, ShareIn{Type: "summary", Text: "invented summary"})
	if status != http.StatusOK || out["data"].(map[string]any)["answer"] != "accepted" || count(t, l) != 2 {
		t.Fatalf("share: %d %v, %d entries", status, out, count(t, l))
	}
	status, out = nurse.call(http.MethodGet, "/api/shared/"+p.ID, nil)
	data, _ := out["data"].(map[string]any)
	entries, _ := data["entries"].([]any)
	if status != http.StatusOK || len(entries) != 2 {
		t.Fatalf("read: %d %v", status, out)
	}
	last := entries[1].(map[string]any)
	if last["hospital"] != "A" || last["author"] != "doctor-1" || last["version"] != 1.0 || last["created_at"] == nil || last["text"] != "invented summary" {
		t.Errorf("%v", last)
	}
	// B finds it by the NIN: the same file, but no access yet.
	if file, _ := h["B"].Find(ctx, "109980314000123"); file != data["file_id"] {
		t.Errorf("B finds %q", file)
	}
	// Access for B, by a person.
	if status, _ := doctor.call(http.MethodPost, "/api/shared/"+p.ID+"/access", map[string]string{"hospital": "B"}); status != http.StatusOK {
		t.Errorf("grant: %d", status)
	}
	if all, err := h["B"].Read(ctx, data["file_id"].(string)); err != nil || len(all) != 3 || !all[1].Readable {
		t.Errorf("B reads %v %v", all, err)
	}

	// Cut off (#42): the share waits, 202, and the queue shows it.
	l.down.Store(true)
	if status, out := doctor.call(http.MethodPost, path, ShareIn{Type: "summary", Text: "while cut off", Allergies: []string{"latex"}}); status != http.StatusAccepted ||
		out["data"].(map[string]any)["answer"] != Waiting {
		t.Fatalf("cut off: %d %v", status, out)
	}
	if status, out := nurse.call(http.MethodGet, "/api/network/queue", nil); status != http.StatusOK || out["data"].(map[string]any)["waiting"] != 1.0 {
		t.Errorf("queue: %d %v", status, out)
	}
	if status, _ := doctor.call(http.MethodPost, path, ShareIn{Type: "remark", Text: "x", Allergies: []string{"latex"}}); status != http.StatusBadRequest {
		t.Errorf("allergies in a remark: %d", status)
	}
	l.down.Store(false)
	h["A"].Flush(ctx)
	_, out = nurse.call(http.MethodGet, "/api/shared/"+p.ID, nil)
	data = out["data"].(map[string]any)
	entries = data["entries"].([]any)
	if e := entries[len(entries)-1].(map[string]any); e["label"] != "agreed" || e["text"] != "while cut off" {
		t.Errorf("after: %v", e)
	}
	if data["last_confirmed_at"] == nil || len(data["allergies"].([]any)) != 1 {
		t.Errorf("view: %v", data)
	}
	if status, _ := doctor.call(http.MethodPost, "/api/shared/"+p.ID+"/settle", map[string]any{"text": "x"}); status != http.StatusBadRequest {
		t.Errorf("settle with no dispute: %d", status)
	}
}

// Attack 1 of #18: a hospital without access asks for the file. It is refused,
// and the refusal is in its audit: who asked, for which file.
func TestRefusedReadIsAudited(t *testing.T) {
	ctx := context.Background()
	l, h := network(t)
	data := t.TempDir()
	n, err := node.Open(ctx, &config.Config{Hospital: "B", Gateway: true, Departments: config.Departments, Data: data}, nil, node.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { n.Close() })
	if err := n.Staff.First(ctx, "admin-001", "Invented Admin", "admin invented 1"); err != nil {
		t.Fatal(err)
	}
	if err := n.Staff.Save(ctx, "admin-001", staff.Account{ID: "doctor-1", Name: "Invented doctor",
		Roles: []staff.RoleIn{{Role: "doctor", Department: "maternity"}}}, "doctor invented 1", false); err != nil {
		t.Fatal(err)
	}
	b, err := New(h["B"].keys, l, h["B"].members, n.DB)
	if err != nil {
		t.Fatal(err)
	}
	const nin = "109990000000000077"
	file, _, err := h["A"].Open(ctx, "doctor-9", Patient{NameFR: "Invented Patient", Sex: "F", BirthYear: 1999}, nin)
	if err != nil {
		t.Fatal(err)
	}
	p, err := n.Hospital.Register(ctx, "doctor-1", hospital.Identity{NameFR: "Invented Patient", Sex: "F", BirthDate: "1999-01-01", NIN: nin})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	n.Staff.Routes(mux)
	(&Server{Files: b, DB: n.DB, Staff: n.Staff, Hospital: n.Hospital, Audit: n.Audit}).Routes(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	doctor := signIn(t, srv.URL, "doctor-1", "doctor invented 1")
	if status, _ := doctor.call(http.MethodGet, "/api/shared/"+p.ID, nil); status != http.StatusForbidden {
		t.Fatalf("read without access: %d", status)
	}
	db, err := sql.Open("sqlite", filepath.Join(data, node.AuditFile))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var who string
	err = db.QueryRowContext(ctx, `SELECT who FROM audit_log WHERE action = 'file.read' AND decision = 'denied' AND reason = ?`, "no access to "+file).Scan(&who)
	if err != nil || who != "doctor-1" {
		t.Fatalf("no audit line for the refusal: %q %v", who, err)
	}
}

// Law 25-11, art. 41 bis 3: an allowed read of the shared file is in the
// audit too, with its reason; with no audit, nothing is sent.
func TestAllowedReadIsAudited(t *testing.T) {
	ctx := context.Background()
	l, h := network(t)
	data := t.TempDir()
	n, err := node.Open(ctx, &config.Config{Hospital: "A", Gateway: true, Departments: config.Departments, Data: data}, nil, node.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { n.Close() })
	if err := n.Staff.First(ctx, "admin-001", "Invented Admin", "admin invented 1"); err != nil {
		t.Fatal(err)
	}
	if err := n.Staff.Save(ctx, "admin-001", staff.Account{ID: "doctor-1", Name: "Invented doctor",
		Roles: []staff.RoleIn{{Role: "doctor", Department: "maternity"}}}, "doctor invented 1", false); err != nil {
		t.Fatal(err)
	}
	b, err := New(h["A"].keys, l, h["A"].members, n.DB)
	if err != nil {
		t.Fatal(err)
	}
	const nin = "109990000000000077"
	file, _, err := b.Open(ctx, "doctor-9", Patient{NameFR: "Invented Patient", Sex: "F", BirthYear: 1999}, nin)
	if err != nil {
		t.Fatal(err)
	}
	p, err := n.Hospital.Register(ctx, "doctor-1", hospital.Identity{NameFR: "Invented Patient", Sex: "F", BirthDate: "1999-01-01", NIN: nin})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	n.Staff.Routes(mux)
	(&Server{Files: b, DB: n.DB, Staff: n.Staff, Hospital: n.Hospital, Audit: n.Audit, Logger: slog.New(slog.DiscardHandler)}).Routes(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	doctor := signIn(t, srv.URL, "doctor-1", "doctor invented 1")
	if status, out := doctor.call(http.MethodGet, "/api/shared/"+p.ID, nil); status != http.StatusOK {
		t.Fatalf("read with access: %d %v", status, out)
	}
	db, err := sql.Open("sqlite", filepath.Join(data, node.AuditFile))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var who string
	err = db.QueryRowContext(ctx, `SELECT who FROM audit_log WHERE action = 'view' AND decision = 'allowed' AND patient = ? AND reason = ?`, p.ID, "shared file "+file+" (care: doctor in maternity)").Scan(&who)
	if err != nil || who != "doctor-1" {
		t.Fatalf("no audit line for the read: %q %v", who, err)
	}
	n.Audit.Close()
	if status, out := doctor.call(http.MethodGet, "/api/shared/"+p.ID, nil); status != http.StatusServiceUnavailable || out["data"] != nil {
		t.Fatalf("read with no audit: %d %v", status, out)
	}
}
