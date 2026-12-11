package hospital

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

func openStay(t *testing.T, n *tnode, patient, dept string) Stay {
	t.Helper()
	s, err := n.Admit(context.Background(), "clerk-1", StayIn{Patient: patient, Reason: "invented: labour", Department: dept, By: "admission"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestOneOpenStayPerPatient(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	p := patientOn(t, n)
	s := openStay(t, n, p, "maternity")
	if s.Responsible != "maternity" || !s.Open || s.Reason == "" || s.OpenedAt == "" {
		t.Fatalf("got %+v", s)
	}
	if _, err := n.Admit(ctx, "clerk-1", StayIn{Patient: p, Reason: "again", Department: "surgery", By: "admission"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a second open stay: %v", err)
	}
	for name, in := range map[string]StayIn{
		"no reason":       {Patient: p, Department: "surgery", By: "admission"},
		"unknown patient": {Patient: "nobody", Reason: "x", Department: "surgery", By: "admission"},
		"no such team":    {Patient: p, Reason: "x", Department: "kitchen", By: "admission"},
	} {
		if _, err := n.Admit(ctx, "clerk-1", in); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := n.Discharge(ctx, "doctor-1", s.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Admit(ctx, "clerk-1", StayIn{Patient: p, Reason: "invented: back", Department: "surgery", By: "admission"}); err != nil {
		t.Fatalf("after discharge: %v", err)
	}
}

func TestOnlyAdmissionOrTheTeamItselfOpensAStay(t *testing.T) {
	maternity := department(t, "maternity")
	p := patientOn(t, maternity)
	// The emergency opens a stay for itself, never for another team.
	if _, err := maternity.Admit(context.Background(), "midwife-1", StayIn{Patient: p, Reason: "invented", Department: "maternity", By: "maternity"}); err != nil {
		t.Fatal(err)
	}
	q := patientOn(t, maternity)
	if _, err := maternity.Admit(context.Background(), "midwife-1", StayIn{Patient: q, Reason: "invented", Department: "surgery", By: "maternity"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("maternity opened a stay for surgery: %v", err)
	}
}

func TestBedsBelongToOneDepartment(t *testing.T) {
	ctx := context.Background()
	maternity, pharmacy, gateway := department(t, "maternity"), department(t, "pharmacy"), whole(t)
	b, err := maternity.AddBed(ctx, "nurse-1", "maternity", "01")
	if err != nil || b.ID != "maternity-01" || b.State != BedFree {
		t.Fatalf("%+v %v", b, err)
	}
	if _, err := maternity.AddBed(ctx, "nurse-1", "maternity", "01"); !errors.Is(err, ErrInvalid) {
		t.Errorf("the same bed twice: %v", err)
	}
	if _, err := pharmacy.AddBed(ctx, "ph-1", "maternity", "02"); !errors.Is(err, ErrNotHere) {
		t.Errorf("the pharmacy added a maternity bed: %v", err)
	}
	p := patientOn(t, maternity)
	s, err := maternity.Admit(ctx, "midwife-1", StayIn{Patient: p, Reason: "invented", Department: "maternity", By: "maternity"})
	if err != nil {
		t.Fatal(err)
	}
	if b, err = maternity.Assign(ctx, "nurse-1", "maternity-01", s.ID); err != nil || b.State != BedUsed || b.Patient != p {
		t.Fatalf("assign: %+v %v", b, err)
	}
	q := patientOn(t, maternity)
	s2, _ := maternity.Admit(ctx, "midwife-1", StayIn{Patient: q, Reason: "invented", Department: "maternity", By: "maternity"})
	if _, err := maternity.Assign(ctx, "nurse-1", "maternity-01", s2.ID); !errors.Is(err, ErrInvalid) {
		t.Errorf("a used bed given again: %v", err)
	}
	if _, err := maternity.SetBed(ctx, "nurse-1", "maternity-01", BedFree); !errors.Is(err, ErrInvalid) {
		t.Errorf("a used bed freed without releasing: %v", err)
	}
	// The pharmacy forges maternity's bed events: in its own name, and in
	// maternity's.
	for _, claim := range []string{"pharmacy", "maternity"} {
		raw, _ := json.Marshal(map[string]string{"department": claim, "state": "closed"})
		if _, err := pharmacy.log.Write(ctx, feed.Draft{Type: "bed.state", By: "x", To: []string{"maternity"}, Subject: "maternity-01", Data: raw}); err != nil {
			t.Fatal(err)
		}
	}
	copyEvents(t, maternity, gateway)
	copyEvents(t, pharmacy, gateway)
	beds, err := gateway.Beds(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(beds.Beds) != 1 || beds.Beds[0].State != BedUsed || beds.Beds[0].Patient != p {
		t.Fatalf("a forged bed event counted: %+v", beds.Beds)
	}
}

func TestHandoverKeepsTheSenderResponsibleUntilAccepted(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	p := patientOn(t, n)
	s := openStay(t, n, p, "maternity")
	h := send1(t, n, RequestIn{Patient: p, Kind: "handover", From: "maternity", To: "surgery", Priority: "normal", Reason: "invented: caesarean"})
	if got, _ := n.Stay(ctx, s.ID); got.Responsible != "maternity" {
		t.Fatalf("responsible before acceptance: %s", got.Responsible)
	}
	if _, err := n.Act(ctx, "sur-1", h.ID, Decline, "", "invented: no bed"); err != nil {
		t.Fatal(err)
	}
	got, _ := n.Stay(ctx, s.ID)
	if got.Responsible != "maternity" {
		t.Fatalf("responsible after a refusal: %s", got.Responsible)
	}
	if r, _ := n.Request(ctx, h.ID); r.DeclineReason != "invented: no bed" {
		t.Errorf("the sender does not see why: %+v", r)
	}
	h2 := send1(t, n, RequestIn{Patient: p, Kind: "handover", From: "maternity", To: "surgery", Priority: "normal", Reason: "invented"})
	if _, err := n.Act(ctx, "sur-1", h2.ID, Accept, "", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ = n.Stay(ctx, s.ID); got.Responsible != "surgery" {
		t.Fatalf("responsible after acceptance: %s", got.Responsible)
	}
	// A handover from a team that is not responsible changes nothing.
	h3 := send1(t, n, RequestIn{Patient: p, Kind: "handover", From: "radiology", To: "maternity", Priority: "normal", Reason: "invented"})
	n.Act(ctx, "mat-1", h3.ID, Accept, "", "")
	if got, _ = n.Stay(ctx, s.ID); got.Responsible != "surgery" {
		t.Fatalf("a team that was not responsible handed over: %s", got.Responsible)
	}
}

func TestDischargeAsksForADecisionOnEachOpenRequest(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	p := patientOn(t, n)
	s := openStay(t, n, p, "maternity")
	n.AddBed(ctx, "nurse-1", "maternity", "01")
	if _, err := n.Assign(ctx, "nurse-1", "maternity-01", s.ID); err != nil {
		t.Fatal(err)
	}
	lab := send1(t, n, RequestIn{Patient: p, Kind: "lab", From: "maternity", Priority: "normal", Reason: "invented"})
	med := send1(t, n, RequestIn{Patient: p, Kind: "medicine", From: "maternity", Priority: "normal", Reason: "invented"})

	_, err := n.Discharge(ctx, "doctor-1", s.ID, nil)
	var open *OpenRequestsError
	if !errors.As(err, &open) || len(open.Requests) != 2 {
		t.Fatalf("no decision asked: %v", err)
	}
	for _, r := range open.Requests {
		if !r.Received {
			t.Errorf("%s is listed as not received", r.ID)
		}
	}
	if _, err := n.Discharge(ctx, "doctor-1", s.ID, map[string]string{lab.ID: "cancel"}); !errors.As(err, &open) || len(open.Requests) != 1 {
		t.Fatalf("one decision missing: %v", err)
	}
	if got, _ := n.Stay(ctx, s.ID); !got.Open {
		t.Fatal("discharged while a decision was missing")
	}
	if _, err := n.Discharge(ctx, "doctor-1", s.ID, map[string]string{lab.ID: "cancel", med.ID: "maybe"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an unknown decision: %v", err)
	}
	got, err := n.Discharge(ctx, "doctor-1", s.ID, map[string]string{lab.ID: "cancel", med.ID: "keep"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Open || got.ClosedAt == "" {
		t.Fatalf("still open: %+v", got)
	}
	if r, _ := n.Request(ctx, lab.ID); r.State != Cancelled {
		t.Errorf("cancel decision: %s", r.State)
	}
	if r, _ := n.Request(ctx, med.ID); r.State != Requested {
		t.Errorf("keep decision: %s", r.State)
	}
	beds, _ := n.Beds(ctx)
	if beds.Beds[0].State != BedToClean || beds.Beds[0].Patient != "" {
		t.Errorf("the bed after discharge: %+v", beds.Beds[0])
	}
	if b, err := n.SetBed(ctx, "nurse-1", "maternity-01", BedFree); err != nil || b.State != BedFree {
		t.Errorf("cleaned: %+v %v", b, err)
	}
}

func TestOnlyTheResponsibleTeamDischarges(t *testing.T) {
	ctx := context.Background()
	admission, surgery := department(t, "admission"), department(t, "surgery")
	p, _ := admission.Register(ctx, "clerk-1", amina)
	s := openStay(t, admission, p.ID, "maternity")
	copyEvents(t, admission, surgery)
	if _, err := surgery.Discharge(ctx, "doctor-1", s.ID, nil); !errors.Is(err, ErrNotHere) {
		t.Fatalf("surgery discharged maternity's patient: %v", err)
	}
	// A forged discharge from surgery is ignored.
	raw, _ := json.Marshal(map[string]string{"department": "surgery"})
	if _, err := surgery.log.Write(ctx, feed.Draft{Type: "stay.closed", By: "x", To: []string{"admission"}, Subject: s.ID, Data: raw}); err != nil {
		t.Fatal(err)
	}
	copyEvents(t, surgery, admission)
	if got, _ := admission.Stay(ctx, s.ID); !got.Open {
		t.Fatal("a team that was never responsible closed the stay")
	}
}

func TestHTTPStaysAndBeds(t *testing.T) {
	n := whole(t)
	clerk := signIn(t, n, "clerk-1", staff.RoleIn{Role: "admission_clerk", Department: "admission"})
	nurse := signIn(t, n, "nurse-1", staff.RoleIn{Role: "nurse", Department: "maternity"})
	doctor := signIn(t, n, "doctor-1", staff.RoleIn{Role: "doctor", Department: "maternity"})
	surgeon := signIn(t, n, "sur-1", staff.RoleIn{Role: "doctor", Department: "surgery"})
	pharmacist := signIn(t, n, "pharma-1", staff.RoleIn{Role: "pharmacist", Department: "pharmacy"})
	p := patientOn(t, n)

	if code, _ := pharmacist.do("POST", "/api/stays", `{"patient":"`+p+`","reason":"x","department":"maternity"}`); code != 403 {
		t.Errorf("pharmacist admits: %d", code)
	}
	if code, _ := nurse.do("POST", "/api/stays", `{"patient":"`+p+`","reason":"x","department":"surgery"}`); code != 400 {
		t.Errorf("maternity admits to surgery: %d", code)
	}
	code, body := clerk.do("POST", "/api/stays", `{"patient":"`+p+`","reason":"invented","department":"maternity"}`)
	if code != 200 {
		t.Fatalf("clerk admits: %d %s", code, body)
	}
	var st struct{ Data Stay }
	json.Unmarshal([]byte(body), &st)

	if code, _ := pharmacist.do("POST", "/api/beds", `{"department":"maternity","label":"01"}`); code != 403 {
		t.Errorf("pharmacist adds a maternity bed: %d", code)
	}
	if code, body := nurse.do("POST", "/api/beds", `{"department":"maternity","label":"01"}`); code != 200 {
		t.Fatalf("nurse adds a bed: %d %s", code, body)
	}
	if code, _ := surgeon.do("POST", "/api/beds/maternity-01/assign", `{"stay":"`+st.Data.ID+`"}`); code != 403 {
		t.Errorf("surgery assigns a maternity bed: %d", code)
	}
	if code, body := nurse.do("POST", "/api/beds/maternity-01/assign", `{"stay":"`+st.Data.ID+`"}`); code != 200 || !strings.Contains(body, `"state":"used"`) {
		t.Errorf("nurse assigns: %d %s", code, body)
	}
	if code, body := pharmacist.do("GET", "/api/beds", ""); code != 200 || !strings.Contains(body, `"last_heard"`) || !strings.Contains(body, "maternity-01") {
		t.Errorf("bed overview: %d %s", code, body)
	}
	if code, _ := nurse.do("POST", "/api/stays/"+st.Data.ID+"/discharge", `{}`); code != 403 {
		t.Errorf("a nurse discharges: %d", code)
	}
	if code, _ := surgeon.do("POST", "/api/stays/"+st.Data.ID+"/discharge", `{}`); code != 403 {
		t.Errorf("another team's doctor discharges: %d", code)
	}
	if code, body := doctor.do("POST", "/api/stays/"+st.Data.ID+"/discharge", `{"decisions":{}}`); code != 200 || !strings.Contains(body, `"open":false`) {
		t.Errorf("the responsible doctor discharges: %d %s", code, body)
	}
}

func TestAForgedAdmissionIsIgnored(t *testing.T) {
	ctx := context.Background()
	pharmacy, gateway := department(t, "pharmacy"), whole(t)
	p := patientOn(t, gateway)
	// The pharmacy opens a stay in maternity's name: only admission or
	// maternity itself may.
	raw, _ := json.Marshal(map[string]string{"department": "pharmacy", "patient": p, "reason": "forged", "responsible": "maternity"})
	if _, err := pharmacy.log.Write(ctx, feed.Draft{Type: "stay.opened", By: "x", To: []string{"maternity"}, Subject: "S-FORGED", Data: raw}); err != nil {
		t.Fatal(err)
	}
	copyEvents(t, pharmacy, gateway)
	if _, err := gateway.Stay(ctx, "S-FORGED"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a forged admission counted: %v", err)
	}
	if got, _ := gateway.Stays(ctx, "maternity"); len(got) != 0 {
		t.Fatalf("maternity shows %d stays", len(got))
	}
}
