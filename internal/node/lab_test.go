package node

import (
	"context"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
)

// Real nodes: the ward never holds an unreleased value; once a second person
// releases it, the ward reads it with who verified it.
func TestALabResultReachesTheWardOnlyWhenReleased(t *testing.T) {
	c := newCluster(t, "gateway", "maternity", "laboratory")
	ctx := context.Background()
	mat, lab := c.nodes["maternity"].Hospital, c.nodes["laboratory"].Hospital
	p, _ := mat.Provisional(ctx, "midwife-1", hospital.Identity{Sex: "F", ApproxAge: age(27)})
	r, err := mat.Send(ctx, "doctor-1", hospital.RequestIn{Patient: p.ID, Kind: "lab", From: "maternity", Priority: "urgent", Reason: "invented"})
	if err != nil {
		t.Fatal(err)
	}
	c.eventually("the laboratory never received it", func() bool { _, err := lab.Request(ctx, r.ID); return err == nil })
	lab.Act(ctx, "lab-1", r.ID, hospital.Accept, "", "")
	lab.Collected(ctx, "lab-1", r.ID, hospital.Specimen{Number: "S-1", CollectedAt: time.Now().Format(time.RFC3339), Collector: "nurse-1"})
	lab.Act(ctx, "lab-1", r.ID, hospital.Step, "received", "")
	if _, err := lab.EnterResult(ctx, "lab-1", r.ID, []hospital.LabValue{{Test: "haemoglobin", Value: "7.9", Unit: "g/dL"}}); err != nil {
		t.Fatal(err)
	}
	c.eventually("maternity never saw the result entered", func() bool {
		got, err := mat.Request(ctx, r.ID)
		return err == nil && got.Step == "entered"
	})
	var drafts int
	if err := c.nodes["maternity"].DB.QueryRow(`SELECT COUNT(*) FROM lab_drafts`).Scan(&drafts); err != nil || drafts != 0 {
		t.Fatalf("maternity holds %d unreleased results, %v", drafts, err)
	}
	if _, err := lab.Release(ctx, "labdoc-1", r.ID, false, ""); err != nil {
		t.Fatal(err)
	}
	c.eventually("maternity never received the released result", func() bool {
		got, err := mat.Request(ctx, r.ID)
		return err == nil && got.Result != nil && got.Result.Values[0].Value == "7.9" && got.Result.VerifiedBy == "labdoc-1"
	})
}
