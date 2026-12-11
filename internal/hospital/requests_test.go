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

func patientOn(t *testing.T, n *tnode) string {
	t.Helper()
	p, err := n.Provisional(context.Background(), "midwife-1", Identity{Sex: "F", ApproxAge: age(27)})
	if err != nil {
		t.Fatal(err)
	}
	return p.ID
}

func send1(t *testing.T, n *tnode, in RequestIn) Request {
	t.Helper()
	r, err := n.Send(context.Background(), "doctor-1", in)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestARequestFollowsItsStates(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	p := patientOn(t, n)
	r := send1(t, n, RequestIn{Patient: p, Kind: "lab", From: "maternity", Priority: "urgent", Reason: "invented: check haemoglobin"})
	if r.State != Requested || r.To != "laboratory" || !r.Received {
		t.Fatalf("got %+v", r)
	}
	for _, step := range []struct {
		do   func() (Request, error)
		want string
	}{
		{func() (Request, error) { return n.Act(ctx, "lab-1", r.ID, Accept, "", "") }, Accepted},
		{func() (Request, error) {
			return n.Collected(ctx, "lab-1", r.ID, Specimen{Number: "S-1", CollectedAt: time.Now().Format(time.RFC3339), Collector: "nurse-1"})
		}, InProgress},
		{func() (Request, error) { return n.Act(ctx, "lab-1", r.ID, Step, "received", "") }, InProgress},
		{func() (Request, error) { return n.Act(ctx, "lab-1", r.ID, Done, "", "") }, DoneState},
	} {
		got, err := step.do()
		if err != nil {
			t.Fatal(err)
		}
		if got.State != step.want {
			t.Fatalf("state %s, want %s", got.State, step.want)
		}
	}
	got, _ := n.Request(ctx, r.ID)
	if got.Step != "received" || got.WorkerBy != "lab-1" {
		t.Errorf("got %+v", got)
	}
	if _, err := n.Act(ctx, "lab-1", r.ID, Accept, "", ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("accepted a finished request: %v", err)
	}
}

func TestRequestRules(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	p := patientOn(t, n)
	for name, in := range map[string]RequestIn{
		"no reason":          {Patient: p, Kind: "lab", From: "maternity", Priority: "normal"},
		"unknown kind":       {Patient: p, Kind: "tea", From: "maternity", Priority: "normal", Reason: "x"},
		"unknown patient":    {Patient: "nobody", Kind: "lab", From: "maternity", Priority: "normal", Reason: "x"},
		"bad priority":       {Patient: p, Kind: "lab", From: "maternity", Priority: "soon", Reason: "x"},
		"lab to pharmacy":    {Patient: p, Kind: "lab", From: "maternity", To: "pharmacy", Priority: "normal", Reason: "x"},
		"handover to itself": {Patient: p, Kind: "handover", From: "maternity", To: "maternity", Priority: "normal", Reason: "x"},
		"handover nowhere":   {Patient: p, Kind: "handover", From: "maternity", Priority: "normal", Reason: "x"},
		"reason too long":    {Patient: p, Kind: "lab", From: "maternity", Priority: "normal", Reason: strings.Repeat("x", 1001)},
	} {
		if _, err := n.Send(ctx, "doctor-1", in); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	r := send1(t, n, RequestIn{Patient: p, Kind: "imaging", From: "maternity", Priority: "normal", Reason: "invented"})
	if _, err := n.Act(ctx, "rad-1", r.ID, Decline, "", ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("declined with no reason: %v", err)
	}
	if got, err := n.Act(ctx, "rad-1", r.ID, Decline, "", "invented: machine broken"); err != nil || got.State != Declined || got.DeclineReason == "" {
		t.Errorf("decline: %+v %v", got, err)
	}
	// Steps belong to their kind, and go forward only.
	im := send1(t, n, RequestIn{Patient: p, Kind: "imaging", From: "maternity", Priority: "normal", Reason: "invented"})
	n.Act(ctx, "rad-1", im.ID, Accept, "", "")
	if _, err := n.Act(ctx, "rad-1", im.ID, Step, "collected", ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("a lab step on imaging: %v", err)
	}
	if _, err := n.Act(ctx, "rad-1", im.ID, Step, "performed", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Act(ctx, "rad-1", im.ID, Step, "arrived", ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("a step backwards: %v", err)
	}
	h := send1(t, n, RequestIn{Patient: p, Kind: "handover", From: "maternity", To: "surgery", Priority: "normal", Reason: "invented"})
	n.Act(ctx, "sur-1", h.ID, Accept, "", "")
	if _, err := n.Act(ctx, "sur-1", h.ID, Step, "scheduled", ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("a step on a handover: %v", err)
	}
}

func TestWorkListUrgentFirstThenOldest(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	p := patientOn(t, n)
	clock := n.clock
	*clock = time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)
	var ids []string
	for _, pr := range []string{"normal", "urgent", "normal", "urgent"} {
		*clock = clock.Add(time.Minute)
		ids = append(ids, send1(t, n, RequestIn{Patient: p, Kind: "medicine", From: "maternity", Priority: pr, Reason: "invented"}).ID)
	}
	list, err := n.Box(ctx, "pharmacy", In)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range list {
		got = append(got, r.ID)
	}
	want := []string{ids[1], ids[3], ids[0], ids[2]}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("order %v, want %v", got, want)
	}
	if out, _ := n.Box(ctx, "laboratory", In); len(out) != 0 {
		t.Errorf("the laboratory sees the pharmacy's work: %d", len(out))
	}
	if out, _ := n.Box(ctx, "maternity", Out); len(out) != 4 {
		t.Errorf("maternity sent %d", len(out))
	}
	// Finished work leaves the list.
	if _, err := n.Act(ctx, "ph-1", ids[1], Decline, "", "invented: out of stock"); err != nil {
		t.Fatal(err)
	}
	if list, _ := n.Box(ctx, "pharmacy", In); len(list) != 3 {
		t.Errorf("a declined request is still to do: %d", len(list))
	}
}

func TestCancelBeforeAndAfterWorkStarts(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	p := patientOn(t, n)
	a := send1(t, n, RequestIn{Patient: p, Kind: "surgery", From: "maternity", Priority: "normal", Reason: "invented"})
	got, err := n.Cancel(ctx, "doctor-1", a.ID)
	if err != nil || got.State != Cancelled {
		t.Fatalf("not started: %+v %v", got, err)
	}
	b := send1(t, n, RequestIn{Patient: p, Kind: "surgery", From: "maternity", Priority: "normal", Reason: "invented"})
	n.Act(ctx, "sur-1", b.ID, Accept, "", "")
	theatre(t, n, "theatre-1")
	if _, err := n.Schedule(ctx, "sur-1", b.ID, slotAt("theatre-1", 600, 90)); err != nil {
		t.Fatal(err)
	}
	got, err = n.Cancel(ctx, "doctor-1", b.ID)
	if err != nil || got.State != InProgress || !got.CancelAsked {
		t.Fatalf("started: %+v %v", got, err)
	}
}

// Requester and worker each write only their own steps, wherever the event
// comes from.
func TestEachSideWritesOnlyItsOwnSteps(t *testing.T) {
	ctx := context.Background()
	maternity, lab, pharmacy, gateway := department(t, "maternity"), department(t, "laboratory"), department(t, "pharmacy"), whole(t)
	p := patientOn(t, maternity)
	copyEvents(t, maternity, lab)
	r := send1(t, maternity, RequestIn{Patient: p, Kind: "lab", From: "maternity", Priority: "urgent", Reason: "invented"})
	if _, err := maternity.Act(ctx, "doctor-1", r.ID, Accept, "", ""); !errors.Is(err, ErrNotHere) {
		t.Errorf("maternity accepted its own lab request: %v", err)
	}
	// Others forge the laboratory's answer anyway: in their own name, and
	// the pharmacy also claiming to be the laboratory.
	for n, dept := range map[*tnode]string{pharmacy: "pharmacy", maternity: "maternity"} {
		for _, claim := range []string{dept, "laboratory"} {
			raw, _ := json.Marshal(map[string]string{"department": claim, "reason": "forged"})
			if _, err := n.log.Write(ctx, feed.Draft{Type: "request.declined", By: "x", To: []string{"laboratory"}, Subject: r.ID, Data: raw}); err != nil {
				t.Fatal(err)
			}
		}
	}
	copyEvents(t, maternity, lab)
	if _, err := lab.Act(ctx, "lab-1", r.ID, Accept, "", ""); err != nil {
		t.Fatal(err)
	}
	for _, from := range []*tnode{maternity, pharmacy, lab} {
		copyEvents(t, from, gateway)
	}
	got, err := gateway.Request(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != Accepted || got.WorkerBy != "lab-1" {
		t.Fatalf("a forged answer counted: %s by %s", got.State, got.WorkerBy)
	}
	// A worker event arriving before the request itself is kept for later.
	late := department(t, "surgery")
	copyEvents(t, lab, late)
	copyEvents(t, maternity, late)
	copyEvents(t, maternity, late) // twice changes nothing
	if got, _ := late.Request(ctx, r.ID); got.State != Accepted {
		t.Fatalf("out of order: %s", got.State)
	}
}

// Received only when the other machine stored it; an urgent request not
// received after one minute says to call.
func TestSentReceivedAndCallThem(t *testing.T) {
	ctx := context.Background()
	maternity := department(t, "maternity")
	clock := maternity.clock
	*clock = time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)
	p := patientOn(t, maternity)
	u := send1(t, maternity, RequestIn{Patient: p, Kind: "lab", From: "maternity", Priority: "urgent", Reason: "invented"})
	n := send1(t, maternity, RequestIn{Patient: p, Kind: "lab", From: "maternity", Priority: "normal", Reason: "invented"})
	if u.Received || u.CallThem {
		t.Fatalf("at once: %+v", u)
	}
	*clock = clock.Add(61 * time.Second)
	u, _ = maternity.Request(ctx, u.ID)
	n, _ = maternity.Request(ctx, n.ID)
	if !u.CallThem || n.CallThem {
		t.Fatalf("after a minute: urgent %v, normal %v", u.CallThem, n.CallThem)
	}
	// The laboratory reads the feed and so confirms it saved everything.
	last, _ := maternity.log.Events(ctx, 0, 1000)
	if _, err := maternity.log.Page(ctx, "laboratory", last[len(last)-1].Seq, 10); err != nil {
		t.Fatal(err)
	}
	u, _ = maternity.Request(ctx, u.ID)
	if !u.Received || u.CallThem {
		t.Fatalf("once stored: %+v", u)
	}
}

func TestHTTPRequestsAndRefusals(t *testing.T) {
	n := whole(t)
	doctor := signIn(t, n, "doctor-1", staff.RoleIn{Role: "doctor", Department: "maternity"})
	labtech := signIn(t, n, "lab-1", staff.RoleIn{Role: "lab_technician", Department: "laboratory"})
	pharmacist := signIn(t, n, "pharma-1", staff.RoleIn{Role: "pharmacist", Department: "pharmacy"})
	p := patientOn(t, n)

	code, body := doctor.do("POST", "/api/requests", `{"patient":"`+p+`","kind":"lab","priority":"urgent","reason":"invented"}`)
	if code != 200 || !strings.Contains(body, `"state":"requested"`) {
		t.Fatalf("doctor sends: %d %s", code, body)
	}
	var out struct{ Data Request }
	json.Unmarshal([]byte(body), &out)
	id := out.Data.ID
	if code, _ = pharmacist.do("POST", "/api/requests", `{"patient":"`+p+`","kind":"lab","priority":"urgent","reason":"x"}`); code != 403 {
		t.Errorf("pharmacist sends: %d", code)
	}
	if code, _ = pharmacist.do("POST", "/api/requests/"+id+"/accept", `{}`); code != 403 {
		t.Errorf("pharmacist accepts lab work: %d", code)
	}
	if code, _ = doctor.do("POST", "/api/requests/"+id+"/accept", `{}`); code != 403 {
		t.Errorf("the requester accepts: %d", code)
	}
	if code, body = labtech.do("GET", "/api/requests?box=in", ""); code != 200 || !strings.Contains(body, id) {
		t.Errorf("lab work list: %d %s", code, body)
	}
	if code, body = pharmacist.do("GET", "/api/requests?box=in", ""); code != 200 || strings.Contains(body, id) {
		t.Errorf("pharmacy work list: %d %s", code, body)
	}
	if code, _ = labtech.do("POST", "/api/requests/"+id+"/decline", `{}`); code != 400 {
		t.Errorf("decline with no reason: %d", code)
	}
	if code, body = labtech.do("POST", "/api/requests/"+id+"/accept", `{}`); code != 200 || !strings.Contains(body, `"worker_by":"lab-1"`) {
		t.Errorf("accept: %d %s", code, body)
	}
	if code, body = doctor.do("GET", "/api/requests?box=out", ""); code != 200 || !strings.Contains(body, `"state":"accepted"`) {
		t.Errorf("the requester sees it accepted: %d %s", code, body)
	}
	if code, _ = labtech.do("POST", "/api/requests/"+id+"/cancel", `{}`); code != 403 {
		t.Errorf("the worker asks to cancel: %d", code)
	}
	if code, _ = doctor.do("GET", "/api/requests?box=all", ""); code != 400 {
		t.Errorf("unknown box: %d", code)
	}
}
