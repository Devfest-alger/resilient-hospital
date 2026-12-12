package shared

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

// FHIR R4 formats, from the specification's data types page.
var (
	reID      = regexp.MustCompile(`^[A-Za-z0-9\-\.]{1,64}$`)
	reUUID    = regexp.MustCompile(`^urn:uuid:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	reInstant = regexp.MustCompile(`^([0-9]([0-9]([0-9][1-9]|[1-9]0)|[1-9]00)|[1-9]000)-(0[1-9]|1[0-2])-(0[1-9]|[1-2][0-9]|3[0-1])T([01][0-9]|2[0-3]):[0-5][0-9]:([0-5][0-9]|60)(\.[0-9]+)?(Z|(\+|-)((0[0-9]|1[0-3]):[0-5][0-9]|14:00))$`)
	reDate    = regexp.MustCompile(`^([0-9]([0-9]([0-9][1-9]|[1-9]0)|[1-9]00)|[1-9]000)(-(0[1-9]|1[0-2])(-(0[1-9]|[1-2][0-9]|3[0-1]))?)?$`)
)

// checkR4 fails t for each problem problemsR4 finds.
func checkR4(t *testing.T, raw []byte) map[string][]map[string]any {
	t.Helper()
	problems, byType := problemsR4(raw)
	for _, p := range problems {
		t.Errorf("FHIR: %s", p)
	}
	return byType
}

// problemsR4 checks the elements and cardinalities of FHIR R4 that the export
// uses, as the public validator would: required elements, value sets of the
// codes it fills, formats, references that resolve inside the bundle, and one
// Provenance for every other resource. It is not the public validator.
func problemsR4(raw []byte) (problems []string, byType map[string][]map[string]any) {
	var b map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&b); err != nil {
		return []string{"not JSON: " + err.Error()}, nil
	}
	fail := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	str := func(m map[string]any, k string) string { s, _ := m[k].(string); return s }
	list := func(m map[string]any, k string) []any { l, _ := m[k].([]any); return l }
	obj := func(v any) map[string]any { m, _ := v.(map[string]any); return m }
	if str(b, "resourceType") != "Bundle" || !reID.MatchString(str(b, "id")) {
		fail("bundle: resourceType %q id %q", b["resourceType"], b["id"])
	}
	if !slices.Contains([]string{"document", "message", "transaction", "transaction-response", "batch", "batch-response", "history", "searchset", "collection"}, str(b, "type")) {
		fail("Bundle.type %q", b["type"])
	}
	urls := map[string]map[string]any{}
	byType = map[string][]map[string]any{}
	for i, e := range list(b, "entry") {
		entry := obj(e)
		url := str(entry, "fullUrl")
		r := obj(entry["resource"])
		if !reUUID.MatchString(url) || urls[url] != nil || r == nil {
			fail("entry %d: fullUrl %q repeated, not a UUID, or no resource", i, url)
			continue
		}
		// bdl: a urn:uuid fullUrl and the resource's id agree.
		if "urn:uuid:"+str(r, "id") != url {
			fail("entry %d: id %q differs from fullUrl %q", i, r["id"], url)
		}
		for k := range entry {
			if k != "fullUrl" && k != "resource" {
				fail("entry %d: %q is not for a collection", i, k)
			}
		}
		urls[url] = r
		byType[str(r, "resourceType")] = append(byType[str(r, "resourceType")], r)
	}
	ref := func(where string, v any, want ...string) string {
		r := obj(v)
		if r == nil {
			fail("%s: no reference", where)
			return ""
		}
		if id := obj(r["identifier"]); id != nil {
			if str(id, "system") == "" || str(id, "value") == "" {
				fail("%s: identifier without system or value", where)
			}
			return ""
		}
		target := urls[str(r, "reference")]
		if target == nil || (len(want) > 0 && !slices.Contains(want, str(target, "resourceType"))) {
			fail("%s: %q does not resolve to %v in the bundle", where, r["reference"], want)
		}
		return str(r, "reference")
	}
	concept := func(where string, v any) {
		c := obj(v)
		if c == nil || (str(c, "text") == "" && len(list(c, "coding")) == 0) {
			fail("%s: empty CodeableConcept", where)
		}
		for _, x := range list(c, "coding") {
			if str(obj(x), "system") == "" || str(obj(x), "code") == "" {
				fail("%s: coding without system or code", where)
			}
		}
	}
	for _, p := range byType["Patient"] {
		if g := str(p, "gender"); g != "" && !slices.Contains([]string{"male", "female", "other", "unknown"}, g) {
			fail("Patient.gender %q", g)
		}
		if d := str(p, "birthDate"); d != "" && !reDate.MatchString(d) {
			fail("Patient.birthDate %q", d)
		}
	}
	for _, o := range byType["Observation"] {
		if !slices.Contains([]string{"registered", "preliminary", "final", "amended", "corrected", "cancelled", "entered-in-error", "unknown"}, str(o, "status")) {
			fail("Observation.status %q", o["status"])
		}
		concept("Observation.code", o["code"])
		ref("Observation.subject", o["subject"], "Patient")
		if i := str(o, "issued"); i != "" && !reInstant.MatchString(i) {
			fail("Observation.issued %q", i)
		}
		for _, c := range list(o, "category") {
			for _, x := range list(obj(c), "coding") {
				if str(obj(x), "system") == "http://terminology.hl7.org/CodeSystem/observation-category" && str(obj(x), "code") != "laboratory" {
					fail("Observation.category %v", x)
				}
			}
		}
		for _, c := range list(o, "component") {
			concept("Observation.component.code", obj(c)["code"])
			if str(obj(c), "valueString") == "" {
				fail("Observation.component without a value")
			}
		}
	}
	for _, d := range byType["DiagnosticReport"] {
		if !slices.Contains([]string{"registered", "partial", "preliminary", "final", "amended", "corrected", "appended", "cancelled", "entered-in-error", "unknown"}, str(d, "status")) {
			fail("DiagnosticReport.status %q", d["status"])
		}
		concept("DiagnosticReport.code", d["code"])
		ref("DiagnosticReport.subject", d["subject"], "Patient")
	}
	targeted := map[string]int{}
	for _, p := range byType["Provenance"] {
		if len(list(p, "target")) == 0 {
			fail("Provenance %s without target", p["id"])
		}
		for _, x := range list(p, "target") {
			targeted[ref("Provenance.target", x)]++
		}
		if !reInstant.MatchString(str(p, "recorded")) {
			fail("Provenance.recorded %q", p["recorded"])
		}
		if len(list(p, "agent")) == 0 {
			fail("Provenance %s without agent", p["id"])
		}
		for _, a := range list(p, "agent") {
			ref("Provenance.agent.who", obj(a)["who"])
			for _, x := range list(obj(obj(a)["type"]), "coding") {
				if str(obj(x), "system") != "http://terminology.hl7.org/CodeSystem/provenance-participant-type" ||
					!slices.Contains([]string{"enterer", "performer", "author", "verifier", "legal", "attester", "informant", "custodian", "assembler", "composer"}, str(obj(x), "code")) {
					fail("Provenance.agent.type %v", x)
				}
			}
		}
	}
	for url, r := range urls {
		if str(r, "resourceType") != "Provenance" && targeted[url] != 1 {
			fail("%s %s has %d Provenance, want 1", r["resourceType"], url, targeted[url])
		}
	}
	return problems, byType
}

// A file with every kind of entry: a released result, its correction, an
// imaging conclusion, a summary, and a result a partner made.
func richFile(t *testing.T, h map[string]*Files) string {
	t.Helper()
	ctx := t.Context()
	a := h["A"]
	file, r, err := a.Open(ctx, "doctor-1", Patient{NameFR: "Amina Invented", Sex: "F", BirthDate: "1997-05-02"}, "109970502000001")
	accepted(t)(r, err)
	first := accepted(t)(a.Share(ctx, file, "doctor-1", "lab", "", hospital.LabResult{Values: []hospital.LabValue{{Test: "haemoglobin", Value: "7.9", Unit: "g/dL"}}}, nil))
	accepted(t)(a.Share(ctx, file, "doctor-2", "lab", "", hospital.LabResult{Values: []hospital.LabValue{{Test: "haemoglobin", Value: "8.1", Unit: "g/dL"}}}, []string{first.EntryID}))
	accepted(t)(a.Share(ctx, file, "doctor-1", "imaging", "", hospital.SharedReport{Conclusion: "invented: no retained placenta", ReleasedAt: "2026-12-11T09:00:00Z"}, nil))
	accepted(t)(a.Share(ctx, file, "doctor-1", "summary", "invented: blood group O+, no known allergy", nil, nil))
	accepted(t)(a.Share(ctx, file, "doctor-1", "lab", "Made by L1, accepted by doctor-2",
		map[string]any{"made_by": "L1", "accepted_by": "doctor-2", "values": []map[string]string{{"test": "ferritin", "value": "9", "unit": "ng/mL"}}}, nil))
	accepted(t)(a.Grant(ctx, file, "doctor-1", "B"))
	return file
}

// Done when: the export is a FHIR R4 bundle where every entry has its
// Provenance, and the same file gives the same bytes.
func TestTheFHIRExportHasAProvenancePerEntry(t *testing.T) {
	_, h := network(t)
	file := richFile(t, h)
	all := entriesOf(t)(h["A"].Read(t.Context(), file))
	raw, err := FHIR(file, all)
	if err != nil {
		t.Fatal(err)
	}
	got := checkR4(t, raw)
	// To run the public validator on this synthetic bundle:
	// FHIR_OUT=$PWD/bundle.json go test -run TestTheFHIRExportHasAProvenancePerEntry ./internal/network/shared/
	if out := os.Getenv("FHIR_OUT"); out != "" {
		if err := os.WriteFile(out, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Patient; the corrected result, the imaging report, the summary and the
	// partner's result; never the replaced version or the access entries.
	if len(got["Patient"]) != 1 || len(got["Observation"]) != 3 || len(got["DiagnosticReport"]) != 1 || len(got["Provenance"]) != 5 {
		t.Fatalf("%d patients, %d observations, %d reports, %d provenances\n%s",
			len(got["Patient"]), len(got["Observation"]), len(got["DiagnosticReport"]), len(got["Provenance"]), raw)
	}
	for _, want := range []string{`"amended"`, `"8.1 g/dL"`, `"invented: no retained placenta"`, `"performer"`, `"verifier"`, `"L1"`, `"doctor-2"`, `"female"`, `"1997-05-02"`} {
		if !bytes.Contains(raw, []byte(want)) {
			t.Errorf("missing %s", want)
		}
	}
	if bytes.Contains(raw, []byte(`"7.9 g/dL"`)) {
		t.Error("the replaced value was exported")
	}

	again, err := FHIR(file, entriesOf(t)(h["A"].Read(t.Context(), file)))
	if err != nil || !bytes.Equal(again, raw) {
		t.Errorf("not the same bytes twice: %v", err)
	}
	fromB, err := FHIR(file, entriesOf(t)(h["B"].Read(t.Context(), file)))
	if err != nil || !bytes.Equal(fromB, raw) {
		t.Errorf("B exports other bytes: %v\n%s", err, fromB)
	}
	t.Logf("%d bytes, %d resources", len(raw), len(got["Patient"])+len(got["Observation"])+len(got["DiagnosticReport"])+len(got["Provenance"]))
}

// The checker itself finds what the validator would: it is not a test that
// passes on anything.
func TestTheR4CheckFindsMistakes(t *testing.T) {
	_, h := network(t)
	file := richFile(t, h)
	raw, err := FHIR(file, entriesOf(t)(h["A"].Read(t.Context(), file)))
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string][2]string{
		"no Provenance target": {`"target":[`, `"targetX":[`},
		"a status not in R4":   {`"status":"final"`, `"status":"done"`},
		"no recorded time":     {`"recorded":"`, `"recordedX":"`},
		"a wrong Bundle type":  {`"type":"collection"`, `"type":"list"`},
		"a bad gender":         {`"gender":"female"`, `"gender":"F"`},
	} {
		if !bytes.Contains(raw, []byte(change[0])) {
			t.Fatalf("%s: %s not found", name, change[0])
		}
		broken := bytes.Replace(raw, []byte(change[0]), []byte(change[1]), 1)
		if problems, _ := problemsR4(broken); len(problems) == 0 {
			t.Errorf("%s: not found by the check", name)
		}
	}
}

// Done when: only an authorized person exports, with a reason, and the
// export is recorded.
func TestOnlyAnAuthorizedPersonExports(t *testing.T) {
	ctx := context.Background()
	_, h := network(t)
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
	mux := http.NewServeMux()
	n.Staff.Routes(mux)
	(&Server{Files: h["A"], DB: n.DB, Staff: n.Staff, Hospital: n.Hospital, Audit: n.Audit}).Routes(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	p, err := n.Hospital.Register(ctx, "doctor-1", hospital.Identity{NameFR: "Amina Invented", Sex: "F", BirthDate: "1997-05-02", NIN: "109970502000001"})
	if err != nil {
		t.Fatal(err)
	}
	doctor := signIn(t, srv.URL, "doctor-1", "doctor invented 1")
	admin := signIn(t, srv.URL, "admin-001", "admin invented 1")
	if status, out := doctor.call(http.MethodPost, "/api/shared/"+p.ID+"/entries", ShareIn{Type: "summary", Text: "invented summary"}); status != http.StatusOK {
		t.Fatalf("share: %d %v", status, out)
	}
	get := func(s screen, reason string) (int, string, []byte) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/shared/"+p.ID+"/fhir", nil)
		if reason != "" {
			req.Header.Set(hospital.ReasonHeader, reason)
		}
		res, err := s.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, res.Header.Get("Content-Type"), body
	}
	if status, _, _ := get(admin, "invented"); status != http.StatusForbidden {
		t.Errorf("the administrator exported: %d", status)
	}
	if status, _, _ := get(doctor, ""); status != http.StatusBadRequest {
		t.Errorf("no reason: %d", status)
	}
	// In the address it is ignored: it would land in logs and history.
	if res, err := doctor.client.Get(srv.URL + "/api/shared/" + p.ID + "/fhir?reason=invented"); err != nil || res.StatusCode != http.StatusBadRequest {
		t.Errorf("reason in the address: %v %v", res.StatusCode, err)
	}
	status, kind, body := get(doctor, "invented transfer")
	if status != http.StatusOK || kind != "application/fhir+json" {
		t.Fatalf("export: %d %s %s", status, kind, body)
	}
	got := checkR4(t, body)
	if len(got["Observation"]) != 1 || len(got["Provenance"]) != 2 {
		t.Errorf("%s", body)
	}

	db, err := sql.Open("sqlite", filepath.Join(data, node.AuditFile))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	count := func(decision string) (n int) {
		db.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action = 'export' AND patient = ? AND decision = ?`, p.ID, decision).Scan(&n)
		return
	}
	if count("allowed") != 1 || count("denied") != 2 { // no reason; a reason only in the address
		t.Errorf("export lines: %d allowed, %d denied", count("allowed"), count("denied"))
	}
}

func TestFHIRRejectsMalformedClinicalDetails(t *testing.T) {
	_, h := network(t)
	file := richFile(t, h)
	all := entriesOf(t)(h["A"].Read(t.Context(), file))
	for i := range all {
		if all[i].Type == "lab" {
			all[i].Details = map[string]any{"values": "not clinical values"}
		}
	}
	if raw, err := FHIR(file, all); err == nil || raw != nil {
		t.Fatalf("malformed clinical data exported: %s, %v", raw, err)
	}
}

func TestFHIRDoesNotExportUnacceptedOrUnreadableEntries(t *testing.T) {
	_, h := network(t)
	file := richFile(t, h)
	all := entriesOf(t)(h["A"].Read(t.Context(), file))
	for _, answer := range []string{"rejected", "to_check", "accepted"} {
		e := all[len(all)-2]
		e.EntryID = "secret-" + answer
		e.Type = "remark"
		e.Text = "DO-NOT-EXPORT-" + answer
		e.Answer = answer
		e.Readable = answer != "accepted"
		all = append(all, e)
	}
	raw, err := FHIR(file, all)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("DO-NOT-EXPORT")) {
		t.Fatal("exported an unaccepted or unreadable entry")
	}
}
