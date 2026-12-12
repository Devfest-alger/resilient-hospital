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
	// Control and format characters, separators: a right-to-left override
	// (U+202E) would reorder the text on screen.
	for _, bad := range []string{"line one\nline two", strings.Repeat("x", 201), "invented \u202Etxet", "invented\u2028line", "a\u2066b", "zero\u200bwidth"} {
		r := httptest.NewRequest("GET", "/api/patients/"+id, nil)
		r.AddCookie(clerk.cookie)
		r.Header[ReasonHeader] = []string{bad}
		w := httptest.NewRecorder()
		clerk.h.ServeHTTP(w, r)
		if out, _ := io.ReadAll(w.Body); w.Code != http.StatusBadRequest || strings.Contains(string(out), "Amina") {
			t.Errorf("reason %+q: %d %s", bad, w.Code, out)
		}
	}
	// What a browser sends: encodeURIComponent(reason), since a header holds
	// Latin-1 only. These are its outputs, from Node:
	// encodeURIComponent("سبب: مراجعة 100% invented").
	r = httptest.NewRequest("GET", "/api/patients/"+id, nil)
	r.AddCookie(clerk.cookie)
	r.Header.Set(ReasonHeader, "%D8%B3%D8%A8%D8%A8%3A%20%D9%85%D8%B1%D8%A7%D8%AC%D8%B9%D8%A9%20100%25%20invented")
	w = httptest.NewRecorder()
	clerk.h.ServeHTTP(w, r)
	if got := views(t, n); w.Code != 200 || got[len(got)-1][1] != "identity (سبب: مراجعة 100% invented)" {
		t.Fatalf("encoded Arabic reason: %d %v", w.Code, got[len(got)-1])
	}
	// 200 characters, not bytes, counted after decoding: an Arabic reason
	// gets as many as a French one. 201 is refused.
	for n, want := range map[int]int{200: 200, 201: http.StatusBadRequest} {
		r = httptest.NewRequest("GET", "/api/patients/"+id, nil)
		r.AddCookie(clerk.cookie)
		r.Header.Set(ReasonHeader, strings.Repeat("%D8%A8", n)) // ب
		w = httptest.NewRecorder()
		clerk.h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%d encoded Arabic characters: %d", n, w.Code)
		}
	}
	// Bad encoding, or a refused character hidden in it, is refused.
	for _, bad := range []string{"100% sure", "a%E2%80%AEtxet", "line%0Aline"} {
		r = httptest.NewRequest("GET", "/api/patients/"+id, nil)
		r.AddCookie(clerk.cookie)
		r.Header.Set(ReasonHeader, bad)
		w = httptest.NewRecorder()
		clerk.h.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("reason %q: %d", bad, w.Code)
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

// Lists of patients are reads too: one line per list, with the count.
func TestListsAreLogged(t *testing.T) {
	n := whole(t)
	nurse := signIn(t, n, "nurse-1", staff.RoleIn{Role: "nurse", Department: "maternity"})
	surgeon := signIn(t, n, "surgeon-1", staff.RoleIn{Role: "nurse", Department: "surgery"})
	for _, c := range []struct {
		who  *client
		path string
		want string
	}{
		{nurse, "/api/requests?department=maternity&box=out", "requests of maternity, 0 listed (care: nurse in maternity)"},
		{nurse, "/api/stays?department=maternity", "stays of maternity, 0 listed (care: nurse in maternity)"},
		{nurse, "/api/beds", "beds, with the patients in them (care: nurse in maternity)"},
		{surgeon, "/api/rooms?department=surgery", "rooms of surgery, 0 listed (care: nurse in surgery)"},
	} {
		before := len(views(t, n))
		if code, body := c.who.do("GET", c.path, ""); code != 200 {
			t.Fatalf("%s: %d %s", c.path, code, body)
		}
		if got := views(t, n)[before:]; len(got) != 1 || got[0][1] != c.want {
			t.Errorf("%s: %v", c.path, got)
		}
	}
	n.trail.Close()
	if code, _ := nurse.do("GET", "/api/stays?department=maternity", ""); code != http.StatusServiceUnavailable {
		t.Errorf("list with no audit: %d", code)
	}
}
