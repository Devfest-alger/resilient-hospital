package node

import (
	"context"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
)

// The receiving ward is cut off: the handover waits, marked not received,
// and the sender stays responsible. When the ward is back and accepts, every
// node agrees on the new team, and the bed overview shows when each
// department was last heard.
func TestHandoverToAWardThatIsCutOff(t *testing.T) {
	c := newCluster(t, "gateway", "admission", "maternity", "surgery")
	ctx := context.Background()
	p, err := c.nodes["admission"].Hospital.Register(ctx, "clerk-1",
		hospital.Identity{NameFR: "Amina Benali", Sex: "F", BirthDate: "1998-03-14"})
	if err != nil {
		t.Fatal(err)
	}
	st, err := c.nodes["admission"].Hospital.Admit(ctx, "clerk-1",
		hospital.StayIn{Patient: p.ID, Reason: "invented: labour", Department: "maternity", By: "admission"})
	if err != nil {
		t.Fatal(err)
	}
	mat := c.nodes["maternity"].Hospital
	c.eventually("maternity never saw the stay", func() bool { _, err := mat.Stay(ctx, st.ID); return err == nil })
	if _, err := mat.AddBed(ctx, "nurse-1", "maternity", "01"); err != nil {
		t.Fatal(err)
	}
	if _, err := mat.Assign(ctx, "nurse-1", "maternity-01", st.ID); err != nil {
		t.Fatal(err)
	}

	c.stop("surgery")
	h, err := mat.Send(ctx, "doctor-1", hospital.RequestIn{Patient: p.ID, Kind: "handover", From: "maternity", To: "surgery", Priority: "urgent", Reason: "invented"})
	if err != nil {
		t.Fatal(err)
	}
	if h.Received {
		t.Fatal("received by a stopped ward")
	}
	if got, _ := mat.Stay(ctx, st.ID); got.Responsible != "maternity" {
		t.Fatalf("responsible while waiting: %s", got.Responsible)
	}

	c.start("surgery")
	sur := c.nodes["surgery"].Hospital
	c.eventually("surgery never received the handover", func() bool {
		list, err := sur.Box(ctx, "surgery", hospital.In)
		return err == nil && len(list) == 1
	})
	if _, err := sur.Act(ctx, "sur-1", h.ID, hospital.Accept, "", ""); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"maternity", "surgery", "admission", "gateway"} {
		c.eventually(n+" does not show surgery as responsible", func() bool {
			got, err := c.nodes[n].Hospital.Stay(ctx, st.ID)
			return err == nil && got.Responsible == "surgery" && got.Open
		})
	}
	// Maternity is no longer responsible, so it cannot discharge.
	if _, err := mat.Discharge(ctx, "doctor-1", st.ID, nil); err == nil {
		t.Fatal("the old team discharged")
	}
	c.eventually("the gateway's bed overview", func() bool {
		o, err := c.nodes["gateway"].Hospital.Beds(ctx)
		if err != nil || len(o.Beds) != 1 || o.Beds[0].State != hospital.BedUsed {
			return false
		}
		for _, d := range o.Departments {
			if d.Name == "maternity" && d.LastHeard != nil && !d.Here {
				return true
			}
		}
		return false
	})
}
