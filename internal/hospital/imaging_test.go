package hospital

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

// noisePNG is an invented image of random pixels, so it does not compress:
// about 4 bytes per pixel.
func noisePNG(t *testing.T, side int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, side, side))
	r := rand.New(rand.NewPCG(1, uint64(side)))
	for i := range img.Pix {
		img.Pix[i] = byte(r.UintN(256))
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func slotAt(room string, from, minutes int) Slot {
	base := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	return Slot{Room: room, Start: base.Add(time.Duration(from) * time.Minute).Format(time.RFC3339),
		End: base.Add(time.Duration(from+minutes) * time.Minute).Format(time.RFC3339)}
}

func acceptedImaging(t *testing.T, n *tnode) Request {
	t.Helper()
	p := patientOn(t, n)
	r := send1(t, n, RequestIn{Patient: p, Kind: "imaging", From: "maternity", Priority: "normal", Reason: "invented"})
	if _, err := n.Act(context.Background(), "rad-1", r.ID, Accept, "", ""); err != nil {
		t.Fatal(err)
	}
	return r
}

// Done when: two examinations cannot use one room at the same time.
func TestTwoExaminationsCannotShareARoom(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	a, b, c := acceptedImaging(t, n), acceptedImaging(t, n), acceptedImaging(t, n)
	got, err := n.Schedule(ctx, "rad-1", a.ID, slotAt("room-1", 600, 30))
	if err != nil {
		t.Fatal(err)
	}
	if got.Slot == nil || got.Slot.Room != "room-1" || got.Step != "scheduled" {
		t.Fatalf("scheduled %+v", got)
	}
	if _, err := n.Schedule(ctx, "rad-1", b.ID, slotAt("room-1", 615, 30)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("two examinations in one room: %v", err)
	}
	if _, err := n.Schedule(ctx, "rad-1", b.ID, slotAt("room-1", 590, 60)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a longer examination around another: %v", err)
	}
	if _, err := n.Schedule(ctx, "rad-1", b.ID, slotAt("room-2", 615, 30)); err != nil {
		t.Fatalf("another room: %v", err)
	}
	if _, err := n.Schedule(ctx, "rad-1", c.ID, slotAt("room-1", 630, 30)); err != nil {
		t.Fatalf("right after: %v", err)
	}
	d := acceptedImaging(t, n)
	for name, s := range map[string]Slot{
		"ends before it starts": slotAt("room-3", 600, -10),
		"longer than 12 hours":  slotAt("room-3", 600, 13*60),
		"odd room":              slotAt("Room 3;", 600, 30),
		"no time":               {Room: "room-3"},
	} {
		if _, err := n.Schedule(ctx, "rad-1", d.ID, s); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := n.Act(ctx, "rad-1", d.ID, Step, "scheduled", ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("plain scheduled step: %v", err)
	}
	// A lab request has no room.
	p := patientOn(t, n)
	l := send1(t, n, RequestIn{Patient: p, Kind: "lab", From: "maternity", Priority: "normal", Reason: "invented"})
	n.Act(ctx, "lab-1", l.ID, Accept, "", "")
	if _, err := n.Schedule(ctx, "lab-1", l.ID, slotAt("room-9", 600, 30)); !errors.Is(err, ErrInvalid) {
		t.Errorf("scheduled a lab request: %v", err)
	}
}

// Done when: the report is invisible to the care team before release.
func TestAReportIsInvisibleBeforeRelease(t *testing.T) {
	ctx := context.Background()
	maternity, rad := department(t, "maternity"), department(t, "radiology")
	p := patientOn(t, maternity)
	r := send1(t, maternity, RequestIn{Patient: p, Kind: "imaging", From: "maternity", Priority: "urgent", Reason: "invented"})
	copyEvents(t, maternity, rad)
	rad.Act(ctx, "rad-1", r.ID, Accept, "", "")
	rad.Act(ctx, "rad-1", r.ID, Step, "performed", "")
	pic := noisePNG(t, 200) // several parts
	if _, err := rad.WriteReport(ctx, "rad-1", r.ID, "invented: secret conclusion"); err != nil {
		t.Fatal(err)
	}
	if _, err := rad.AttachImage(ctx, "rad-1", r.ID, pic); err != nil {
		t.Fatal(err)
	}
	page, err := rad.log.Page(ctx, "maternity", 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range page.Events {
		if strings.Contains(string(e.Data), "secret conclusion") || e.Type == imagePart {
			t.Fatalf("the report left radiology before release in %s", e.Type)
		}
	}
	copyFiltered(t, rad, maternity)
	if got, _ := maternity.Request(ctx, r.ID); got.Report != nil {
		t.Fatalf("maternity sees %+v", got.Report)
	}
	if v, _ := maternity.ReportView(ctx, r.ID, false); v.Released != nil || v.Draft != nil {
		t.Fatalf("maternity reads %+v", v)
	}
	if _, _, err := maternity.Image(ctx, r.ID, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("maternity reads the image: %v", err)
	}
	if v, _ := rad.ReportView(ctx, r.ID, true); v.Draft == nil || v.Draft.Conclusion != "invented: secret conclusion" || v.Draft.Image == nil {
		t.Fatalf("radiology cannot read its draft: %+v", v)
	}

	if _, err := rad.ReleaseReport(ctx, "rad-2", r.ID); err != nil {
		t.Fatal(err)
	}
	copyFiltered(t, rad, maternity)
	got, _ := maternity.Request(ctx, r.ID)
	if got.Report == nil || got.Report.Conclusion != "invented: secret conclusion" || got.Report.ReleasedBy != "rad-2" || got.Report.Image == nil {
		t.Fatalf("released: %+v", got.Report)
	}
	typ, raw, err := maternity.Image(ctx, r.ID, false)
	if err != nil || typ != "image/png" || !bytes.Equal(raw, pic) {
		t.Fatalf("maternity's image: %s, %d bytes, %v", typ, len(raw), err)
	}
}

func TestReportRules(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	r := acceptedImaging(t, n)
	if _, err := n.ReleaseReport(ctx, "rad-1", r.ID); !errors.Is(err, ErrInvalid) {
		t.Errorf("released with no report: %v", err)
	}
	if _, err := n.WriteReport(ctx, "rad-1", r.ID, ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("an empty conclusion: %v", err)
	}
	var g bytes.Buffer
	gif.Encode(&g, image.NewPaletted(image.Rect(0, 0, 4, 4), []color.Color{color.Black, color.White}), nil)
	big := noisePNG(t, 760)
	if len(big) <= MaxImage {
		t.Fatalf("test image of %d bytes is not too big", len(big))
	}
	small := noisePNG(t, 20)
	for name, raw := range map[string][]byte{
		"text":           []byte("not an image at all"),
		"GIF":            g.Bytes(),
		"over 2 MB":      big,
		"cut short":      small[:len(small)/2],
		"empty":          nil,
		"PNG then extra": append(append([]byte{}, small...), []byte("<script>")...),
	} {
		if _, err := n.AttachImage(ctx, "rad-1", r.ID, raw); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A lab request has no report.
	p := patientOn(t, n)
	l := send1(t, n, RequestIn{Patient: p, Kind: "lab", From: "maternity", Priority: "normal", Reason: "invented"})
	n.Act(ctx, "lab-1", l.ID, Accept, "", "")
	if _, err := n.WriteReport(ctx, "lab-1", l.ID, "x"); !errors.Is(err, ErrInvalid) {
		t.Errorf("a report on a lab request: %v", err)
	}
	// The newest image counts, and a report is released once.
	n.WriteReport(ctx, "rad-1", r.ID, "invented: first")
	n.WriteReport(ctx, "rad-1", r.ID, "invented: second")
	n.AttachImage(ctx, "rad-1", r.ID, noisePNG(t, 30))
	n.AttachImage(ctx, "rad-1", r.ID, small)
	got, err := n.ReleaseReport(ctx, "rad-1", r.ID)
	if err != nil || got.Report.Conclusion != "invented: second" {
		t.Fatalf("released %+v %v", got.Report, err)
	}
	if _, raw, _ := n.Image(ctx, r.ID, false); !bytes.Equal(raw, small) {
		t.Errorf("not the newest image")
	}
	if _, err := n.ReleaseReport(ctx, "rad-1", r.ID); !errors.Is(err, ErrInvalid) {
		t.Errorf("released twice: %v", err)
	}
}

// Done when: only the written conclusion can be shared outside the
// hospital.
func TestOnlyTheConclusionLeavesTheHospital(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	r := acceptedImaging(t, n)
	n.WriteReport(ctx, "rad-1", r.ID, "invented: conclusion")
	n.AttachImage(ctx, "rad-1", r.ID, noisePNG(t, 20))
	got, err := n.ReleaseReport(ctx, "rad-1", r.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(got.Report.Shared())
	var fields map[string]any
	json.Unmarshal(raw, &fields)
	if fields["conclusion"] != "invented: conclusion" {
		t.Fatalf("shared %s", raw)
	}
	for k := range fields {
		if k != "conclusion" && k != "released_at" {
			t.Errorf("shared with other hospitals: %s", k)
		}
	}
	// Report events go only to this hospital's departments.
	page, _ := n.log.Page(ctx, "gateway", 0, 500)
	for _, e := range page.Events {
		if e.Type == imagePart || e.Type == imagingReport {
			for _, to := range e.To {
				if strings.Contains(to, ".") || strings.Contains(to, "/") {
					t.Errorf("%s addressed to %s", e.Type, to)
				}
			}
		}
	}
}

// Every node checks report events itself.
func TestForgedImagingEventsAreIgnored(t *testing.T) {
	ctx := context.Background()
	maternity, gateway := department(t, "maternity"), whole(t)
	p := patientOn(t, maternity)
	r := send1(t, maternity, RequestIn{Patient: p, Kind: "imaging", From: "maternity", Priority: "urgent", Reason: "invented"})
	write := func(typ string, data map[string]any) {
		raw, _ := json.Marshal(data)
		if _, err := maternity.log.Write(ctx, feed.Draft{Type: typ, By: "x", To: []string{"radiology"}, Subject: r.ID, Data: raw}); err != nil {
			t.Fatal(err)
		}
	}
	write(imagingReport, map[string]any{"department": "radiology", "conclusion": "forged"})
	write(imagePart, map[string]any{"department": "radiology", "sha256": strings.Repeat("a", 64), "type": "image/png", "size": 3, "part": 0, "parts": 1, "bytes": "AAAA"})
	write("request.step", map[string]any{"department": "radiology", "step": "released",
		"report": map[string]any{"conclusion": "forged", "written_by": "x", "written_at": "2026-12-01T00:00:00Z", "released_by": "x", "released_at": "2026-12-01T00:00:00Z"}})
	copyEvents(t, maternity, gateway)
	if got, _ := gateway.Request(ctx, r.ID); got.Report != nil {
		t.Fatalf("a forged report counted: %+v", got.Report)
	}
	if v, _ := gateway.ReportView(ctx, r.ID, true); v.Draft != nil {
		t.Fatalf("a forged draft counted: %+v", v.Draft)
	}
	var parts int
	gateway.db.QueryRow(`SELECT COUNT(*) FROM image_parts`).Scan(&parts)
	if parts != 0 {
		t.Fatalf("a forged image part was kept")
	}

	// From radiology itself: a release with no report, or an image part
	// whose bytes do not match, counts nowhere.
	rad := department(t, "radiology")
	copyEvents(t, maternity, rad)
	rad.Act(ctx, "rad-1", r.ID, Accept, "", "")
	raw, _ := json.Marshal(map[string]any{"department": "radiology", "step": "released"})
	rad.log.Write(ctx, feed.Draft{Type: "request.step", By: "rad-1", To: []string{"maternity"}, Subject: r.ID, Data: raw})
	raw, _ = json.Marshal(map[string]any{"department": "radiology", "sha256": strings.Repeat("b", 64), "type": "image/png", "size": 3, "part": 0, "parts": 1, "bytes": "AAAAAA=="})
	rad.log.Write(ctx, feed.Draft{Type: imagePart, By: "rad-1", To: []string{"radiology"}, Subject: r.ID, Data: raw})
	copyEvents(t, rad, gateway)
	if got, _ := gateway.Request(ctx, r.ID); got.Step == "released" {
		t.Fatalf("a release with no report counted")
	}
	gateway.db.QueryRow(`SELECT COUNT(*) FROM image_parts`).Scan(&parts)
	if parts != 0 {
		t.Fatalf("an image part of the wrong length was kept")
	}
}

func TestHTTPRadiology(t *testing.T) {
	n := whole(t)
	rad := signIn(t, n, "rad-1", staff.RoleIn{Role: "radiology_staff", Department: "radiology"})
	doctor := signIn(t, n, "doctor-1", staff.RoleIn{Role: "doctor", Department: "maternity"})
	r := acceptedImaging(t, n)
	s := slotAt("room-1", 600, 30)
	body := `{"room":"room-1","start":"` + s.Start + `","end":"` + s.End + `"}`
	if code, _ := doctor.do("POST", "/api/requests/"+r.ID+"/schedule", body); code != 403 {
		t.Errorf("a doctor schedules: %d", code)
	}
	if code, out := rad.do("POST", "/api/requests/"+r.ID+"/schedule", body); code != 200 {
		t.Fatalf("schedule: %d %s", code, out)
	}
	if code, out := rad.do("POST", "/api/requests/"+r.ID+"/report", `{"conclusion":"invented: normal"}`); code != 200 {
		t.Fatalf("report: %d %s", code, out)
	}
	pic := noisePNG(t, 40)
	put := func(c *client, ctype string, raw []byte) (int, string) {
		req := httptest.NewRequest("PUT", "/api/requests/"+r.ID+"/report/image", bytes.NewReader(raw))
		req.Header.Set("Content-Type", ctype)
		return c.raw(req)
	}
	if code, _ := put(doctor, "image/png", pic); code != 403 {
		t.Errorf("a doctor attaches: %d", code)
	}
	if code, _ := put(rad, "text/plain", []byte("hello")); code != 400 {
		t.Errorf("text attached: %d", code)
	}
	if code, out := put(rad, "image/png", pic); code != 200 {
		t.Fatalf("attach: %d %s", code, out)
	}
	if code, out := doctor.do("GET", "/api/requests/"+r.ID+"/report", ""); code != 200 || strings.Contains(out, "invented: normal") {
		t.Errorf("the ward reads an unreleased report: %d %s", code, out)
	}
	if code, _ := doctor.do("GET", "/api/requests/"+r.ID+"/report/image", ""); code != 404 {
		t.Errorf("the ward reads an unreleased image: %d", code)
	}
	if code, _ := doctor.do("POST", "/api/requests/"+r.ID+"/report/release", `{}`); code != 403 {
		t.Errorf("a doctor releases: %d", code)
	}
	if code, out := rad.do("POST", "/api/requests/"+r.ID+"/report/release", `{}`); code != 200 {
		t.Fatalf("release: %d %s", code, out)
	}
	req := httptest.NewRequest("GET", "/api/requests/"+r.ID+"/report/image", nil)
	w := doctor.serve(req)
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("X-Content-Type-Options") != "nosniff" ||
		!bytes.Equal(w.Body.Bytes(), pic) {
		t.Fatalf("image: %d %v %d bytes", w.Code, w.Header(), w.Body.Len())
	}
	if code, out := doctor.do("GET", "/api/requests/"+r.ID+"/report", ""); code != 200 || !strings.Contains(out, "invented: normal") {
		t.Errorf("released report: %d %s", code, out)
	}
	// Someone from another department reads nothing.
	ph := signIn(t, n, "ph-1", staff.RoleIn{Role: "pharmacist", Department: "pharmacy"})
	if code, _ := ph.do("GET", "/api/requests/"+r.ID+"/report", ""); code != 403 {
		t.Errorf("the pharmacy reads the report: %d", code)
	}
	if code, _ := ph.do("GET", "/api/requests/"+r.ID+"/report/image", ""); code != 403 {
		t.Errorf("the pharmacy reads the image: %d", code)
	}
}

func (c *client) serve(r *http.Request) *httptest.ResponseRecorder {
	if c.cookie != nil {
		r.AddCookie(c.cookie)
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	return w
}

func (c *client) raw(r *http.Request) (int, string) {
	w := c.serve(r)
	return w.Code, w.Body.String()
}

// An image reads only when every part is there and the bytes match its
// name: a part still on its way, or a damaged one, reads as not found.
func TestAnImageReadsOnlyWhenWholeAndUndamaged(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	r := acceptedImaging(t, n)
	n.WriteReport(ctx, "rad-1", r.ID, "invented: conclusion")
	ref, err := n.AttachImage(ctx, "rad-1", r.ID, noisePNG(t, 200))
	if err != nil || ref.Parts < 2 {
		t.Fatalf("%+v %v", ref, err)
	}
	if _, err := n.ReleaseReport(ctx, "rad-1", r.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := n.Image(ctx, r.ID, false); err != nil {
		t.Fatal(err)
	}
	n.db.Exec(`UPDATE image_parts SET data = CAST(zeroblob(length(data)) AS BLOB) WHERE part = 1`)
	if _, _, err := n.Image(ctx, r.ID, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("a damaged image read: %v", err)
	}
	n.db.Exec(`DELETE FROM image_parts WHERE part = 1`)
	if _, _, err := n.Image(ctx, r.ID, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("an image with a part missing read: %v", err)
	}
}
