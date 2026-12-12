package hospital

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"image"
	_ "image/jpeg" // the two image types a report may carry
	_ "image/png"
	"io"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

// A report's text and image are typed in radiology and stay there until the
// report is released. The image travels in parts, each in one feed event,
// because an event holds at most feed.MaxData bytes.
const (
	imagingReport = "imaging.report_entered"
	imagePart     = "imaging.image_part"

	MaxImage      = 2 << 20 // bytes
	partSize      = 45000   // raw bytes per part: base64 and the rest fit in feed.MaxData
	maxParts      = (MaxImage + partSize - 1) / partSize
	maxConclusion = 4000
	maxSide       = 4096 // pixels: a bigger image is refused before decoding it
)

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ImageRef names one image by its bytes.
type ImageRef struct {
	SHA256 string `json:"sha256"`
	Type   string `json:"type"` // image/png or image/jpeg
	Size   int    `json:"size"`
	Parts  int    `json:"parts"`
}

// ImagingReport is a released report.
type ImagingReport struct {
	Conclusion string    `json:"conclusion"`
	Image      *ImageRef `json:"image,omitempty"`
	WrittenBy  string    `json:"written_by"`
	WrittenAt  string    `json:"written_at"`
	ReleasedBy string    `json:"released_by"`
	ReleasedAt string    `json:"released_at"`
}

// SharedReport is all of a report another hospital may receive: the written
// conclusion. The image stays in the hospital (M2-10).
type SharedReport struct {
	Conclusion string `json:"conclusion"`
	ReleasedAt string `json:"released_at"`
}

// Shared is what may leave the hospital.
func (r ImagingReport) Shared() SharedReport {
	return SharedReport{Conclusion: r.Conclusion, ReleasedAt: r.ReleasedAt}
}

// ReportDraft is a report not yet released.
type ReportDraft struct {
	Conclusion string    `json:"conclusion"`
	By         string    `json:"written_by"`
	At         string    `json:"written_at"`
	Image      *ImageRef `json:"image,omitempty"`
}

// ReportView is what a person may read of a report.
type ReportView struct {
	Released *ImagingReport `json:"released"`
	Draft    *ReportDraft   `json:"draft,omitempty"` // only for radiology
}

type reportData struct {
	Department string `json:"department"`
	Conclusion string `json:"conclusion"`
}

type partData struct {
	Department string `json:"department"`
	ImageRef
	Part  int    `json:"part"`
	Bytes []byte `json:"bytes"`
}

func (ref ImageRef) valid() bool {
	return sha256Hex.MatchString(ref.SHA256) && (ref.Type == "image/png" || ref.Type == "image/jpeg") &&
		ref.Size >= 1 && ref.Size <= MaxImage && ref.Parts == (ref.Size+partSize-1)/partSize
}

func (r *ImagingReport) valid() bool {
	c, ok := cleanText(r.Conclusion, maxConclusion)
	return ok && c != "" && r.WrittenBy != "" && r.ReleasedBy != "" && (r.Image == nil || r.Image.valid())
}

// checkImage verifies the exact bytes: a complete PNG or JPEG, at most 2 MB
// and 4096 pixels a side, with nothing after its end.
func checkImage(raw []byte) (string, error) {
	bad := invalid("one PNG or JPEG image of at most 2 MB and %d pixels a side", maxSide)
	if len(raw) == 0 || len(raw) > MaxImage {
		return "", bad
	}
	typ := http.DetectContentType(raw)
	pngEnd := []byte{0, 0, 0, 0, 'I', 'E', 'N', 'D', 0xAE, 0x42, 0x60, 0x82}
	switch {
	case typ == "image/png" && bytes.HasSuffix(raw, pngEnd):
	case typ == "image/jpeg" && bytes.HasSuffix(raw, []byte{0xFF, 0xD9}):
	default:
		return "", bad
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || "image/"+format != typ || cfg.Width > maxSide || cfg.Height > maxSide {
		return "", bad
	}
	if _, _, err := image.Decode(bytes.NewReader(raw)); err != nil {
		return "", bad
	}
	return typ, nil
}

// reportable loads an imaging request this node works on, whose report is
// not released yet.
func (s *Service) reportable(ctx context.Context, tx *sql.Tx, id string) (Request, error) {
	r, err := loadRequest(ctx, tx, id)
	if err != nil {
		return r, err
	}
	switch {
	case !slices.Contains(s.here, r.To):
		return r, ErrNotHere
	case r.Kind != "imaging":
		return r, invalid("not an imaging request")
	case r.State != Accepted && r.State != InProgress:
		return r, invalid("not possible from %s", r.State)
	case r.Report != nil:
		return r, invalid("the report is already released")
	}
	return r, nil
}

// WriteReport keeps the written conclusion inside radiology. Writing again
// replaces it until release.
func (s *Service) WriteReport(ctx context.Context, by, id, conclusion string) (ReportDraft, error) {
	conclusion, ok := cleanText(conclusion, maxConclusion)
	if !ok || conclusion == "" {
		return ReportDraft{}, invalid("a conclusion of at most %d letters", maxConclusion)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ReportDraft{}, err
	}
	defer tx.Rollback()
	if _, err := s.reportable(ctx, tx, id); err != nil {
		return ReportDraft{}, err
	}
	if err := s.appendApply(ctx, tx, []string{"radiology"}, by, imagingReport, id, reportData{Department: "radiology", Conclusion: conclusion}); err != nil {
		return ReportDraft{}, err
	}
	return ReportDraft{Conclusion: conclusion, By: by, At: s.now().Format(time.RFC3339)}, tx.Commit()
}

// AttachImage keeps one image inside radiology. The newest one counts.
func (s *Service) AttachImage(ctx context.Context, by, id string, raw []byte) (ImageRef, error) {
	typ, err := checkImage(raw)
	if err != nil {
		return ImageRef{}, err
	}
	sum := sha256.Sum256(raw)
	ref := ImageRef{SHA256: hex.EncodeToString(sum[:]), Type: typ, Size: len(raw), Parts: (len(raw) + partSize - 1) / partSize}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ImageRef{}, err
	}
	defer tx.Rollback()
	if _, err := s.reportable(ctx, tx, id); err != nil {
		return ImageRef{}, err
	}
	if err := s.sendImage(ctx, tx, []string{"radiology"}, by, id, ref, raw); err != nil {
		return ImageRef{}, err
	}
	return ref, tx.Commit()
}

func (s *Service) sendImage(ctx context.Context, tx *sql.Tx, to []string, by, id string, ref ImageRef, raw []byte) error {
	for i := range ref.Parts {
		part := raw[i*partSize : min((i+1)*partSize, len(raw))]
		if err := s.appendApply(ctx, tx, to, by, imagePart, id, partData{Department: "radiology", ImageRef: ref, Part: i, Bytes: part}); err != nil {
			return err
		}
	}
	return nil
}

// ReleaseReport sends the report, with its image, to the care team.
func (s *Service) ReleaseReport(ctx context.Context, by, id string) (Request, error) {
	d := requestData{Step: "released"}
	return s.work(ctx, by, id, reqStep, &d, func(tx *sql.Tx, r Request) error {
		if _, err := s.reportable(ctx, tx, id); err != nil {
			return err
		}
		draft, err := latestReport(ctx, tx, id)
		if errors.Is(err, ErrNotFound) {
			return invalid("no report was written")
		}
		if err != nil {
			return err
		}
		if draft.Image != nil {
			raw, err := imageBytes(ctx, tx, id, *draft.Image)
			if err != nil {
				return err
			}
			if err := s.sendImage(ctx, tx, []string{r.From}, by, id, *draft.Image, raw); err != nil {
				return err
			}
		}
		d.Report = &ImagingReport{Conclusion: draft.Conclusion, Image: draft.Image, WrittenBy: draft.By, WrittenAt: draft.At,
			ReleasedBy: by, ReleasedAt: s.now().Format(time.RFC3339)}
		return nil
	})
}

// latestReport is the newest conclusion and the newest complete image.
func latestReport(ctx context.Context, q querier, id string) (ReportDraft, error) {
	var d ReportDraft
	err := q.QueryRowContext(ctx, `SELECT conclusion, by, at FROM imaging_drafts WHERE request = ? ORDER BY rowid DESC LIMIT 1`, id).
		Scan(&d.Conclusion, &d.By, &d.At)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	if err != nil {
		return d, err
	}
	var ref ImageRef
	err = q.QueryRowContext(ctx, `SELECT sha256, type, size, parts FROM image_parts WHERE request = ?
		GROUP BY sha256 HAVING COUNT(*) = MAX(parts) ORDER BY MAX(rowid) DESC LIMIT 1`, id).Scan(&ref.SHA256, &ref.Type, &ref.Size, &ref.Parts)
	switch {
	case err == nil:
		d.Image = &ref
	case !errors.Is(err, sql.ErrNoRows):
		return d, err
	}
	return d, nil
}

// imageBytes puts an image's parts together and checks them against its
// name. Missing parts (still on their way) read as not found.
func imageBytes(ctx context.Context, q querier, id string, ref ImageRef) ([]byte, error) {
	rows, err := q.QueryContext(ctx, `SELECT data FROM image_parts WHERE request = ? AND sha256 = ? ORDER BY part`, id, ref.SHA256)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var raw []byte
	n := 0
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		raw = append(raw, b...)
		n++
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	if n != ref.Parts || len(raw) != ref.Size || hex.EncodeToString(sum[:]) != ref.SHA256 || http.DetectContentType(raw) != ref.Type {
		return nil, ErrNotFound
	}
	return raw, nil
}

// applyImaging keeps report drafts and image parts, only from radiology.
func applyImaging(ctx context.Context, tx *sql.Tx, from []string, e feed.Event) error {
	switch e.Type {
	case imagingReport:
		var d reportData
		if err := strict(e.Data, &d); err != nil {
			return invalid("%v", err)
		}
		c, ok := cleanText(d.Conclusion, maxConclusion)
		if d.Department != "radiology" || !slices.Contains(from, d.Department) || !ok || c == "" {
			return invalid("%v may not write reports", from)
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO imaging_drafts (id, request, conclusion, at, by) VALUES (?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
			e.ID, e.Subject, d.Conclusion, e.At, e.By)
		return err
	case imagePart:
		var d partData
		if err := strict(e.Data, &d); err != nil {
			return invalid("%v", err)
		}
		if d.Department != "radiology" || !slices.Contains(from, d.Department) {
			return invalid("%v may not send report images", from)
		}
		want := min(partSize, d.Size-d.Part*partSize)
		if !d.ImageRef.valid() || d.Part < 0 || d.Part >= d.Parts || len(d.Bytes) != want {
			return invalid("bad image part")
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO image_parts (request, sha256, part, parts, type, size, data, at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (request, sha256, part) DO NOTHING`,
			e.Subject, d.SHA256, d.Part, d.Parts, d.Type, d.Size, d.Bytes, e.At)
		return err
	}
	return invalid("unknown event %q", e.Type)
}

// ReportView gives the released report, and the draft only to radiology.
func (s *Service) ReportView(ctx context.Context, id string, radiology bool) (ReportView, error) {
	r, err := loadRequest(ctx, s.db, id)
	if err != nil {
		return ReportView{}, err
	}
	v := ReportView{Released: r.Report}
	if radiology && r.Report == nil {
		d, err := latestReport(ctx, s.db, id)
		if err == nil {
			v.Draft = &d
		} else if !errors.Is(err, ErrNotFound) {
			return v, err
		}
	}
	return v, nil
}

// Image gives the released report's image, or radiology's newest draft one.
func (s *Service) Image(ctx context.Context, id string, radiology bool) (string, []byte, error) {
	r, err := loadRequest(ctx, s.db, id)
	if err != nil {
		return "", nil, err
	}
	var ref *ImageRef
	switch {
	case r.Report != nil:
		ref = r.Report.Image
	case radiology:
		d, err := latestReport(ctx, s.db, id)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return "", nil, err
		}
		ref = d.Image
	}
	if ref == nil {
		return "", nil, ErrNotFound
	}
	raw, err := imageBytes(ctx, s.db, id, *ref)
	return ref.Type, raw, err
}

// --- HTTP ---

func (s *Service) imagingRoutes(mux *http.ServeMux) {
	// The person must work in radiology with the right to report.
	radiology := func(h func(w http.ResponseWriter, r *http.Request, p staff.Person)) http.Handler {
		return s.staff.Require(staff.ReportImaging, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, _ := staff.Signed(r.Context())
			if !p.CanIn(staff.ReportImaging, "radiology") {
				s.deny(w, r, p, staff.ReportImaging)
				return
			}
			h(w, r, p)
		}))
	}
	// Reading: the two departments of the request.
	reader := func(h func(w http.ResponseWriter, r *http.Request, p staff.Person, req Request)) http.Handler {
		return s.staff.Require(staff.ReadIdentity, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, _ := staff.Signed(r.Context())
			req, err := loadRequest(r.Context(), s.db, r.PathValue("id"))
			if err != nil {
				s.fail(w, err)
				return
			}
			if !p.WorksIn(req.From) && !p.WorksIn(req.To) {
				s.deny(w, r, p, staff.ReadClinical)
				return
			}
			h(w, r, p, req)
		}))
	}
	mux.Handle("POST /api/requests/{id}/report", radiology(func(w http.ResponseWriter, r *http.Request, p staff.Person) {
		var in struct {
			Conclusion string `json:"conclusion"`
		}
		if !read(w, r, &in) {
			return
		}
		got, err := s.WriteReport(r.Context(), p.ID, r.PathValue("id"), in.Conclusion)
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	}))
	mux.Handle("PUT /api/requests/{id}/report/image", radiology(func(w http.ResponseWriter, r *http.Request, p staff.Person) {
		t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if t != "image/png" && t != "image/jpeg" {
			refuse(w, http.StatusBadRequest, "bad_request", "Send one PNG or JPEG image.")
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxImage))
		if err != nil {
			refuse(w, http.StatusRequestEntityTooLarge, "too_large", "The image is over 2 MB.")
			return
		}
		got, err := s.AttachImage(r.Context(), p.ID, r.PathValue("id"), raw)
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	}))
	mux.Handle("POST /api/requests/{id}/report/release", radiology(func(w http.ResponseWriter, r *http.Request, p staff.Person) {
		if !read(w, r, &struct{}{}) {
			return
		}
		got, err := s.ReleaseReport(r.Context(), p.ID, r.PathValue("id"))
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	}))
	mux.Handle("GET /api/requests/{id}/report", reader(func(w http.ResponseWriter, r *http.Request, p staff.Person, req Request) {
		v, err := s.ReportView(r.Context(), req.ID, p.WorksIn("radiology"))
		if err == nil {
			err = s.viewed(r, req.Patient, "imaging report "+req.ID)
		}
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, v)
	}))
	mux.Handle("GET /api/requests/{id}/report/image", reader(func(w http.ResponseWriter, r *http.Request, p staff.Person, req Request) {
		typ, raw, err := s.Image(r.Context(), req.ID, p.WorksIn("radiology"))
		if err == nil {
			err = s.viewed(r, req.Patient, "image "+req.ID)
		}
		if err != nil {
			s.fail(w, err)
			return
		}
		h := w.Header()
		h.Set("Content-Type", typ)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
		w.Write(raw)
	}))
}
