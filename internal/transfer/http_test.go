package transfer

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
	"github.com/Devfest-alger/resilient-hospital/internal/network/queue"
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

// real is a hospital run as one node, like B and C: every department, its
// staff, its patients, and the transfer routes.
type real struct {
	side
	node *node.Node
	url  string
}

func realHospital(t *testing.T, name string, f *files) real {
	ctx := context.Background()
	n, err := node.Open(ctx, &config.Config{Hospital: name, Gateway: true, Departments: config.Departments, Data: t.TempDir()}, nil, node.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { n.Close() })
	if err := n.Staff.First(ctx, "admin-001", "Invented Admin", "admin invented 1"); err != nil {
		t.Fatal(err)
	}
	for id, r := range map[string]staff.RoleIn{"doctor-1": {Role: "doctor", Department: "maternity"}, "nurse-1": {Role: "nurse", Department: "maternity"},
		"director-1": {Role: "guard_director", Department: config.Gateway}} {
		if err := n.Staff.Save(ctx, "admin-001", staff.Account{ID: id, Name: "Invented " + r.Role, Roles: []staff.RoleIn{r}}, id+" invented 1", false); err != nil {
			t.Fatal(err)
		}
	}
	s := &Service{DB: n.DB, Self: name, Files: fileView{f, name}, Hospital: n.Hospital, Audit: n.Audit,
		FileOf:    func(context.Context, string, bool) (string, error) { return "f-1", nil },
		Hospitals: func() ([]string, error) { return []string{"A", "B", "C"}, nil }}
	mux := http.NewServeMux()
	n.Staff.Routes(mux)
	(&Server{Transfers: s, Staff: n.Staff, Logger: slog.New(slog.DiscardHandler)}).Routes(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return real{side{s, &queue.Queue{DB: n.DB, Self: name, Kinds: s.Kinds()}, nil}, n, srv.URL}
}

func (h real) as(t *testing.T, id string) screen {
	jar, _ := cookiejar.New(nil)
	s := screen{t, h.url, &http.Client{Jar: jar, Timeout: 30 * time.Second}}
	if status, out := s.call(http.MethodPost, "/api/session", map[string]string{"id": id, "password": id + " invented 1"}); status != http.StatusOK {
		t.Fatalf("sign in %s: %d %v", id, status, out)
	}
	return s
}

// The whole procedure, through the screens' routes of two real hospitals:
// each step only for the role the procedure gives it.
func TestTheProcedureThroughTheRoutes(t *testing.T) {
	f := &files{access: map[string][]string{"f-1": {"A"}}}
	a, b := realHospital(t, "A", f), realHospital(t, "B", f)
	p, err := a.node.Hospital.Register(t.Context(), "admin-001",
		hospital.Identity{NameFR: "Invented Patient", Sex: "F", BirthYear: 1992, NIN: "109920000000000042", As: "admission"})
	if err != nil {
		t.Fatal(err)
	}
	doctorA, nurseA, directorA := a.as(t, "doctor-1"), a.as(t, "nurse-1"), a.as(t, "director-1")
	doctorB, nurseB := b.as(t, "doctor-1"), b.as(t, "nurse-1")

	in := map[string]any{"patient": p.ID, "to": "B", "reason": "Invented: intensive care", "condition": "Invented: stable", "needs": "", "urgency": "urgent"}
	if status, _ := nurseA.call("POST", "/api/transfers", in); status != http.StatusForbidden {
		t.Fatalf("a nurse asked a transfer: %d", status)
	}
	if status, _ := directorA.call("POST", "/api/transfers", in); status != http.StatusForbidden {
		t.Fatalf("the director asked a transfer: %d", status)
	}
	status, out := doctorA.call("POST", "/api/transfers", in)
	if status != http.StatusOK {
		t.Fatalf("ask: %d %v", status, out)
	}
	id := out["data"].(map[string]any)["id"].(string)
	deliver(t, a.side, b.side)

	if status, _ := nurseB.call("POST", "/api/transfers/in/"+id+"/answer", map[string]any{"agreed": true, "note": ""}); status != http.StatusForbidden {
		t.Fatalf("a nurse answered: %d", status)
	}
	if status, out := doctorB.call("POST", "/api/transfers/in/"+id+"/answer", map[string]any{"agreed": true, "note": "Invented: bed ready"}); status != http.StatusOK {
		t.Fatalf("answer: %d %v", status, out)
	}
	deliver(t, b.side, a.side)

	if status, _ := doctorA.call("POST", "/api/transfers/out/"+id+"/confirm", nil); status != http.StatusForbidden {
		t.Fatalf("the doctor confirmed: %d", status)
	}
	if status, out := directorA.call("POST", "/api/transfers/out/"+id+"/confirm", nil); status != http.StatusOK {
		t.Fatalf("confirm: %d %v", status, out)
	}
	deliver(t, a.side, b.side)

	arrive := map[string]any{"matches": true, "nin": "109920000000000042", "department": "maternity", "state": "Invented: stable"}
	if status, _ := nurseA.call("POST", "/api/transfers/in/"+id+"/arrive", arrive); status != http.StatusNotFound {
		t.Fatalf("A admitted its own patient as received: %d", status)
	}
	status, out = nurseB.call("POST", "/api/transfers/in/"+id+"/arrive", arrive)
	if status != http.StatusOK {
		t.Fatalf("arrive: %d %v", status, out)
	}
	got := out["data"].(map[string]any)
	if got["state"] != Arrived {
		t.Fatalf("%v", got)
	}
	// A stay opened in B, for a patient registered there from the file.
	there, err := b.node.Hospital.Get(t.Context(), got["patient"].(string))
	if err != nil || there.NameFR != "Invented Patient" || !there.Confirmed {
		t.Fatalf("%+v %v", there, err)
	}
	if status, out := nurseB.call("POST", "/api/transfers/in/"+id+"/arrive", arrive); status != http.StatusConflict {
		t.Fatalf("admitted twice: %d %v", status, out)
	}
	deliver(t, b.side, a.side)
	if status, out := doctorA.call("GET", "/api/transfers/out/"+id, nil); status != http.StatusOK || out["data"].(map[string]any)["state"] != Arrived {
		t.Fatalf("A sees %d %v", status, out)
	}
}
