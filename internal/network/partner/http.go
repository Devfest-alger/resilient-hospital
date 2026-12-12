package partner

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
	"github.com/Devfest-alger/resilient-hospital/internal/network/shared"
	"github.com/Devfest-alger/resilient-hospital/internal/quarantine"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

// Server is a sponsor's staff relay, not a partner login. Staff carry signed
// result files from the laboratory. The node's API wraps these routes in
// cross-origin protection, as for its other state-changing staff routes.
type Server struct {
	Partners *Partners
	Staff    *staff.Service
	Files    *shared.Files
	Logger   *slog.Logger
}

func (s *Server) Routes(mux *http.ServeMux) {
	for pattern, handler := range map[string]http.HandlerFunc{
		"POST /api/partners/grants":                          s.grant,
		"GET /api/partners/{partner}/work":                   s.work,
		"POST /api/partners/results":                         s.receive,
		"GET /api/partners/held":                             s.held,
		"POST /api/partners/{partner}/results/{id}/decision": s.decide,
		"POST /api/partners/{partner}/results/{id}/share":    s.share,
	} {
		mux.Handle(pattern, s.Staff.Require(staff.ShareFile, handler))
	}
}

// errNotRecorded: a read could not be written to the audit, so nothing is
// sent, as on every other read (503).
var errNotRecorded = errors.New("the read could not be recorded")

func (s *Server) reply(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		code, message := http.StatusInternalServerError, "Something went wrong."
		switch {
		case errors.Is(err, errNotRecorded):
			code, message = http.StatusServiceUnavailable, "This read could not be written to the audit, so nothing is shown."
		case errors.Is(err, hospital.ErrInvalid):
			code, message = http.StatusBadRequest, "Invalid reason: "+hospital.ReasonHeader+", percent-encoded, at most 200 characters, one line."
		case errors.Is(err, ErrRefused):
			code, message = http.StatusForbidden, "Refused."
		case errors.Is(err, ErrNotAccepted), errors.Is(err, quarantine.ErrMismatch), errors.Is(err, quarantine.ErrNoOpenOrder), errors.Is(err, quarantine.ErrAlreadyDecided):
			code, message = http.StatusConflict, "Not accepted for this patient."
		case errors.Is(err, shared.ErrNoFile), errors.Is(err, quarantine.ErrNotFound):
			code, message = http.StatusNotFound, "Not found."
		case errors.Is(err, quarantine.ErrInvalid):
			code, message = http.StatusBadRequest, "Invalid decision."
		default:
			logger := s.Logger
			if logger == nil {
				logger = slog.Default()
			}
			logger.Error("partner relay", "err", err)
		}
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(map[string]string{"error": message})
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"data": v})
}

func (s *Server) read(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxMessage))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		var extra any
		if dec.Decode(&extra) != io.EOF {
			err = errors.New("trailing JSON")
		}
	}
	if err != nil {
		http.Error(w, "Invalid JSON.", http.StatusBadRequest)
		return false
	}
	return true
}

func (s *Server) grant(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Partner string `json:"partner"`
		Request string `json:"request"`
	}
	if !s.read(w, r, &in) {
		return
	}
	p, _ := staff.Signed(r.Context())
	s.reply(w, nil, s.Partners.Grant(r.Context(), p, in.Partner, in.Request))
}
func (s *Server) work(w http.ResponseWriter, r *http.Request) {
	out, err := s.Partners.Ask(r.Context(), r.PathValue("partner"), r.URL.Query().Get("kind"), r.URL.Query().Get("patient"))
	s.reply(w, out, err)
}
func (s *Server) receive(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxMessage))
	if err != nil {
		s.reply(w, nil, s.Partners.refuse(r.Context(), "unknown", role, "", "partner.result", "message exceeds limit"))
		return
	}
	s.reply(w, nil, s.Partners.Receive(r.Context(), raw))
}
func (s *Server) held(w http.ResponseWriter, r *http.Request) {
	limit, offset := 50, 0
	var err error
	if raw := r.URL.Query().Get("limit"); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil {
			s.reply(w, nil, quarantine.ErrInvalid)
			return
		}
	}
	if raw := r.URL.Query().Get("offset"); raw != "" {
		offset, err = strconv.Atoi(raw)
		if err != nil {
			s.reply(w, nil, quarantine.ErrInvalid)
			return
		}
	}
	out, err := s.Partners.Held.PendingPage(r.Context(), limit, offset)
	// A held payload is the partner's signed result, readable medical
	// content: shown only to staff who can share, its content never logged.
	// The read itself is (law 25-11, art. 41 bis 3): no line, no list.
	if err == nil {
		by, _ := staff.Signed(r.Context())
		var reason string
		if reason, err = hospital.Reason(r, by); err == nil {
			if s.Partners.record(r.Context(), by.ID, roles(by), "", "view", audit.Allowed,
				fmt.Sprintf("partner results held, page from %d (%s)", offset, reason)) != nil {
				err = errNotRecorded
			}
		}
	}
	s.reply(w, out, err)
}
func (s *Server) decide(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action  quarantine.Action `json:"action"`
		Patient string            `json:"patient"`
		Note    string            `json:"note"`
	}
	if !s.read(w, r, &in) {
		return
	}
	p, _ := staff.Signed(r.Context())
	// There is no Create or AcceptDiff bypass for a partner's laboratory result.
	if in.Action != quarantine.Link && in.Action != quarantine.Refuse {
		s.reply(w, nil, quarantine.ErrInvalid)
		return
	}
	if len(in.Note) > 1000 {
		s.reply(w, nil, quarantine.ErrInvalid)
		return
	}
	err := s.Partners.Held.Decide(r.Context(), r.PathValue("partner"), r.PathValue("id"), quarantine.Decision{Action: in.Action, PatientID: in.Patient, By: p.ID, Role: roles(p), Note: in.Note})
	s.reply(w, nil, err)
}
func (s *Server) share(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Patient string `json:"patient"`
	}
	if !s.read(w, r, &in) {
		return
	}
	p, _ := staff.Signed(r.Context())
	// The server resolves the file, so a client never supplies a destination
	// file ID. Share independently verifies that binding again.
	var file string
	err := s.Partners.c.DB.QueryRowContext(r.Context(), `SELECT file_id FROM shared_files WHERE patient = ?`, in.Patient).Scan(&file)
	if err != nil {
		s.reply(w, nil, shared.ErrNoFile)
		return
	}
	out, err := s.Partners.Share(r.Context(), s.Files, file, in.Patient, p, r.PathValue("partner"), r.PathValue("id"))
	s.reply(w, out, err)
}
