package node

import (
	"context"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
)

// Real nodes: after the operation, surgery stays responsible on every node
// until maternity accepts the handover, which carries its note.
func TestSurgeryHandsOverAfterTheOperation(t *testing.T) {
	c := newCluster(t, "gateway", "admission", "maternity", "surgery")
	ctx := context.Background()
	adm, mat, sur := c.nodes["admission"].Hospital, c.nodes["maternity"].Hospital, c.nodes["surgery"].Hospital
	p, _ := mat.Provisional(ctx, "midwife-1", hospital.Identity{Sex: "F", ApproxAge: age(27)})
	c.eventually("admission never knew the patient", func() bool { _, err := adm.Get(ctx, p.ID); return err == nil })
	st, err := adm.Admit(ctx, "clerk-1", hospital.StayIn{Patient: p.ID, Reason: "invented: labour", Department: "maternity", By: "admission"})
	if err != nil {
		t.Fatal(err)
	}
	c.eventually("maternity never saw the stay", func() bool { _, err := mat.Stay(ctx, st.ID); return err == nil })
	in, err := mat.Send(ctx, "midwife-1", hospital.RequestIn{Patient: p.ID, Kind: "handover", From: "maternity", To: "surgery", Priority: "urgent", Reason: "invented: to theatre"})
	if err != nil {
		t.Fatal(err)
	}
	c.eventually("surgery never received the patient", func() bool { _, err := sur.Request(ctx, in.ID); return err == nil })
	sur.Act(ctx, "sur-1", in.ID, hospital.Accept, "", "")
	c.eventually("surgery never became responsible", func() bool { s, err := sur.Stay(ctx, st.ID); return err == nil && s.Responsible == "surgery" })

	note := &hospital.HandoverNote{Done: "invented: caesarean section", Watch: "invented: bleeding", Medicines: "invented: oxytocin", NextCheck: "2026-12-20T12:00:00Z"}
	out, err := sur.Send(ctx, "sur-1", hospital.RequestIn{Patient: p.ID, Kind: "handover", From: "surgery", To: "maternity", Priority: "urgent", Reason: "invented: back to the ward", Handover: note})
	if err != nil {
		t.Fatal(err)
	}
	c.eventually("maternity never received the handover and its note", func() bool {
		r, err := mat.Request(ctx, out.ID)
		return err == nil && r.Handover != nil && r.Handover.Watch == "invented: bleeding"
	})
	for _, n := range []*hospital.Service{mat, sur} {
		if s, _ := n.Stay(ctx, st.ID); s.Responsible != "surgery" {
			t.Fatalf("responsible before acceptance: %s", s.Responsible)
		}
	}
	if _, err := mat.Act(ctx, "midwife-1", out.ID, hospital.Accept, "", ""); err != nil {
		t.Fatal(err)
	}
	c.eventually("surgery never saw maternity take over", func() bool { s, err := sur.Stay(ctx, st.ID); return err == nil && s.Responsible == "maternity" })
}
