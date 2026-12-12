package shared

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

// Server is the screens' routes of the shared file, on the gateway.
type Server struct {
	Files    *Files
	DB       *sql.DB // the node's: which file is a patient's
	Staff    *staff.Service
	Hospital *hospital.Service
	Audit    hospital.Auditor
	Logger   *slog.Logger
}

// Routes adds the shared file's routes. Nothing is shared but by a person
// whose role allows it, pressing share: no route shares on its own.
func (s *Server) Routes(mux *http.ServeMux) {
	mux.Handle("GET /api/shared/{patient}", s.Staff.Require(staff.ReadClinical, http.HandlerFunc(s.get)))
	mux.Handle("POST /api/shared/{patient}/entries", s.Staff.Require(staff.ShareFile, http.HandlerFunc(s.share)))
	mux.Handle("POST /api/shared/{patient}/access", s.Staff.Require(staff.ShareFile, http.HandlerFunc(s.grant)))
	mux.Handle("POST /api/shared/{patient}/settle", s.Staff.Require(staff.ShareFile, http.HandlerFunc(s.settle)))
	mux.Handle("GET /api/network/queue", s.Staff.Require(staff.ReadClinical, http.HandlerFunc(s.queue)))
	mux.Handle("GET /api/shared/{patient}/fhir", s.Staff.Require(staff.ReadClinical, http.HandlerFunc(s.export)))
}

// status is 200 once agreed, 202 while the entry waits for the others.
func status(r Result) int {
	if r.Answer == Waiting {
		return http.StatusAccepted
	}
	return http.StatusOK
}

// export gives the patient's shared file as a FHIR R4 bundle (M3-20). The
// person gives a reason, as for any view, and the export is recorded first.
func (s *Server) export(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	patient := r.PathValue("patient")
	p, _ := staff.Signed(ctx)
	var roles []string
	for _, x := range p.Roles {
		roles = append(roles, x.Role)
	}
	// The same header as every read: never in the address, which lands in
	// logs and browser history.
	reason, err := hospital.TypedReason(r)
	if err != nil {
		s.fail(w, err)
		return
	}
	// Without a reason, the audit records the refusal and says no.
	if _, err := s.Audit.Append(ctx, audit.Record{Who: p.ID, Role: strings.Join(roles, ", "), Patient: patient,
		Action: "export", Decision: audit.Allowed, Reason: reason}); err != nil {
		if errors.Is(err, audit.ErrReasonRequired) {
			s.send(w, http.StatusBadRequest, nil, &failure{"invalid", "reason: required, at most 200 characters"})
			return
		}
		s.fail(w, err)
		return
	}
	file, err := s.FileOf(ctx, patient, false)
	if err != nil {
		s.fail(w, err)
		return
	}
	all, err := s.Files.Read(ctx, file)
	if err != nil {
		s.fail(w, err)
		return
	}
	bundle, err := FHIR(file, all)
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/fhir+json")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(bundle)
}

// View is a patient's shared file.
type View struct {
	FileID        string    `json:"file_id"`
	Access        []string  `json:"access"`
	Allergies     []Allergy `json:"allergies"`
	Disputed      bool      `json:"disputed"`
	LastConfirmed int64     `json:"last_confirmed_at,omitempty"` // when the others were last heard
	Entries       []Entry   `json:"entries"`
}

func (s *Server) get(w http.ResponseWriter, r *http.Request) {
	file, err := s.FileOf(r.Context(), r.PathValue("patient"), false)
	if err != nil {
		s.fail(w, err)
		return
	}
	all, err := s.Files.Read(r.Context(), file)
	if err != nil {
		if errors.Is(err, ErrNoAccess) {
			p, _ := staff.Signed(r.Context())
			s.denied(r.Context(), p, "file.read", "no access to "+file)
		}
		s.fail(w, err)
		return
	}
	p, _ := staff.Signed(r.Context())
	reason, err := hospital.Reason(r, p)
	if err != nil {
		s.fail(w, err)
		return
	}
	var roles []string
	for _, role := range p.Roles {
		roles = append(roles, role.Role)
	}
	// Law 25-11, art. 41 bis 3: the read is in the audit before anything is
	// sent, or nothing is.
	if _, err := s.Audit.Append(r.Context(), audit.Record{Who: p.ID, Role: strings.Join(roles, ", "), Patient: r.PathValue("patient"),
		Action: "view", Decision: audit.Allowed, Reason: "shared file " + file + " (" + reason + ")"}); err != nil {
		s.Logger.Error("cannot record a read", "err", err)
		s.send(w, http.StatusServiceUnavailable, nil, &failure{"not_recorded", "This read could not be written to the audit, so nothing is shown."})
		return
	}
	disputed := slices.ContainsFunc(all, func(e Entry) bool { return e.State == "disputed" })
	s.send(w, http.StatusOK, View{file, accessOf(all), Allergies(all), disputed, s.Files.confirmed.Load(), all}, nil)
}

// ShareIn is what a person shares. A lab result or an imaging conclusion is
// taken from this hospital's own records, once released, never typed again.
type ShareIn struct {
	Type     string   `json:"type"`
	Text     string   `json:"text"`
	Source   string   `json:"source"` // lab, imaging: the request
	Replaces []string `json:"replaces"`
	// Allergies, for a summary: shown from every version while disputed.
	Allergies []string `json:"allergies"`
}

func (s *Server) share(w http.ResponseWriter, r *http.Request) {
	var in ShareIn
	if !s.read(w, r, &in) {
		return
	}
	ctx := r.Context()
	patient := r.PathValue("patient")
	p, _ := staff.Signed(ctx)
	text, details, err := s.what(ctx, patient, in)
	if err != nil {
		s.fail(w, err)
		return
	}
	file, err := s.FileOf(ctx, patient, true)
	if err == nil {
		var res Result
		if res, err = s.Files.Share(ctx, file, p.ID, in.Type, text, details, in.Replaces); err == nil {
			s.record(ctx, p, "file.share", in.Type+" "+res.EntryID+" in "+file+": "+res.Answer)
			s.send(w, status(res), res, nil)
			return
		}
	}
	s.fail(w, err)
}

// what checks what is shared, and reads it from the hospital's own records.
func (s *Server) what(ctx context.Context, patient string, in ShareIn) (string, any, error) {
	text := strings.TrimSpace(in.Text)
	if len(text) > 4000 {
		return "", nil, fmt.Errorf("%w: %s", ErrInvalid, "text: at most 4,000 characters")
	}
	switch in.Type {
	case "lab", "imaging":
		req, err := s.Hospital.Request(ctx, in.Source)
		if err != nil || req.Patient != patient || req.Kind != in.Type {
			return "", nil, fmt.Errorf("%w: source: a %s request of this patient", ErrInvalid, in.Type)
		}
		if in.Type == "lab" {
			v, err := s.Hospital.Result(ctx, in.Source, false)
			if err != nil || v.Released == nil {
				return "", nil, errNotReleased
			}
			return text, v.Released, nil
		}
		v, err := s.Hospital.ReportView(ctx, in.Source, false)
		if err != nil || v.Released == nil {
			return "", nil, errNotReleased
		}
		return text, v.Released, nil
	case "summary", "care_event", "transfer", "remark":
		if text == "" || in.Source != "" {
			return "", nil, fmt.Errorf("%w: %s", ErrInvalid, "text: required; source: only for lab and imaging")
		}
		if in.Type == "summary" {
			d, err := allergies(in.Allergies)
			return text, d, err
		}
		if len(in.Allergies) > 0 {
			return "", nil, fmt.Errorf("%w: allergies: only in a summary", ErrInvalid)
		}
		return text, nil, nil
	}
	return "", nil, fmt.Errorf("%w: type: one of %s", ErrInvalid, strings.Join(Shareable, ", "))
}

func allergies(list []string) (any, error) {
	if len(list) > 50 {
		return nil, fmt.Errorf("%w: allergies: at most 50", ErrInvalid)
	}
	var out []string
	for _, a := range list {
		if a = strings.TrimSpace(a); a == "" || len(a) > 100 {
			return nil, fmt.Errorf("%w: allergies: each one 1 to 100 characters", ErrInvalid)
		}
		out = append(out, a)
	}
	if out == nil {
		return nil, nil
	}
	return map[string]any{"allergies": out}, nil
}

// settle: the doctor writes the right summary; it replaces the current one
// and every disputed one.
func (s *Server) settle(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text      string   `json:"text"`
		Allergies []string `json:"allergies"`
	}
	if !s.read(w, r, &in) {
		return
	}
	ctx := r.Context()
	p, _ := staff.Signed(ctx)
	text, details, err := s.what(ctx, r.PathValue("patient"), ShareIn{Type: "summary", Text: in.Text, Allergies: in.Allergies})
	if err != nil {
		s.fail(w, err)
		return
	}
	file, err := s.FileOf(ctx, r.PathValue("patient"), false)
	if err == nil {
		var res Result
		if res, err = s.Files.Settle(ctx, file, p.ID, text, details); err == nil {
			s.record(ctx, p, "file.settle", res.EntryID+" in "+file+": "+res.Answer)
			s.send(w, status(res), res, nil)
			return
		}
	}
	s.fail(w, err)
}

func (s *Server) queue(w http.ResponseWriter, r *http.Request) {
	v, err := s.Files.Queue(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	s.send(w, http.StatusOK, v, nil)
}

var errNotReleased = errors.New("only a released result can be shared")

func (s *Server) grant(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Hospital string `json:"hospital"`
	}
	if !s.read(w, r, &in) {
		return
	}
	ctx := r.Context()
	p, _ := staff.Signed(ctx)
	file, err := s.FileOf(ctx, r.PathValue("patient"), false)
	if err == nil {
		var res Result
		if res, err = s.Files.Grant(ctx, file, p.ID, in.Hospital); err == nil {
			s.record(ctx, p, "file.grant", in.Hospital+" "+res.EntryID+" in "+file+": "+res.Answer)
			s.send(w, status(res), res, nil)
			return
		}
	}
	s.fail(w, err)
}

// FileOf finds the patient's file: the one linked here, or the one another
// hospital opened with the same NIN. open: start one if there is none.
func (s *Server) FileOf(ctx context.Context, patient string, open bool) (string, error) {
	d, err := s.Hospital.Get(ctx, patient)
	if err != nil {
		return "", err
	}
	var file string
	err = s.DB.QueryRowContext(ctx, `SELECT file_id FROM shared_files WHERE patient = ?`, patient).Scan(&file)
	if err == nil {
		// Linked when its opening still waited: if the others refused that
		// opening, the file exists for nobody, and the link is dropped.
		if _, rerr := s.Files.Read(ctx, file); !errors.Is(rerr, ErrNoFile) && !(errors.Is(rerr, ErrNoAccess) && s.Files.refusedOpening(ctx, file)) {
			return file, nil
		}
		if _, err := s.DB.ExecContext(ctx, `DELETE FROM shared_files WHERE patient = ?`, patient); err != nil {
			return "", err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if d.NIN != "" {
		file, err = s.Files.Find(ctx, d.NIN)
	} else {
		err = ErrNoFile
	}
	if errors.Is(err, ErrNoFile) && open {
		p, _ := staff.Signed(ctx)
		var res Result
		file, res, err = s.Files.Open(ctx, p.ID, Patient{d.NameFR, d.NameAR, d.Sex, d.BirthDate, d.BirthYear}, d.NIN)
		if err == nil && res.Answer != "accepted" && res.Answer != Waiting {
			err = errors.New("the file was not opened: " + res.Answer + " " + res.Reason)
		}
		if err == nil {
			s.record(ctx, p, "file.open", file+" for patient "+patient)
		}
	}
	if err != nil {
		return "", err
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO shared_files (patient, file_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, patient, file)
	return file, err
}

func (s *Server) record(ctx context.Context, p staff.Person, action, what string) {
	var roles []string
	for _, r := range p.Roles {
		roles = append(roles, r.Role)
	}
	if _, err := s.Audit.Append(ctx, audit.Record{Who: p.ID, Role: strings.Join(roles, ", "), Action: action,
		Decision: audit.Allowed, Reason: what}); err != nil {
		s.Logger.Error("cannot record", "action", action, "err", err)
	}
}

// denied writes a refused request to the audit: who asked, for what.
func (s *Server) denied(ctx context.Context, p staff.Person, action, what string) {
	var roles []string
	for _, r := range p.Roles {
		roles = append(roles, r.Role)
	}
	if _, err := s.Audit.Append(ctx, audit.Record{Who: p.ID, Role: strings.Join(roles, ", "), Action: action,
		Decision: audit.Denied, Reason: what}); err != nil {
		s.Logger.Error("cannot record", "action", action, "err", err)
	}
}

type failure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (s *Server) send(w http.ResponseWriter, status int, data any, f *failure) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(struct {
		Data  any      `json:"data"`
		Error *failure `json:"error"`
	}{data, f})
}

func (s *Server) read(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		s.send(w, http.StatusBadRequest, nil, &failure{"invalid", "The request is not valid JSON of the expected shape."})
		return false
	}
	return true
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, hospital.ErrNotFound):
		s.send(w, http.StatusNotFound, nil, &failure{"not_found", "No such patient."})
	case errors.Is(err, ErrNoFile):
		s.send(w, http.StatusNotFound, nil, &failure{"no_file", "This patient has no shared file yet."})
	case errors.Is(err, ErrNoAccess):
		s.send(w, http.StatusForbidden, nil, &failure{"no_access", "This hospital has no access to the file."})
	case errors.Is(err, errNotReleased):
		s.send(w, http.StatusConflict, nil, &failure{"not_released", err.Error()})
	case errors.Is(err, ErrInvalid), errors.Is(err, hospital.ErrInvalid):
		s.send(w, http.StatusBadRequest, nil, &failure{"invalid", err.Error()})
	default:
		s.Logger.Error("shared file", "err", err)
		s.send(w, http.StatusInternalServerError, nil, &failure{"error", "Something went wrong."})
	}
}
