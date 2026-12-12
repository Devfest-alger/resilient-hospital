package main

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/network/join"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

// #182: the administrator's routes on B's gateway. Only the administrator;
// each step in the audit under their staff number; the draft's bytes never
// sent to the screen.
func TestHospitalsScreenRoutes(t *testing.T) {
	_, c, n, g, _ := gatewayB(t)
	quiet := slog.New(slog.DiscardHandler)
	g.peer.Cut(true) // A and C are not running
	agreement, err := openAgreement(c, g, quiet)
	if err != nil {
		t.Fatal(err)
	}
	book, err := openInvitations(c.Data, c.Hospital, g)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	door, _, _, err := openJoin(c, g, agreement, book, n.Audit, quiet)
	if err != nil {
		t.Fatal(err)
	}
	defer door.Close()
	ctx := t.Context()
	if err := n.Staff.First(ctx, "admin-001", "Invented Admin", "admin invented 1"); err != nil {
		t.Fatal(err)
	}
	if err := n.Staff.Save(ctx, "admin-001", staff.Account{ID: "staff-017", Name: "Invented Doctor", Roles: []staff.RoleIn{{Role: "doctor", Department: "maternity"}}}, "doctor invented 1", false); err != nil {
		t.Fatal(err)
	}
	h := routes(n.API(hospitalRoutes(c.Hospital, g, book, door, n.Audit, n.Staff, quiet)))
	signIn := func(id, password string) *http.Cookie {
		r := httptest.NewRequest("POST", "/api/session", strings.NewReader(`{"id":"`+id+`","password":"`+password+`"}`))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("sign in %s: %d %s", id, w.Code, w.Body)
		}
		return w.Result().Cookies()[0]
	}
	call := func(cookie *http.Cookie, method, path, body string) (int, map[string]any) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var v map[string]any
		json.Unmarshal(w.Body.Bytes(), &v)
		return w.Code, v
	}
	admin, doctor := signIn("admin-001", "admin invented 1"), signIn("staff-017", "doctor invented 1")

	for _, p := range [][2]string{{"GET", "/api/hospitals"}, {"POST", "/api/hospitals/invitations"}, {"POST", "/api/hospitals/requests/B/x/approve"}, {"POST", "/api/hospitals/requests/B/x/refuse"}} {
		if code, _ := call(doctor, p[0], p[1], `{"name":"D"}`); code != 403 {
			t.Errorf("a doctor: %s %s answered %d", p[0], p[1], code)
		}
		if code, _ := call(nil, p[0], p[1], `{}`); code != 401 {
			t.Errorf("no session: %s %s answered %d", p[0], p[1], code)
		}
	}

	code, v := call(admin, "POST", "/api/hospitals/invitations", `{"name":"D"}`)
	data, _ := v["data"].(map[string]any)
	if code != 200 || data["code"] == nil || data["name"] != "D" {
		t.Fatalf("invite: %d %v", code, v)
	}
	if code, _ := call(admin, "POST", "/api/hospitals/invitations", `{"name":"../D"}`); code != 400 {
		t.Errorf("a bad name: %d", code)
	}

	// D asks at B's door, as "hospital join" does.
	pcD := t.TempDir()
	os.WriteFile(filepath.Join(pcD, "ca.crt"), []byte(nebulaCA), 0o600)
	r, err := joinRequest("D", data["code"].(string), pcD, filepath.Join(pcD, "ca.crt"), "10.42.4.1", "10.42.4.0/24", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	ask, _ := json.Marshal(r)
	asked, err := door.Ask(ctx, ask)
	if err != nil {
		t.Fatal(err)
	}

	code, v = call(admin, "GET", "/api/hospitals", "")
	data, _ = v["data"].(map[string]any)
	reqs, _ := data["requests"].([]any)
	if code != 200 || data["version"] != float64(1) || data["here"] != "B" || len(reqs) != 1 {
		t.Fatalf("list: %d %v", code, v)
	}
	first := reqs[0].(map[string]any)
	if first["name"] != "D" || first["at"] != "B" || first["draft"] != nil || first["fingerprint"] != asked.Fingerprint {
		t.Fatalf("the request as the screen sees it: %v", first)
	}

	base := "/api/hospitals/requests/B/" + asked.ID
	if code, _ := call(admin, "POST", base+"/approve", `{"fingerprint":"`+strings.Repeat("0", 64)+`"}`); code != 409 {
		t.Errorf("another fingerprint: %d", code)
	}
	code, v = call(admin, "POST", base+"/approve", `{"fingerprint":"`+asked.Fingerprint+`"}`)
	data, _ = v["data"].(map[string]any)
	if code != 200 || data["state"] != join.Pending || data["signed_by"].([]any)[0] != "B" {
		t.Fatalf("approve: %d %v", code, v)
	}
	if code, _ := call(admin, "POST", "/api/hospitals/requests/A/abc/refuse", ""); code != 200 {
		t.Errorf("refuse at another door: %d", code)
	}
	code, v = call(admin, "POST", base+"/refuse", "")
	if data, _ = v["data"].(map[string]any); code != 200 || data["state"] != join.Refused {
		t.Fatalf("refuse: %d %v", code, v)
	}
	if code, _ := call(admin, "POST", base+"/approve", `{"fingerprint":"`+asked.Fingerprint+`"}`); code != 409 {
		t.Errorf("approve after refusing: %d", code)
	}

	// Every step, under the administrator's number, never with the code.
	db, err := sql.Open("sqlite", filepath.Join(c.Data, node.AuditFile))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT who, action, decision, reason FROM audit_log WHERE action LIKE 'invite' OR action LIKE 'join_%' ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for rows.Next() {
		var who, action, decision, reason string
		rows.Scan(&who, &action, &decision, &reason)
		lines = append(lines, who+" "+action+" "+decision)
		if strings.Contains(reason, r.Code) || strings.Contains(reason, base64.StdEncoding.EncodeToString([]byte(r.Code))) {
			t.Errorf("the code is in the audit: %s", reason)
		}
	}
	rows.Close()
	want := []string{
		"admin-001 invite allowed", "admin-001 invite denied", "gateway join_request allowed",
		"admin-001 join_approve denied", "gateway join_signature allowed", "admin-001 join_approve allowed",
		"admin-001 join_refuse allowed", "gateway join_refuse allowed", "admin-001 join_approve denied",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("audit:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}
