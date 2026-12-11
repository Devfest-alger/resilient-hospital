package node

import (
	"context"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
)

func intp(n int) *int { return &n }

// Done when: pharmacy stopped, two units taken show on the record and the
// count drops by two. When the pharmacy is back, it sees what was used.
func TestCupboardWhileThePharmacyIsStopped(t *testing.T) {
	c := newCluster(t, "gateway", "maternity", "pharmacy")
	ctx := context.Background()
	mat := c.nodes["maternity"].Hospital
	line := hospital.StockLine{Medicine: "oxytocin-5iu", Batch: "B1", Expiry: "2099-01-01"}
	if _, err := mat.Correct(ctx, "midwife-1", "maternity", line, 5, "invented: first count"); err != nil {
		t.Fatal(err)
	}
	p, err := mat.Provisional(ctx, "midwife-1", hospital.Identity{Sex: "F", ApproxAge: age(27)})
	if err != nil {
		t.Fatal(err)
	}
	c.stop("pharmacy")
	if _, err := mat.Arrival(ctx, "midwife-1", p.ID, "maternity", hospital.ArrivalIn{Reason: "invented: bleeding", Pulse: intp(120),
		Urgency: "very_urgent", Allergies: hospital.Allergies{Status: hospital.AllergiesUnknown}}); err != nil {
		t.Fatal(err)
	}
	if _, err := mat.Take(ctx, "midwife-1", p.ID, "maternity", "oxytocin-5iu", 2); err != nil {
		t.Fatalf("with the pharmacy stopped: %v", err)
	}
	s, _ := mat.Stock(ctx, "maternity")
	if len(s.Lines) != 1 || s.Lines[0].Quantity != 3 {
		t.Fatalf("cupboard %+v", s.Lines)
	}
	care, _ := mat.Care(ctx, p.ID)
	if len(care.Entries) != 2 || care.Entries[1].Medicine == nil || care.Entries[1].Medicine.Quantity != 2 {
		t.Fatalf("record %+v", care.Entries)
	}

	c.start("pharmacy")
	ph := c.nodes["pharmacy"].Hospital
	c.eventually("the pharmacy never saw what was used", func() bool {
		s, err := ph.Stock(ctx, "maternity")
		return err == nil && len(s.Lines) == 1 && s.Lines[0].Quantity == 3 && len(s.Used) == 1 && s.Used[0].Used == 2
	})
}
