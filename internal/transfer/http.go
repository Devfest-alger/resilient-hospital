package transfer

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
	"github.com/Devfest-alger/resilient-hospital/internal/network/shared"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

// Server is the screens' routes of transfers, on the gateway.
type Server struct {
	Transfers *Service
	Staff     *staff.Service
	Logger    *slog.Logger
}

// Routes: each step needs its role. Asking, recording a phone agreement and
// answering are a doctor's; confirming is the director on duty's; admitting
// is the receiving team's.
func (s *Server) Routes(mux *http.ServeMux) {
	mux.Handle("GET /api/transfers", s.Staff.Require(staff.ReadIdentity, http.HandlerFunc(s.list)))
	mux.Handle("GET /api/transfers/{direction}/{id}", s.Staff.Require(staff.ReadIdentity, http.HandlerFunc(s.get)))
	mux.Handle("POST /api/transfers", s.Staff.Require(staff.AskTransfer, http.HandlerFunc(s.ask)))
	mux.Handle("POST /api/transfers/out/{id}/phone", s.Staff.Require(staff.AskTransfer, http.HandlerFunc(s.phone)))
	mux.Handle("POST /api/transfers/out/{id}/confirm", s.Staff.Require(staff.ConfirmMove, http.HandlerFunc(s.confirm)))
	mux.Handle("POST /api/transfers/in/{id}/answer", s.Staff.Require(staff.AskTransfer, http.HandlerFunc(s.answer)))
	mux.Handle("POST /api/transfers/in/{id}/arrive", s.Staff.Require(staff.AcceptPatient, http.HandlerFunc(s.arrive)))
	// #46: the codes printed on the form, and the scanned codes.
	mux.Handle("GET /api/transfers/out/{id}/paper", s.Staff.Require(staff.ReadIdentity, http.HandlerFunc(s.paper)))
	mux.Handle("POST /api/paper/read", s.Staff.Require(staff.ReadClinical, http.HandlerFunc(s.scan(false))))
	mux.Handle("POST /api/paper/submit", s.Staff.Require(staff.ShareFile, http.HandlerFunc(s.scan(true))))
}

func (s *Server) paper(w http.ResponseWriter, r *http.Request) {
	p, _ := staff.Signed(r.Context())
	v, err := s.Transfers.Paper(r.Context(), p.ID, r.PathValue("id"))
	s.reply(w, v, err)
}

func (s *Server) scan(submit bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Entries [][]string `json:"entries"` // each entry: all its codes
		}
		if !s.readUpTo(w, r, &in, 64<<10) {
			return
		}
		p, _ := staff.Signed(r.Context())
		v, err := s.Transfers.ScanPaper(r.Context(), p.ID, in.Entries, submit)
		s.reply(w, v, err)
	}
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	v, err := s.Transfers.List(r.Context(), r.URL.Query().Get("patient"))
	s.reply(w, v, err)
}

func (s *Server) get(w http.ResponseWriter, r *http.Request) {
	d := r.PathValue("direction")
	if d != "in" && d != "out" {
		s.reply(w, nil, ErrNotFound)
		return
	}
	v, err := s.Transfers.Get(r.Context(), d, r.PathValue("id"))
	s.reply(w, v, err)
}

func (s *Server) ask(w http.ResponseWriter, r *http.Request) {
	var in AskIn
	if !s.read(w, r, &in) {
		return
	}
	p, _ := staff.Signed(r.Context())
	v, err := s.Transfers.Ask(r.Context(), p.ID, in)
	s.reply(w, v, err)
}

func (s *Server) phone(w http.ResponseWriter, r *http.Request) {
	var in PhoneIn
	if !s.read(w, r, &in) {
		return
	}
	p, _ := staff.Signed(r.Context())
	v, err := s.Transfers.Phone(r.Context(), p.ID, r.PathValue("id"), in)
	s.reply(w, v, err)
}

func (s *Server) confirm(w http.ResponseWriter, r *http.Request) {
	p, _ := staff.Signed(r.Context())
	v, err := s.Transfers.Confirm(r.Context(), p.ID, r.PathValue("id"))
	s.reply(w, v, err)
}

func (s *Server) answer(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Agreed bool   `json:"agreed"`
		Note   string `json:"note"`
	}
	if !s.read(w, r, &in) {
		return
	}
	p, _ := staff.Signed(r.Context())
	v, err := s.Transfers.Answer(r.Context(), p.ID, r.PathValue("id"), in.Agreed, in.Note)
	s.reply(w, v, err)
}

func (s *Server) arrive(w http.ResponseWriter, r *http.Request) {
	var in ArriveIn
	if !s.read(w, r, &in) {
		return
	}
	p, _ := staff.Signed(r.Context())
	v, err := s.Transfers.Arrive(r.Context(), p.ID, r.PathValue("id"), in)
	s.reply(w, v, err)
}

type failure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (s *Server) read(w http.ResponseWriter, r *http.Request, v any) bool {
	return s.readUpTo(w, r, v, 16<<10)
}

func (s *Server) readUpTo(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		s.send(w, http.StatusBadRequest, nil, &failure{"invalid", "The request is not valid JSON of the expected shape."})
		return false
	}
	return true
}

func (s *Server) reply(w http.ResponseWriter, v any, err error) {
	switch {
	case err == nil:
		s.send(w, http.StatusOK, v, nil)
	case errors.Is(err, ErrNotFound):
		s.send(w, http.StatusNotFound, nil, &failure{"not_found", "No such transfer."})
	case errors.Is(err, hospital.ErrNotFound):
		s.send(w, http.StatusNotFound, nil, &failure{"not_found", "No such patient."})
	case errors.Is(err, ErrState):
		s.send(w, http.StatusConflict, nil, &failure{"wrong_step", "This is not possible at this step of the transfer."})
	case errors.Is(err, hospital.ErrNotHere):
		s.send(w, http.StatusConflict, nil, &failure{"not_here", "Admission does not run on this machine: admit her from the admission screen."})
	case errors.Is(err, shared.ErrNoAccess):
		s.send(w, http.StatusForbidden, nil, &failure{"no_access", "This hospital has no access to the patient's file yet."})
	case errors.Is(err, ErrInvalid), errors.Is(err, hospital.ErrInvalid), errors.Is(err, shared.ErrInvalid):
		s.send(w, http.StatusBadRequest, nil, &failure{"invalid", err.Error()})
	default:
		s.Logger.Error("transfer", "err", err)
		s.send(w, http.StatusInternalServerError, nil, &failure{"error", "Something went wrong."})
	}
}

func (s *Server) send(w http.ResponseWriter, status int, data any, f *failure) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(struct {
		Data  any      `json:"data"`
		Error *failure `json:"error"`
	}{data, f})
}
