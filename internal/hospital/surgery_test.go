package hospital

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

func acceptedOperation(t *testing.T, n *tnode) Request {
	t.Helper()
	p := patientOn(t, n)
	r := send1(t, n, RequestIn{Patient: p, Kind: "surgery", From: "maternity", Priority: "urgent", Reason: "invented"})
	if _, err := n.Act(context.Background(), "sur-1", r.ID, Accept, "", ""); err != nil {
		t.Fatal(err)
	}
	return r
}

func theatre(t *testing.T, n *tnode, label string) {
	t.Helper()
	if _, err := n.AddRoom(context.Background(), "sur-1", "surgery", label); err != nil {
		t.Fatal(err)
	}
}

func roomState(t *testing.T, n *tnode, label string) string {
	t.Helper()
	rooms, err := n.Rooms(context.Background(), "surgery")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rooms {
		if r.Label == label {
			return r.State
		}
	}
	t.Fatalf("no room %s in %+v", label, rooms)
	return ""
}

// Done when: two operations cannot overlap in one room.
func TestTwoOperationsCannotOverlapInOneRoom(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	theatre(t, n, "theatre-1")
	theatre(t, n, "theatre-2")
	if _, err := n.AddRoom(ctx, "sur-1", "surgery", "theatre-1"); !errors.Is(err, ErrInvalid) {
		t.Errorf("a room added twice: %v", err)
	}
	a, b := acceptedOperation(t, n), acceptedOperation(t, n)
	if _, err := n.Schedule(ctx, "sur-1", a.ID, slotAt("theatre-1", 480, 120)); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Schedule(ctx, "sur-1", b.ID, slotAt("theatre-1", 540, 60)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("two operations in one room: %v", err)
	}
	if _, err := n.Schedule(ctx, "sur-1", b.ID, slotAt("theatre-9", 540, 60)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an unknown room: %v", err)
	}
	if _, err := n.Schedule(ctx, "sur-1", b.ID, slotAt("theatre-2", 540, 60)); err != nil {
		t.Fatalf("another room: %v", err)
	}
	// An examination in radiology's room-1 does not block surgery, and the
	// other way round.
	theatre(t, n, "room-1")
	im := acceptedImaging(t, n)
	if _, err := n.Schedule(ctx, "rad-1", im.ID, slotAt("room-1", 480, 30)); err != nil {
		t.Fatal(err)
	}
	c := acceptedOperation(t, n)
	if _, err := n.Schedule(ctx, "sur-1", c.ID, slotAt("room-1", 480, 30)); err != nil {
		t.Fatalf("radiology's room blocked surgery: %v", err)
	}
}

// A room is free, reserved, in use or to clean.
func TestRoomStates(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	*n.clock = time.Date(2026, 12, 20, 7, 0, 0, 0, time.UTC)
	theatre(t, n, "theatre-1")
	if s := roomState(t, n, "theatre-1"); s != RoomFree {
		t.Fatalf("new room: %s", s)
	}
	r := acceptedOperation(t, n)
	n.Schedule(ctx, "sur-1", r.ID, slotAt("theatre-1", 480, 120))
	if s := roomState(t, n, "theatre-1"); s != RoomReserved {
		t.Fatalf("scheduled: %s", s)
	}
	if _, err := n.Ready(ctx, "sur-1", r.ID, ReadinessItems); err != nil {
		t.Fatal(err)
	}
	if _, err := n.StartOperation(ctx, "sur-1", r.ID, ""); err != nil {
		t.Fatal(err)
	}
	if s := roomState(t, n, "theatre-1"); s != RoomInUse {
		t.Fatalf("started: %s", s)
	}
	*n.clock = n.clock.Add(time.Hour)
	if _, err := n.Act(ctx, "sur-1", r.ID, Step, "finished", ""); err != nil {
		t.Fatal(err)
	}
	if s := roomState(t, n, "theatre-1"); s != RoomToClean {
		t.Fatalf("finished: %s", s)
	}
	*n.clock = n.clock.Add(time.Minute)
	if _, err := n.CleanRoom(ctx, "sur-1", "surgery", "theatre-1"); err != nil {
		t.Fatal(err)
	}
	if s := roomState(t, n, "theatre-1"); s != RoomFree {
		t.Fatalf("cleaned: %s", s)
	}
	if _, err := n.CleanRoom(ctx, "sur-1", "surgery", "theatre-9"); !errors.Is(err, ErrNotFound) {
		t.Errorf("cleaned an unknown room: %v", err)
	}
	// A slot already over does not reserve the room.
	q := acceptedOperation(t, n)
	n.Schedule(ctx, "sur-1", q.ID, slotAt("theatre-1", 60, 30))
	if s := roomState(t, n, "theatre-1"); s != RoomFree {
		t.Fatalf("a past slot reserves: %s", s)
	}
}

// Done when: starting with a missing item needs a recorded reason.
func TestStartingWithAMissingItemNeedsAReason(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	theatre(t, n, "theatre-1")
	r := acceptedOperation(t, n)
	n.Schedule(ctx, "sur-1", r.ID, slotAt("theatre-1", 480, 120))
	checked := []string{"identity_checked", "allergies_read", "blood_available", "team_present", "room_ready"} // no consent
	got, err := n.Ready(ctx, "sur-1", r.ID, checked)
	if err != nil {
		t.Fatal(err)
	}
	if got.Readiness == nil || !slices.Equal(got.Readiness.Missing, []string{"consent"}) {
		t.Fatalf("readiness %+v", got.Readiness)
	}
	if _, err := n.StartOperation(ctx, "sur-1", r.ID, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("started with consent missing and no reason: %v", err)
	}
	got, err = n.StartOperation(ctx, "sur-1", r.ID, "invented: life-threatening, consent impossible")
	if err != nil {
		t.Fatal(err)
	}
	if got.Step != "started" || got.StartReason != "invented: life-threatening, consent impossible" || got.WorkerBy != "sur-1" {
		t.Fatalf("started %+v", got)
	}
	// With nothing missing, no reason is needed.
	q := acceptedOperation(t, n)
	n.Schedule(ctx, "sur-1", q.ID, slotAt("theatre-1", 700, 60))
	n.Ready(ctx, "sur-1", q.ID, ReadinessItems)
	if _, err := n.StartOperation(ctx, "sur-1", q.ID, ""); err != nil {
		t.Fatalf("all ready: %v", err)
	}
	// No readiness list at all: everything is missing.
	e := acceptedOperation(t, n)
	if _, err := n.StartOperation(ctx, "sur-1", e.ID, ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("started with no list and no reason: %v", err)
	}
	for name, items := range map[string][]string{
		"unknown item": {"coffee"},
		"twice":        {"consent", "consent"},
	} {
		if _, err := n.Ready(ctx, "sur-1", e.ID, items); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, step := range []string{"ready", "started"} {
		if _, err := n.Act(ctx, "sur-1", e.ID, Step, step, ""); !errors.Is(err, ErrInvalid) {
			t.Errorf("plain %s step: %v", step, err)
		}
	}
}

// Every node checks a start itself: a start with an item missing and no
// reason counts nowhere, even from surgery's own feed.
func TestAStartWithoutReasonIsIgnoredEverywhere(t *testing.T) {
	ctx := context.Background()
	maternity, sur, gateway := department(t, "maternity"), department(t, "surgery"), whole(t)
	p := patientOn(t, maternity)
	r := send1(t, maternity, RequestIn{Patient: p, Kind: "surgery", From: "maternity", Priority: "urgent", Reason: "invented"})
	copyEvents(t, maternity, sur)
	sur.Act(ctx, "sur-1", r.ID, Accept, "", "")
	write := func(data map[string]any) {
		raw, _ := json.Marshal(data)
		if _, err := sur.log.Write(ctx, feed.Draft{Type: "request.step", By: "sur-1", To: []string{"maternity"}, Subject: r.ID, Data: raw}); err != nil {
			t.Fatal(err)
		}
	}
	write(map[string]any{"department": "surgery", "step": "ready", "readiness": map[string]any{"checked": []string{"coffee"}}})
	write(map[string]any{"department": "surgery", "step": "ready", "readiness": map[string]any{"checked": []string{"consent"}, "missing": []string{}}})
	write(map[string]any{"department": "surgery", "step": "started"})
	copyEvents(t, maternity, gateway)
	copyEvents(t, sur, gateway)
	if got, _ := gateway.Request(ctx, r.ID); got.Step == "started" || got.Readiness != nil {
		t.Fatalf("counted: step %s, readiness %+v", got.Step, got.Readiness)
	}
}

// Done when: surgery stays responsible until the next team accepts. The
// handover after the operation says what was done, what to watch, the
// medicines given and the next check.
func TestSurgeryStaysResponsibleUntilTheNextTeamAccepts(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	p := patientOn(t, n)
	st, err := n.Admit(ctx, "clerk-1", StayIn{Patient: p, Reason: "invented: labour", Department: "maternity", By: "admission"})
	if err != nil {
		t.Fatal(err)
	}
	in := send1(t, n, RequestIn{Patient: p, Kind: "handover", From: "maternity", To: "surgery", Priority: "urgent", Reason: "invented: to theatre"})
	n.Act(ctx, "sur-1", in.ID, Accept, "", "")
	if got, _ := n.Stay(ctx, st.ID); got.Responsible != "surgery" {
		t.Fatalf("before the operation: %s", got.Responsible)
	}
	note := &HandoverNote{Done: "invented: caesarean section", Watch: "invented: bleeding, blood pressure",
		Medicines: "invented: oxytocin given", NextCheck: "2026-12-20T12:00:00Z"}
	if _, err := n.Send(ctx, "sur-1", RequestIn{Patient: p, Kind: "handover", From: "surgery", To: "maternity", Priority: "urgent", Reason: "invented: back to the ward"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a handover from surgery with no note: %v", err)
	}
	out, err := n.Send(ctx, "sur-1", RequestIn{Patient: p, Kind: "handover", From: "surgery", To: "maternity", Priority: "urgent", Reason: "invented: back to the ward", Handover: note})
	if err != nil {
		t.Fatal(err)
	}
	if out.Handover == nil || *out.Handover != *note {
		t.Fatalf("note %+v", out.Handover)
	}
	if got, _ := n.Stay(ctx, st.ID); got.Responsible != "surgery" {
		t.Fatalf("handover not accepted yet: %s", got.Responsible)
	}
	if _, err := n.Act(ctx, "midwife-1", out.ID, Accept, "", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := n.Stay(ctx, st.ID); got.Responsible != "maternity" {
		t.Fatalf("after acceptance: %s", got.Responsible)
	}
	for name, bad := range map[string]*HandoverNote{
		"nothing done":     {Watch: "x", Medicines: "x", NextCheck: "2026-12-20T12:00:00Z"},
		"nothing to watch": {Done: "x", Medicines: "x", NextCheck: "2026-12-20T12:00:00Z"},
		"no next check":    {Done: "x", Watch: "x", Medicines: "x"},
		"odd next check":   {Done: "x", Watch: "x", Medicines: "x", NextCheck: "noon"},
	} {
		if _, err := n.Send(ctx, "sur-1", RequestIn{Patient: p, Kind: "handover", From: "surgery", To: "maternity", Priority: "urgent", Reason: "x", Handover: bad}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := n.Send(ctx, "doctor-1", RequestIn{Patient: p, Kind: "lab", From: "maternity", Priority: "urgent", Reason: "x", Handover: note}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a lab request with a handover note: %v", err)
	}
}

// Rooms are written only by their own department.
func TestOnlyTheDepartmentWritesItsRooms(t *testing.T) {
	ctx := context.Background()
	maternity, gateway := department(t, "maternity"), whole(t)
	if _, err := maternity.AddRoom(ctx, "x", "surgery", "theatre-1"); !errors.Is(err, ErrNotHere) {
		t.Fatalf("maternity added a theatre: %v", err)
	}
	for _, typ := range []string{roomAdded, roomCleaned} {
		raw, _ := json.Marshal(map[string]any{"department": "surgery", "label": "theatre-1"})
		if _, err := maternity.log.Write(ctx, feed.Draft{Type: typ, By: "x", To: []string{"surgery"}, Subject: "surgery-theatre-1", Data: raw}); err != nil {
			t.Fatal(err)
		}
	}
	copyEvents(t, maternity, gateway)
	if rooms, _ := gateway.Rooms(ctx, "surgery"); len(rooms) != 0 {
		t.Fatalf("a forged room counted: %+v", rooms)
	}
}

func TestHTTPSurgery(t *testing.T) {
	n := whole(t)
	surgeon := signIn(t, n, "sur-1", staff.RoleIn{Role: "doctor", Department: "surgery"})
	doctor := signIn(t, n, "doctor-1", staff.RoleIn{Role: "doctor", Department: "maternity"})
	if code, _ := doctor.do("POST", "/api/rooms", `{"department":"surgery","label":"theatre-1"}`); code != 403 {
		t.Errorf("maternity adds a theatre: %d", code)
	}
	if code, out := surgeon.do("POST", "/api/rooms", `{"department":"surgery","label":"theatre-1"}`); code != 200 {
		t.Fatalf("add room: %d %s", code, out)
	}
	r := acceptedOperation(t, n)
	s := slotAt("theatre-1", 480, 120)
	slot := `{"room":"theatre-1","start":"` + s.Start + `","end":"` + s.End + `"}`
	if code, _ := doctor.do("POST", "/api/requests/"+r.ID+"/schedule", slot); code != 403 {
		t.Errorf("maternity schedules an operation: %d", code)
	}
	if code, out := surgeon.do("POST", "/api/requests/"+r.ID+"/schedule", slot); code != 200 {
		t.Fatalf("schedule: %d %s", code, out)
	}
	if code, out := surgeon.do("GET", "/api/rooms?department=surgery", ""); code != 200 || !strings.Contains(out, `"state":"reserved"`) {
		t.Errorf("rooms: %d %s", code, out)
	}
	if code, _ := doctor.do("GET", "/api/rooms?department=surgery", ""); code != 403 {
		t.Errorf("maternity reads surgery's rooms: %d", code)
	}
	if code, _ := doctor.do("POST", "/api/requests/"+r.ID+"/readiness", `{"checked":["consent"]}`); code != 403 {
		t.Errorf("maternity fills the readiness list: %d", code)
	}
	if code, out := surgeon.do("POST", "/api/requests/"+r.ID+"/readiness", `{"checked":["identity_checked","consent"]}`); code != 200 || !strings.Contains(out, `"missing":["allergies_read"`) {
		t.Fatalf("readiness: %d %s", code, out)
	}
	if code, _ := surgeon.do("POST", "/api/requests/"+r.ID+"/start", `{}`); code != 400 {
		t.Errorf("started with items missing, no reason: %d", code)
	}
	if code, _ := doctor.do("POST", "/api/requests/"+r.ID+"/start", `{"reason":"x"}`); code != 403 {
		t.Errorf("maternity starts the operation: %d", code)
	}
	if code, out := surgeon.do("POST", "/api/requests/"+r.ID+"/start", `{"reason":"invented: emergency"}`); code != 200 || !strings.Contains(out, `"start_reason":"invented: emergency"`) {
		t.Fatalf("start: %d %s", code, out)
	}
	if code, _ := doctor.do("POST", "/api/rooms/theatre-1/clean", `{"department":"surgery"}`); code != 403 {
		t.Errorf("maternity cleans a theatre: %d", code)
	}
	if code, out := surgeon.do("POST", "/api/rooms/theatre-1/clean", `{"department":"surgery"}`); code != 200 {
		t.Errorf("clean: %d %s", code, out)
	}
}
