package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/network/invite"
	"github.com/Devfest-alger/resilient-hospital/internal/network/join"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

// The administrator's screen for new hospitals (#182): invite one, and
// approve or refuse join requests, read as text. Same steps as the commands
// (#180, #181), with the person's staff number in the audit.
//
//	GET  /api/hospitals                                 the trusted list and every door's requests
//	POST /api/hospitals/invitations                     {"name": "D"}
//	POST /api/hospitals/requests/{at}/{id}/approve      {"fingerprint": "..."}
//	POST /api/hospitals/requests/{at}/{id}/refuse
type hospitalsView struct {
	Version   uint64         `json:"version"`
	Hospitals []string       `json:"hospitals"`
	Here      string         `json:"here"`
	Requests  []join.Waiting `json:"requests"`
}

func hospitalRoutes(hospital string, g *gatewayNetwork, book *invite.Book, door *join.Door, trail *audit.Log, s *staff.Service, log *slog.Logger) func(*http.ServeMux) {
	reply := func(w http.ResponseWriter, data any, status int, code, message string) {
		type failure struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		v := struct {
			Data  any      `json:"data"`
			Error *failure `json:"error"`
		}{Data: data}
		if code != "" {
			v.Error = &failure{code, message}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v)
	}
	by := func(r *http.Request) audit.Record {
		p, _ := staff.Signed(r.Context())
		return audit.Record{Who: p.ID, Role: staff.Administrator}
	}
	write := func(r *http.Request) func(ctx context.Context, action, decision, reason string) error {
		who := by(r)
		return func(ctx context.Context, action, decision, reason string) error {
			_, err := trail.Append(context.WithoutCancel(ctx), audit.Record{Who: who.Who, Role: who.Role, Action: action, Decision: decision, Reason: reason})
			return err
		}
	}
	clean := func(ws []join.Waiting) []join.Waiting {
		for i := range ws {
			ws[i].Draft = nil // the screen reads text; the gateway keeps the bytes
		}
		return ws
	}
	body := func(w http.ResponseWriter, r *http.Request, into any) bool {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(into); err != nil {
			reply(w, nil, http.StatusBadRequest, "invalid", "Not a valid request.")
			return false
		}
		return true
	}
	return func(mux *http.ServeMux) {
		mux.Handle("GET /api/hospitals", s.Require(staff.ManagePeers, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			l, err := door.Base(r.Context())
			if err != nil {
				reply(w, nil, http.StatusServiceUnavailable, "unavailable", err.Error())
				return
			}
			all, err := everyDoor(r.Context(), hospital, g, door, log)
			if err != nil {
				reply(w, nil, http.StatusServiceUnavailable, "unavailable", err.Error())
				return
			}
			reply(w, hospitalsView{Version: l.Version(), Hospitals: l.Hospitals(), Here: hospital, Requests: clean(all)}, http.StatusOK, "", "")
		})))
		mux.Handle("POST /api/hospitals/invitations", s.Require(staff.ManagePeers, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				Name string `json:"name"`
			}
			if !body(w, r, &in) {
				return
			}
			a := makeInvite(r.Context(), book, trail, in.Name, by(r), log)
			if a.Problem != "" {
				reply(w, nil, http.StatusBadRequest, "invalid", a.Problem)
				return
			}
			reply(w, a, http.StatusOK, "", "")
		})))
		mux.Handle("POST /api/hospitals/requests/{at}/{id}/approve", s.Require(staff.ManagePeers, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				Fingerprint string `json:"fingerprint"`
			}
			if !body(w, r, &in) {
				return
			}
			ask := signAsk{At: r.PathValue("at"), ID: r.PathValue("id"), Fingerprint: in.Fingerprint}
			got, err := approveAudited(r.Context(), hospital, g, door, ask, write(r), log)
			got.Draft = nil
			if err != nil {
				code, status := "refused", http.StatusConflict
				if errors.Is(err, join.ErrUnknown) {
					code, status = "not_found", http.StatusNotFound
				}
				reply(w, got, status, code, err.Error())
				return
			}
			reply(w, got, http.StatusOK, "", "")
		})))
		mux.Handle("POST /api/hospitals/requests/{at}/{id}/refuse", s.Require(staff.ManagePeers, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			at, id := r.PathValue("at"), r.PathValue("id")
			p, _ := staff.Signed(r.Context())
			if at != hospital {
				// Another hospital's door: not signing is the refusal. It is
				// written here, so this hospital's audit says who refused.
				if err := write(r)(r.Context(), "join_refuse", "allowed", "refused the join request "+id+" held at "+at+": this hospital does not sign"); err != nil {
					reply(w, nil, http.StatusServiceUnavailable, "not_recorded", "Not recorded in the audit.")
					return
				}
				reply(w, join.Waiting{ID: id, At: at, State: join.Pending}, http.StatusOK, "", "")
				return
			}
			got, err := door.Refuse(r.Context(), id, p.ID)
			got.Draft = nil
			switch {
			case errors.Is(err, join.ErrUnknown):
				reply(w, nil, http.StatusNotFound, "not_found", err.Error())
			case err != nil:
				reply(w, got, http.StatusConflict, "refused", err.Error())
			default:
				reply(w, got, http.StatusOK, "", "")
			}
		})))
	}
}
