package node

import (
	"context"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
)

// Done when: target department down, the request is saved and delivered
// later, once. The requester sees "Received" only after that.
func TestRequestToADepartmentThatIsDown(t *testing.T) {
	c := newCluster(t, "gateway", "maternity", "laboratory")
	ctx := context.Background()
	mat := c.nodes["maternity"].Hospital
	p, err := mat.Provisional(ctx, "midwife-1", hospital.Identity{Sex: "F", ApproxAge: age(27)})
	if err != nil {
		t.Fatal(err)
	}
	c.stop("laboratory")
	r, err := mat.Send(ctx, "doctor-1", hospital.RequestIn{Patient: p.ID, Kind: "lab", From: "maternity", Priority: "urgent", Reason: "invented"})
	if err != nil {
		t.Fatalf("saved while the laboratory is down: %v", err)
	}
	if r.Received {
		t.Fatal("received by a stopped laboratory")
	}

	c.start("laboratory")
	lab := c.nodes["laboratory"].Hospital
	c.eventually("the laboratory never received the request", func() bool {
		list, err := lab.Box(ctx, "laboratory", hospital.In)
		return err == nil && len(list) == 1 && list[0].ID == r.ID && list[0].PatientName == "" && !list[0].Confirmed
	})
	c.eventually("maternity never saw it as received", func() bool {
		got, err := mat.Request(ctx, r.ID)
		return err == nil && got.Received
	})
	if _, err := lab.Act(ctx, "lab-1", r.ID, hospital.Accept, "", ""); err != nil {
		t.Fatal(err)
	}
	c.eventually("maternity never saw it accepted", func() bool {
		got, err := mat.Request(ctx, r.ID)
		return err == nil && got.State == hospital.Accepted && got.WorkerBy == "lab-1"
	})
	// Once: a restarted laboratory reads its feed again from where it was.
	c.stop("laboratory")
	c.start("laboratory")
	var n int
	if err := c.nodes["laboratory"].DB.QueryRow(`SELECT COUNT(*) FROM requests`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d requests, %v", n, err)
	}
}

// A cancellation and an acceptance cross on the way: the department doing
// the work decides, and both see the result.
func TestCancelAndAcceptCross(t *testing.T) {
	c := newCluster(t, "gateway", "maternity", "pharmacy")
	ctx := context.Background()
	mat := c.nodes["maternity"].Hospital
	p, _ := mat.Provisional(ctx, "midwife-1", hospital.Identity{Sex: "F", ApproxAge: age(27)})
	r, err := mat.Send(ctx, "doctor-1", hospital.RequestIn{Patient: p.ID, Kind: "medicine", From: "maternity", Priority: "normal", Reason: "invented"})
	if err != nil {
		t.Fatal(err)
	}
	ph := c.nodes["pharmacy"].Hospital
	c.eventually("the pharmacy never received it", func() bool { _, err := ph.Request(ctx, r.ID); return err == nil })
	c.stop("maternity")
	ph.Act(ctx, "ph-1", r.ID, hospital.Accept, "", "")
	if _, err := ph.Act(ctx, "ph-1", r.ID, hospital.Step, "prepared", ""); err != nil {
		t.Fatal(err)
	}
	c.stop("pharmacy")
	c.start("maternity")
	if _, err := c.nodes["maternity"].Hospital.Cancel(ctx, "doctor-1", r.ID); err != nil {
		t.Fatal(err)
	}
	c.start("pharmacy")
	for _, n := range []string{"maternity", "pharmacy", "gateway"} {
		c.eventually(n+" does not show the pharmacy's decision", func() bool {
			got, err := c.nodes[n].Hospital.Request(ctx, r.ID)
			return err == nil && got.State == hospital.InProgress && got.CancelAsked
		})
	}
}
