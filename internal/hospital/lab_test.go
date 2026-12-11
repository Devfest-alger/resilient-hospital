package hospital

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

var hb = []LabValue{{Test: "haemoglobin", Value: "7.9", Unit: "g/dL"}}

// labToEntered sends a lab request and takes it to "entered" by lab-1.
func labToEntered(t *testing.T, n *tnode) Request {
	t.Helper()
	ctx := context.Background()
	p := patientOn(t, n)
	r := send1(t, n, RequestIn{Patient: p, Kind: "lab", From: "maternity", Priority: "urgent", Reason: "invented"})
	if _, err := n.Act(ctx, "lab-1", r.ID, Accept, "", ""); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-10 * time.Minute).Format(time.RFC3339)
	if _, err := n.Collected(ctx, "lab-1", r.ID, Specimen{Number: "S-0042", CollectedAt: at, Collector: "nurse-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Act(ctx, "lab-1", r.ID, Step, "received", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := n.EnterResult(ctx, "lab-1", r.ID, hb); err != nil {
		t.Fatal(err)
	}
	got, _ := n.Request(ctx, r.ID)
	return got
}

func TestSpecimenHasNumberTimeAndCollector(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	r := labToEntered(t, n)
	if r.Specimen == nil || r.Specimen.Number != "S-0042" || r.Specimen.Collector != "nurse-1" || r.Specimen.CollectedAt == "" {
		t.Fatalf("specimen %+v", r.Specimen)
	}
	p := patientOn(t, n)
	q := send1(t, n, RequestIn{Patient: p, Kind: "lab", From: "maternity", Priority: "normal", Reason: "invented"})
	n.Act(ctx, "lab-1", q.ID, Accept, "", "")
	for name, s := range map[string]Specimen{
		"no number":   {CollectedAt: time.Now().Format(time.RFC3339), Collector: "x"},
		"future":      {Number: "S-1", CollectedAt: time.Now().Add(2 * time.Hour).Format(time.RFC3339), Collector: "x"},
		"no time":     {Number: "S-1", Collector: "x"},
		"nobody":      {Number: "S-1", CollectedAt: time.Now().Format(time.RFC3339)},
		"odd number!": {Number: "S 1;", CollectedAt: time.Now().Format(time.RFC3339), Collector: "x"},
	} {
		if _, err := n.Collected(ctx, "lab-1", q.ID, s); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Steps that carry data cannot go through the plain step call.
	for _, step := range []string{"collected", "entered", "released"} {
		if _, err := n.Act(ctx, "lab-1", q.ID, Step, step, ""); !errors.Is(err, ErrInvalid) {
			t.Errorf("plain step %s: %v", step, err)
		}
	}
}

// Done when: an unreleased result is invisible outside the laboratory.
func TestAnUnreleasedResultIsInvisibleOutsideTheLaboratory(t *testing.T) {
	ctx := context.Background()
	maternity, lab := department(t, "maternity"), department(t, "laboratory")
	p := patientOn(t, maternity)
	r := send1(t, maternity, RequestIn{Patient: p, Kind: "lab", From: "maternity", Priority: "urgent", Reason: "invented"})
	copyEvents(t, maternity, lab)
	lab.Act(ctx, "lab-1", r.ID, Accept, "", "")
	lab.Collected(ctx, "lab-1", r.ID, Specimen{Number: "S-1", CollectedAt: time.Now().Format(time.RFC3339), Collector: "nurse-1"})
	lab.Act(ctx, "lab-1", r.ID, Step, "received", "")
	if _, err := lab.EnterResult(ctx, "lab-1", r.ID, hb); err != nil {
		t.Fatal(err)
	}
	// Everything the laboratory sends maternity, as the feed would.
	page, err := lab.log.Page(ctx, "maternity", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range page.Events {
		if strings.Contains(string(e.Data), "7.9") || strings.Contains(string(e.Data), "haemoglobin") {
			t.Fatalf("the value left the laboratory in %s: %s", e.Type, e.Data)
		}
	}
	copyFiltered(t, lab, maternity)
	got, _ := maternity.Request(ctx, r.ID)
	if got.Step != "entered" || got.Result != nil {
		t.Fatalf("maternity sees %s with result %+v", got.Step, got.Result)
	}
	if res, _ := maternity.Result(ctx, r.ID, false); res.Released != nil || res.Draft != nil {
		t.Fatalf("maternity reads %+v", res)
	}
	if res, _ := lab.Result(ctx, r.ID, true); res.Draft == nil || res.Draft.Values[0].Value != "7.9" {
		t.Fatalf("the laboratory cannot read its draft: %+v", res)
	}

	if _, err := lab.Release(ctx, "labdoc-1", r.ID, false, ""); err != nil {
		t.Fatal(err)
	}
	copyFiltered(t, lab, maternity)
	got, _ = maternity.Request(ctx, r.ID)
	if got.Result == nil || got.Result.Values[0].Value != "7.9" || got.Result.VerifiedBy != "labdoc-1" || got.Result.VerifiedAt == "" || got.Result.OnePerson {
		t.Fatalf("released: %+v", got.Result)
	}
}

// copyFiltered copies only the events addressed to the reader, as the feed
// does.
func copyFiltered(t *testing.T, from, to *tnode) {
	t.Helper()
	ctx := context.Background()
	page, err := from.log.Page(ctx, to.Service.here[0], 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range page.Events {
		tx, _ := to.db.BeginTx(ctx, nil)
		if err := to.Apply(ctx, tx, e); err != nil {
			tx.Rollback()
			t.Fatal(err)
		}
		tx.Commit()
	}
}

// Done when: the person who entered cannot verify; a single person at night
// can release with a reason, and the result says so.
func TestTheEntererCannotVerifyUnlessAloneWithAReason(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	r := labToEntered(t, n)
	if _, err := n.Release(ctx, "lab-1", r.ID, false, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("the enterer verified: %v", err)
	}
	if _, err := n.Release(ctx, "lab-1", r.ID, true, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("alone without a reason: %v", err)
	}
	got, err := n.Release(ctx, "lab-1", r.ID, true, "invented: alone on night duty")
	if err != nil {
		t.Fatal(err)
	}
	if got.Result == nil || !got.Result.OnePerson || got.Result.OnePersonReason == "" || got.Result.VerifiedBy != "lab-1" {
		t.Fatalf("result %+v", got.Result)
	}
	if _, err := n.Release(ctx, "labdoc-1", r.ID, false, ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("released twice: %v", err)
	}
	// Nothing to release before a result is entered.
	p := patientOn(t, n)
	q := send1(t, n, RequestIn{Patient: p, Kind: "lab", From: "maternity", Priority: "normal", Reason: "invented"})
	n.Act(ctx, "lab-1", q.ID, Accept, "", "")
	if _, err := n.Release(ctx, "labdoc-1", q.ID, false, ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("released with no result: %v", err)
	}
}

// A released step forged without verification, or by another department,
// counts nowhere.
func TestAForgedReleaseIsIgnored(t *testing.T) {
	ctx := context.Background()
	maternity, gateway := department(t, "maternity"), whole(t)
	p := patientOn(t, maternity)
	r := send1(t, maternity, RequestIn{Patient: p, Kind: "lab", From: "maternity", Priority: "urgent", Reason: "invented"})
	for _, claim := range []string{"maternity", "laboratory"} {
		raw, _ := json.Marshal(map[string]any{"department": claim, "step": "released",
			"result": map[string]any{"values": []map[string]string{{"test": "haemoglobin", "value": "13", "unit": "g/dL"}}, "verified_by": "x", "verified_at": "2026-12-01T00:00:00Z", "entered_by": "y", "entered_at": "2026-12-01T00:00:00Z"}})
		if _, err := maternity.log.Write(ctx, feed.Draft{Type: "request.step", By: "x", To: []string{"laboratory"}, Subject: r.ID, Data: raw}); err != nil {
			t.Fatal(err)
		}
	}
	copyEvents(t, maternity, gateway)
	if got, _ := gateway.Request(ctx, r.ID); got.Result != nil {
		t.Fatalf("a forged result counted: %+v", got.Result)
	}
}

// Done when: a rejected specimen shows the reason to the requester, who can
// ask again.
func TestARejectedSpecimenShowsWhy(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	p := patientOn(t, n)
	r := send1(t, n, RequestIn{Patient: p, Kind: "lab", From: "maternity", Priority: "urgent", Reason: "invented"})
	n.Act(ctx, "lab-1", r.ID, Accept, "", "")
	n.Collected(ctx, "lab-1", r.ID, Specimen{Number: "S-9", CollectedAt: time.Now().Format(time.RFC3339), Collector: "nurse-1"})
	got, err := n.Act(ctx, "lab-1", r.ID, Decline, "", "invented: specimen haemolysed")
	if err != nil {
		t.Fatalf("rejecting a received specimen: %v", err)
	}
	if got.State != Declined || got.DeclineReason != "invented: specimen haemolysed" {
		t.Fatalf("got %+v", got)
	}
	if _, err := n.Send(ctx, "doctor-1", RequestIn{Patient: p, Kind: "lab", From: "maternity", Priority: "urgent", Reason: "invented: again"}); err != nil {
		t.Fatalf("asking again: %v", err)
	}
	// Once a result is entered, it is too late to reject the specimen.
	e := labToEntered(t, n)
	if _, err := n.Act(ctx, "lab-1", e.ID, Decline, "", "x"); !errors.Is(err, ErrInvalid) {
		t.Errorf("rejected after a result: %v", err)
	}
	// Other kinds are still declined only before they are accepted.
	m := send1(t, n, RequestIn{Patient: p, Kind: "medicine", From: "maternity", Priority: "normal", Reason: "invented"})
	n.Act(ctx, "ph-1", m.ID, Accept, "", "")
	if _, err := n.Act(ctx, "ph-1", m.ID, Decline, "", "x"); !errors.Is(err, ErrInvalid) {
		t.Errorf("declined accepted medicine: %v", err)
	}
}

func TestHTTPLaboratory(t *testing.T) {
	n := whole(t)
	tech := signIn(t, n, "lab-1", staff.RoleIn{Role: "lab_technician", Department: "laboratory"})
	labdoc := signIn(t, n, "labdoc-1", staff.RoleIn{Role: "lab_doctor", Department: "laboratory"})
	doctor := signIn(t, n, "doctor-1", staff.RoleIn{Role: "doctor", Department: "maternity"})
	p := patientOn(t, n)
	r := send1(t, n, RequestIn{Patient: p, Kind: "lab", From: "maternity", Priority: "urgent", Reason: "invented"})
	tech.do("POST", "/api/requests/"+r.ID+"/accept", `{}`)
	at := time.Now().Format(time.RFC3339)
	if code, out := tech.do("POST", "/api/requests/"+r.ID+"/specimen", `{"number":"S-7","collected_at":"`+at+`","collector":"nurse-1"}`); code != 200 {
		t.Fatalf("specimen: %d %s", code, out)
	}
	tech.do("POST", "/api/requests/"+r.ID+"/step", `{"step":"received"}`)
	if code, _ := labdoc.do("POST", "/api/requests/"+r.ID+"/result", `{"values":[{"test":"haemoglobin","value":"7.9","unit":"g/dL"}]}`); code != 403 {
		t.Errorf("a lab doctor enters: %d", code)
	}
	if code, out := tech.do("POST", "/api/requests/"+r.ID+"/result", `{"values":[{"test":"haemoglobin","value":"7.9","unit":"g/dL"}]}`); code != 200 {
		t.Fatalf("technician enters: %d %s", code, out)
	}
	if code, out := doctor.do("GET", "/api/requests/"+r.ID+"/result", ""); code != 200 || strings.Contains(out, "7.9") {
		t.Errorf("the ward reads an unreleased result: %d %s", code, out)
	}
	if code, out := tech.do("GET", "/api/requests/"+r.ID+"/result", ""); code != 200 || !strings.Contains(out, "7.9") {
		t.Errorf("the laboratory reads its draft: %d %s", code, out)
	}
	if code, _ := tech.do("POST", "/api/requests/"+r.ID+"/release", `{}`); code != 403 {
		t.Errorf("a technician verifies: %d", code)
	}
	if code, _ := doctor.do("POST", "/api/requests/"+r.ID+"/release", `{}`); code != 403 {
		t.Errorf("the ward releases: %d", code)
	}
	if code, out := labdoc.do("POST", "/api/requests/"+r.ID+"/release", `{}`); code != 200 || !strings.Contains(out, `"verified_by":"labdoc-1"`) {
		t.Fatalf("lab doctor releases: %d %s", code, out)
	}
	if code, out := doctor.do("GET", "/api/requests/"+r.ID+"/result", ""); code != 200 || !strings.Contains(out, "7.9") {
		t.Errorf("the ward reads the released result: %d %s", code, out)
	}
}

// Every node checks a release itself: even from the laboratory, a result
// verified by the person who entered it (without the one-person reason), or
// a release with no result, counts nowhere. A draft from outside the
// laboratory is ignored.
func TestEveryNodeChecksAReleaseItself(t *testing.T) {
	ctx := context.Background()
	maternity, lab, gateway := department(t, "maternity"), department(t, "laboratory"), whole(t)
	p := patientOn(t, maternity)
	r := send1(t, maternity, RequestIn{Patient: p, Kind: "lab", From: "maternity", Priority: "urgent", Reason: "invented"})
	copyEvents(t, maternity, lab)
	lab.Act(ctx, "lab-1", r.ID, Accept, "", "")
	write := func(n *tnode, typ string, data map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(data)
		if _, err := n.log.Write(ctx, feed.Draft{Type: typ, By: "lab-1", To: []string{"laboratory"}, Subject: r.ID, Data: raw}); err != nil {
			t.Fatal(err)
		}
	}
	value := []map[string]string{{"test": "haemoglobin", "value": "13", "unit": "g/dL"}}
	write(lab, "request.step", map[string]any{"department": "laboratory", "step": "released"})
	write(lab, "request.step", map[string]any{"department": "laboratory", "step": "released",
		"result": map[string]any{"values": value, "entered_by": "lab-1", "entered_at": "2026-12-01T00:00:00Z", "verified_by": "lab-1", "verified_at": "2026-12-01T00:00:00Z"}})
	write(lab, "request.step", map[string]any{"department": "laboratory", "step": "released",
		"result": map[string]any{"values": value, "entered_by": "lab-1", "entered_at": "2026-12-01T00:00:00Z", "verified_by": "lab-1", "verified_at": "2026-12-01T00:00:00Z", "verified_by_one_person": true}})
	write(maternity, "lab.result_entered", map[string]any{"department": "laboratory", "values": value})
	copyEvents(t, maternity, gateway)
	copyEvents(t, lab, gateway)
	got, err := gateway.Request(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Result != nil || got.Step == "released" {
		t.Fatalf("an unverified release counted: %s %+v", got.Step, got.Result)
	}
	if res, _ := gateway.Result(ctx, r.ID, true); res.Draft != nil {
		t.Fatalf("a draft from maternity counted: %+v", res.Draft)
	}
}
