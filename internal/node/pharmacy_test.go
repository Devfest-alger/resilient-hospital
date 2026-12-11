package node

import (
	"context"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
)

// Real nodes: maternity asks for 4, the pharmacy holds 3; maternity sees
// "3 of 4", and the pharmacy's stock is lowered by 3 everywhere.
func TestThreeOfFourReachesTheWard(t *testing.T) {
	c := newCluster(t, "gateway", "maternity", "pharmacy")
	ctx := context.Background()
	mat, ph := c.nodes["maternity"].Hospital, c.nodes["pharmacy"].Hospital
	if _, err := ph.Correct(ctx, "ph-1", "pharmacy", hospital.StockLine{Medicine: "amoxicillin-500", Batch: "A1", Expiry: "2099-01-01"}, 3, "invented: delivery"); err != nil {
		t.Fatal(err)
	}
	p, _ := mat.Provisional(ctx, "midwife-1", hospital.Identity{Sex: "F", ApproxAge: age(27)})
	r, err := mat.Send(ctx, "doctor-1", hospital.RequestIn{Patient: p.ID, Kind: "medicine", From: "maternity", Priority: "urgent",
		Reason: "invented", Medicine: "amoxicillin-500", Quantity: 4})
	if err != nil {
		t.Fatal(err)
	}
	c.eventually("the pharmacy never received it", func() bool { _, err := ph.Request(ctx, r.ID); return err == nil })
	ph.Act(ctx, "ph-1", r.ID, hospital.Accept, "", "")
	if _, err := ph.Dispense(ctx, "ph-1", r.ID); err != nil {
		t.Fatal(err)
	}
	c.eventually("maternity never saw 3 of 4", func() bool {
		got, err := mat.Request(ctx, r.ID)
		return err == nil && got.Dispensed != nil && *got.Dispensed == 3 && got.Quantity == 4
	})
	gw := c.nodes["gateway"].Hospital
	c.eventually("the gateway never counted the stock", func() bool {
		s, err := gw.Stock(ctx, "pharmacy")
		return err == nil && len(s.Used) == 1 && s.Used[0].Used == 3 && (len(s.Lines) == 0 || s.Lines[0].Quantity == 0)
	})
}
