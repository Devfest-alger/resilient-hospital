package hospital

import (
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

// views lists the audit's "view" lines: patient and reason, in order.
func views(t *testing.T, n *tnode) [][2]string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(n.dir, "audit.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT patient, reason FROM audit_log WHERE action = 'view' AND decision = 'allowed' ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var v [2]string
		if err := rows.Scan(&v[0], &v[1]); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	return out
}

// Law 25-11, art. 41 bis 3: each read of a patient's data writes one audit
// line, with who, the patient and a reason: the person's care role, or what
// they typed.
func TestAReadWritesOneLineWithItsReason(t *testing.T) {
	n := whole(t)
	clerk := signIn(t, n, "clerk-1", staff.RoleIn{Role: "admission_clerk", Department: "admission"})
	code, body := clerk.do("POST", "/api/patients", `{"name_fr":"Amina Benali","sex":"F","birth_date":"1998-03-14","nin":"109980314000123"}`)
	if code != 200 {
		t.Fatalf("register: %d %s", code, body)
	}
	id := strings.SplitN(strings.SplitN(body, `"id":"`, 2)[1], `"`, 2)[0]
	before := len(views(t, n))

	if code, _ := clerk.do("GET", "/api/patients/"+id, ""); code != 200 {
		t.Fatalf("read: %d", code)
	}
	got := views(t, n)[before:]
	if len(got) != 1 || got[0][0] != id || got[0][1] != "identity (care: admission_clerk in admission)" {
		t.Fatalf("one line for one read: %v", got)
	}

	// A typed reason is kept as typed.
	r := httptest.NewRequest("GET", "/api/patients/"+id, nil)
	r.AddCookie(clerk.cookie)
	r.Header.Set(ReasonHeader, "invented: checking an admission error")
	w := httptest.NewRecorder()
	clerk.h.ServeHTTP(w, r)
	if got := views(t, n); w.Code != 200 || got[len(got)-1][1] != "identity (invented: checking an admission error)" {
		t.Fatalf("typed reason: %d %v", w.Code, got[len(got)-1])
	}
	// A reason on two lines, or too long, is refused, and nothing is sent.
	for _, bad := range []string{"line one\nline two", strings.Repeat("x", 201)} {
		r := httptest.NewRequest("GET", "/api/patients/"+id, nil)
		r.AddCookie(clerk.cookie)
		r.Header[ReasonHeader] = []string{bad}
		w := httptest.NewRecorder()
		clerk.h.ServeHTTP(w, r)
		if out, _ := io.ReadAll(w.Body); w.Code != http.StatusBadRequest || strings.Contains(string(out), "Amina") {
			t.Errorf("reason %q: %d %s", bad[:10], w.Code, out)
		}
	}
	// A search is a read too: one line, without a patient.
	n0 := len(views(t, n))
	if code, _ := clerk.do("GET", "/api/patients?q=benali", ""); code != 200 {
		t.Fatalf("search: %d", code)
	}
	if got := views(t, n)[n0:]; len(got) != 1 || got[0][1] != "search, 1 found (care: admission_clerk in admission)" {
		t.Fatalf("search line: %v", got)
	}
}

// When the audit cannot be written, the read is refused and nothing is sent.
func TestNoAuditLineNoRead(t *testing.T) {
	n := whole(t)
	clerk := signIn(t, n, "clerk-1", staff.RoleIn{Role: "admission_clerk", Department: "admission"})
	code, body := clerk.do("POST", "/api/patients", `{"name_fr":"Amina Benali","sex":"F","birth_date":"1998-03-14","nin":"109980314000123"}`)
	if code != 200 {
		t.Fatalf("register: %d %s", code, body)
	}
	id := strings.SplitN(strings.SplitN(body, `"id":"`, 2)[1], `"`, 2)[0]
	n.trail.Close()
	for _, path := range []string{"/api/patients/" + id, "/api/patients?q=benali"} {
		code, body := clerk.do("GET", path, "")
		if code != http.StatusServiceUnavailable || strings.Contains(body, "Amina") {
			t.Errorf("%s with no audit: %d %s", path, code, body)
		}
	}
}
