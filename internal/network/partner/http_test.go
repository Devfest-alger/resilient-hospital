package partner

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
	"github.com/Devfest-alger/resilient-hospital/internal/network/shared"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

// The sponsor's real staff session carries signed files; partners never get
// a session or a peer connection. No handler is called directly in this test.
func TestStaffRelayWorkflow(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	if err := w.n.Staff.First(ctx, "admin-001", "Invented admin", "invented admin password"); err != nil {
		t.Fatal(err)
	}
	if err := w.n.Staff.Save(ctx, "admin-001", staff.Account{ID: "doctor-1", Name: "Invented doctor", Roles: w.doctor.Roles}, "invented doctor password", false); err != nil {
		t.Fatal(err)
	}
	file, r, err := w.files["A"].Open(ctx, "doctor-1", shared.Patient{NameFR: "Amina Invented"}, w.amina.NIN)
	if err != nil || r.Answer != rules.Accepted {
		t.Fatal(r, err)
	}
	if _, err := w.n.DB.Exec(`INSERT INTO shared_files(patient,file_id) VALUES (?,?)`, w.amina.ID, file); err != nil {
		t.Fatal(err)
	}
	if err := w.n.Staff.Save(ctx, "admin-001", staff.Account{ID: "nurse-1", Name: "Invented nurse", Roles: w.nurse.Roles}, "invented nurse password", false); err != nil {
		t.Fatal(err)
	}
	server := &Server{Partners: w.p, Staff: w.n.Staff, Files: w.files["A"]}
	srv := httptest.NewServer(w.n.API(server.Routes))
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	call := func(c *http.Client, method, path string, body []byte, origin string) (int, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s %s => %d %s", method, path, res.StatusCode, out)
		return res.StatusCode, out
	}
	nurseJar, _ := cookiejar.New(nil)
	nurseClient := &http.Client{Jar: nurseJar}
	if code, _ := call(nurseClient, "POST", "/api/session", []byte(`{"id":"nurse-1","password":"invented nurse password"}`), ""); code != http.StatusOK {
		t.Fatal(code)
	}
	if code, _ := call(nurseClient, "GET", "/api/partners/held", nil, ""); code != http.StatusForbidden {
		t.Fatalf("nurse held: %d", code)
	}
	grant := []byte(`{"partner":"L1","request":"` + w.lab.ID + `"}`)
	if code, _ := call(client, "POST", "/api/partners/grants", grant, ""); code != http.StatusUnauthorized {
		t.Fatalf("anonymous grant: %d", code)
	}
	if code, _ := call(client, "POST", "/api/session", []byte(`{"id":"doctor-1","password":"invented doctor password"}`), ""); code != http.StatusOK {
		t.Fatalf("login: %d", code)
	}
	if code, _ := call(client, "POST", "/api/partners/grants", grant, "https://evil.invalid"); code != http.StatusForbidden {
		t.Fatalf("cross origin: %d", code)
	}
	if code, _ := call(client, "POST", "/api/partners/grants", grant, ""); code != http.StatusOK {
		t.Fatalf("grant: %d", code)
	}
	if code, _ := call(client, "GET", "/api/partners/L1/work?kind=lab&patient="+w.other.ID, nil, ""); code != http.StatusForbidden {
		t.Fatalf("other patient: %d", code)
	}
	if code, _ := call(client, "GET", "/api/partners/L1/work?kind=lab&patient="+w.amina.ID, nil, ""); code != http.StatusOK {
		t.Fatalf("work: %d", code)
	}
	signed := result(t, w.result("relay-1", w.lab.ID), "L1", signing("L1"))
	if code, _ := call(client, "POST", "/api/partners/results", signed, ""); code != http.StatusOK {
		t.Fatalf("receive: %d", code)
	}
	if code, _ := call(client, "GET", "/api/partners/held", nil, ""); code != http.StatusOK {
		t.Fatalf("held: %d", code)
	}
	// Law 25-11, art. 41 bis 3: reading the held results is in the audit.
	adb, err := sql.Open("sqlite", "file:"+filepath.Join(w.data, node.AuditFile)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	var reason string
	err = adb.QueryRow(`SELECT reason FROM audit_log WHERE action = 'view' AND who = 'doctor-1' ORDER BY seq DESC LIMIT 1`).Scan(&reason)
	adb.Close()
	if err != nil || !strings.HasPrefix(reason, "partner results held, page from 0 (care: ") {
		t.Fatalf("held read not in the audit: %q %v", reason, err)
	}
	// A bad reason says so; no audit means 503, as on every read.
	badReq, _ := http.NewRequest("GET", srv.URL+"/api/partners/held", nil)
	badReq.Header.Set(hospital.ReasonHeader, "100% sure")
	if res, err := client.Do(badReq); err != nil || res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad reason: %v %v", res, err)
	} else {
		out, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if !strings.Contains(string(out), "Invalid reason") {
			t.Errorf("bad reason message: %s", out)
		}
	}
	if code, _ := call(client, "GET", "/api/partners/held?limit=101", nil, ""); code != http.StatusBadRequest {
		t.Fatalf("unbounded page: %d", code)
	}
	if code, out := call(client, "GET", "/api/partners/held?limit=1&offset=1", nil, ""); code != http.StatusOK || !bytes.Contains(out, []byte(`"data":null`)) {
		t.Fatalf("paged held: %d %s", code, out)
	}
	share, _ := json.Marshal(map[string]string{"patient": w.amina.ID})
	if code, _ := call(client, "POST", "/api/partners/L1/results/relay-1/share", share, ""); code != http.StatusConflict {
		t.Fatalf("share before accepting: %d", code)
	}
	decision, _ := json.Marshal(map[string]string{"action": "link", "patient": w.amina.ID})
	if code, _ := call(client, "POST", "/api/partners/L1/results/relay-1/decision", decision, ""); code != http.StatusOK {
		t.Fatalf("accept: %d", code)
	}
	if code, _ := call(client, "POST", "/api/partners/L1/results/relay-1/share", share, ""); code != http.StatusOK {
		t.Fatalf("share: %d", code)
	}
	w.n.Audit.Close()
	if code, _ := call(client, "GET", "/api/partners/held", nil, ""); code != http.StatusServiceUnavailable {
		t.Fatalf("held with no audit: %d", code)
	}
}
