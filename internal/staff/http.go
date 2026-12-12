package staff

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/lanhttps"
)

// Routes adds the sign-in and, on the gateway, the staff routes.
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/session", s.postSession)
	mux.HandleFunc("GET /api/session", s.signedIn(func(w http.ResponseWriter, r *http.Request) {
		p, _ := Signed(r.Context())
		answer(w, p)
	}))
	// The screen calls this while the person types or moves the mouse.
	mux.HandleFunc("POST /api/session/active", s.signedIn(func(w http.ResponseWriter, _ *http.Request) { answer(w, "ok") }))
	mux.HandleFunc("POST /api/session/lock", func(w http.ResponseWriter, r *http.Request) {
		s.lock(s.token(r))
		answer(w, "ok")
	})
	mux.HandleFunc("DELETE /api/session", func(w http.ResponseWriter, r *http.Request) {
		s.signOut(s.token(r))
		http.SetCookie(w, &http.Cookie{Name: s.cookie, Path: "/", MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
		answer(w, "ok")
	})
	if !s.gateway {
		return
	}
	mux.Handle("GET /api/staff", s.Require(ManageStaff, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		all, err := list(r.Context(), s.db)
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, all)
	})))
	mux.Handle("POST /api/staff", s.Require(ManageStaff, http.HandlerFunc(s.postStaff)))
	mux.Handle("POST /api/staff/{id}/disable", s.Require(ManageStaff, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := Signed(r.Context())
		if err := s.Disable(r.Context(), p.ID, r.PathValue("id")); err != nil {
			s.fail(w, err)
			return
		}
		answer(w, "ok")
	})))
}

type personKey struct{}

// Signed returns the person a request comes from, inside Require.
func Signed(ctx context.Context) (Person, bool) {
	p, ok := ctx.Value(personKey{}).(Person)
	return p, ok
}

// Require runs next only for a signed-in person whose role allows the action.
// A refusal is recorded. Every route that does something uses it.
func (s *Service) Require(a Action, next http.Handler) http.Handler {
	return s.signedIn(func(w http.ResponseWriter, r *http.Request) {
		p, _ := Signed(r.Context())
		if !p.Can(a) {
			if _, err := s.audit.Append(r.Context(), audit.Record{
				Who: p.ID, Role: p.roleNames(), Action: string(a), Decision: audit.Denied, Reason: "the role does not allow it",
			}); err != nil {
				s.logger.Error("cannot record a refusal", "err", err)
			}
			refuse(w, http.StatusForbidden, "no_access", "Your role does not allow this.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// SignedIn runs next only for a signed-in person, whatever their role: for
// what is no medical data and no action, such as the network status.
func (s *Service) SignedIn(next http.Handler) http.Handler { return s.signedIn(next.ServeHTTP) }

func (s *Service) signedIn(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		active := r.Method != http.MethodGet && r.Method != http.MethodHead
		p, err := s.who(r.Context(), s.token(r), active)
		if err != nil {
			s.fail(w, err)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), personKey{}, p)))
	}
}

func (s *Service) token(r *http.Request) string {
	c, err := r.Cookie(s.cookie)
	if err != nil {
		return ""
	}
	return c.Value
}

func (s *Service) postSession(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID       string `json:"id"`
		Password string `json:"password"`
	}
	if !read(w, r, &in) {
		return
	}
	token, p, err := s.SignIn(r.Context(), in.ID, in.Password)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.signOut(s.token(r)) // the one this replaces
	c, err := lanhttps.SessionCookie(s.cookie, token, shift)
	if err != nil {
		s.signOut(token)
		s.fail(w, err)
		return
	}
	http.SetCookie(w, c)
	answer(w, p)
}

func (s *Service) postStaff(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID       string   `json:"id"`
		Name     string   `json:"name"`
		Password string   `json:"password"`
		Roles    []RoleIn `json:"roles"`
		Enable   bool     `json:"enable"`
	}
	if !read(w, r, &in) {
		return
	}
	p, _ := Signed(r.Context())
	if err := s.Save(r.Context(), p.ID, Account{ID: in.ID, Name: in.Name, Roles: in.Roles}, in.Password, in.Enable); err != nil {
		s.fail(w, err)
		return
	}
	answer(w, "ok")
}

// read decodes a small JSON body. Asking for the JSON type also stops plain
// forms on other sites.
func read(w http.ResponseWriter, r *http.Request, v any) bool {
	t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	dec.DisallowUnknownFields()
	if t != "application/json" || dec.Decode(v) != nil {
		refuse(w, http.StatusBadRequest, "bad_request", "The request is not valid.")
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		refuse(w, http.StatusBadRequest, "bad_request", "The request is not valid.")
		return false
	}
	return true
}

func (s *Service) fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrWait):
		refuse(w, http.StatusTooManyRequests, "wait", "Too many wrong passwords. Wait 5 minutes.")
	case errors.Is(err, ErrSignIn):
		refuse(w, http.StatusUnauthorized, "wrong", "Wrong number or password.")
	case errors.Is(err, ErrLocked):
		refuse(w, http.StatusUnauthorized, "locked", "The session is locked.")
	case errors.Is(err, ErrSignedOut):
		refuse(w, http.StatusUnauthorized, "signed_out", "Sign in first.")
	case errors.Is(err, ErrNotFound):
		refuse(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, ErrInvalid):
		refuse(w, http.StatusBadRequest, "invalid", err.Error())
	case errors.Is(err, ErrDisabled), errors.Is(err, ErrLastAdmin):
		refuse(w, http.StatusConflict, "conflict", err.Error())
	default:
		s.logger.Error("staff", "err", err)
		refuse(w, http.StatusInternalServerError, "error", "Something went wrong.")
	}
}

type failure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type reply struct {
	Data  any      `json:"data"`
	Error *failure `json:"error"`
}

func answer(w http.ResponseWriter, data any) { send(w, http.StatusOK, reply{Data: data}) }

func refuse(w http.ResponseWriter, status int, code, message string) {
	send(w, status, reply{Error: &failure{code, message}})
}

func send(w http.ResponseWriter, status int, v reply) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
