package node

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"math/rand/v2"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
)

// Real nodes: maternity holds nothing of the report until it is released,
// then gets the conclusion and the whole image, in several parts.
func TestAReportAndItsImageReachTheWardOnlyWhenReleased(t *testing.T) {
	c := newCluster(t, "gateway", "maternity", "radiology")
	ctx := context.Background()
	mat, rad := c.nodes["maternity"].Hospital, c.nodes["radiology"].Hospital
	p, _ := mat.Provisional(ctx, "midwife-1", hospital.Identity{Sex: "F", ApproxAge: age(27)})
	r, err := mat.Send(ctx, "doctor-1", hospital.RequestIn{Patient: p.ID, Kind: "imaging", From: "maternity", Priority: "urgent", Reason: "invented: ultrasound"})
	if err != nil {
		t.Fatal(err)
	}
	c.eventually("radiology never received it", func() bool { _, err := rad.Request(ctx, r.ID); return err == nil })
	rad.Act(ctx, "rad-1", r.ID, hospital.Accept, "", "")
	rad.Act(ctx, "rad-1", r.ID, hospital.Step, "performed", "")
	img := image.NewNRGBA(image.Rect(0, 0, 250, 250))
	rng := rand.New(rand.NewPCG(7, 7))
	for i := range img.Pix {
		img.Pix[i] = byte(rng.UintN(256))
	}
	var pic bytes.Buffer
	png.Encode(&pic, img)
	if _, err := rad.WriteReport(ctx, "rad-1", r.ID, "invented: conclusion"); err != nil {
		t.Fatal(err)
	}
	ref, err := rad.AttachImage(ctx, "rad-1", r.ID, pic.Bytes())
	if err != nil || ref.Parts < 3 {
		t.Fatalf("attach: %+v %v", ref, err)
	}
	c.eventually("the gateway never got the draft", func() bool {
		var n int
		c.nodes["gateway"].DB.QueryRow(`SELECT COUNT(*) FROM image_parts`).Scan(&n)
		return n == ref.Parts
	})
	var drafts, parts int
	c.nodes["maternity"].DB.QueryRow(`SELECT COUNT(*) FROM imaging_drafts`).Scan(&drafts)
	c.nodes["maternity"].DB.QueryRow(`SELECT COUNT(*) FROM image_parts`).Scan(&parts)
	if drafts != 0 || parts != 0 {
		t.Fatalf("maternity holds %d drafts and %d image parts before release", drafts, parts)
	}
	if _, err := rad.ReleaseReport(ctx, "rad-1", r.ID); err != nil {
		t.Fatal(err)
	}
	c.eventually("maternity never got the report and its image", func() bool {
		typ, raw, err := mat.Image(ctx, r.ID, false)
		got, _ := mat.Request(ctx, r.ID)
		return err == nil && typ == "image/png" && bytes.Equal(raw, pic.Bytes()) && got.Report != nil && got.Report.Conclusion == "invented: conclusion"
	})
}
