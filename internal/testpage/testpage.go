// Package testpage is a small page to watch and test hospitals talking (#24).
// It is a test tool, not the hospital's screens: plain HTML, CSS and
// JavaScript inside the program, no internet needed, invented data only.
//
// Each hospital serves its own page. /side shows A, B and C side by side. With
// Demo set, each page also has a switch that cuts its hospital's network with
// the others; without it, the switch's address does not exist.
package testpage

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/Devfest-alger/resilient-hospital/internal/network/queue"
	"github.com/Devfest-alger/resilient-hospital/internal/network/status"
)

//go:embed static
var static embed.FS

// Server is one hospital's test page.
type Server struct {
	Hospital string
	Peers    func(context.Context) ([]status.Peer, error)
	Send     func(ctx context.Context, to string, text []byte) (string, error)
	Sent     func(context.Context) ([]queue.Outgoing, error)
	Received func(context.Context) ([]queue.Incoming, error)
	// Demo enables the switch. Off by default.
	Demo  bool
	Cut   func(on bool)
	IsCut func() bool
	// Side lists the pages /side shows, such as http://127.0.0.1:8081.
	Side []string
	// Listen is the page's own address. With Side, it gives the only Host
	// names the page answers to.
	Listen string
	Logger *slog.Logger
}

// hosts are the Host headers the page answers to: its own port and those of
// Side, on 127.0.0.1 and localhost. Any other name is refused, so a site that
// points its own name at 127.0.0.1 (DNS rebinding) is not served.
func (s *Server) hosts() map[string]bool {
	ok := map[string]bool{}
	add := func(port string) {
		if port != "" {
			ok["127.0.0.1:"+port], ok["localhost:"+port] = true, true
		}
	}
	if _, port, err := net.SplitHostPort(s.Listen); err == nil {
		add(port)
	}
	for _, page := range s.Side {
		if u, err := url.Parse(page); err == nil {
			add(u.Port())
		}
	}
	return ok
}

// State is what the page shows, every 2 seconds.
type State struct {
	Hospital string        `json:"hospital"`
	Demo     bool          `json:"demo"`
	Cut      bool          `json:"cut"`
	Peers    []status.Peer `json:"peers"`
	Sent     []Sent        `json:"sent"`
	Received []Received    `json:"received"`
}

// Sent is one message this hospital sent.
type Sent struct {
	To    string `json:"to"`
	Text  string `json:"text"`
	At    string `json:"at"`
	State string `json:"state"` // waiting, delivered or failed
}

// Received is one message from another hospital.
type Received struct {
	From string `json:"from"`
	Text string `json:"text"`
	At   string `json:"at"`
}

// Handler serves the page. Safe for a browser: no page of another site can
// act through it, and it is framed only by the side-by-side pages.
func (s *Server) Handler() http.Handler {
	files, _ := fs.Sub(static, "static")
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(files))
	mux.HandleFunc("GET /api/state", s.state)
	mux.HandleFunc("POST /api/send", s.send)
	mux.HandleFunc("GET /side.json", func(w http.ResponseWriter, _ *http.Request) { reply(w, http.StatusOK, s.Side) })
	if s.Demo {
		mux.HandleFunc("POST /api/cut", s.cut)
	} else {
		// Absent, whatever the method.
		mux.HandleFunc("GET /api/cut", http.NotFound)
		mux.HandleFunc("POST /api/cut", http.NotFound)
	}
	hosts := s.hosts()
	frames := strings.Join(append([]string{"'self'"}, s.Side...), " ")
	protect := http.NewCrossOriginProtection()
	return protect.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hosts[strings.ToLower(r.Host)] {
			http.Error(w, "unknown host name", http.StatusMisdirectedRequest)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; frame-src "+frames+"; frame-ancestors "+frames+"; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	}))
}

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	st := State{Hospital: s.Hospital, Demo: s.Demo, Peers: []status.Peer{}, Sent: []Sent{}, Received: []Received{}}
	if s.IsCut != nil {
		st.Cut = s.IsCut()
	}
	var err error
	if st.Peers, err = s.Peers(ctx); err != nil {
		s.fail(w, err)
		return
	}
	out, err := s.Sent(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	for _, m := range out {
		if m.Kind == queue.KindNote {
			st.Sent = append(st.Sent, Sent{m.To, string(m.Body), m.CreatedAt, m.State})
		}
	}
	in, err := s.Received(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	for _, m := range in {
		if m.Kind == queue.KindNote {
			st.Received = append(st.Received, Received{m.From, string(m.Body), m.ReceivedAt})
		}
	}
	reply(w, http.StatusOK, st)
}

func (s *Server) send(w http.ResponseWriter, r *http.Request) {
	var in struct {
		To   string `json:"to"`
		Text string `json:"text"`
	}
	if !read(w, r, &in) {
		return
	}
	if in.To == s.Hospital || strings.TrimSpace(in.Text) == "" || len(in.Text) > 500 {
		reply(w, http.StatusBadRequest, map[string]string{"error": "choose another hospital and type 1 to 500 characters"})
		return
	}
	id, err := s.Send(r.Context(), in.To, []byte(in.Text))
	if err != nil {
		if s.Logger != nil {
			s.Logger.Warn("test page: not sent", "to", in.To, "err", err)
		}
		reply(w, http.StatusBadRequest, map[string]string{"error": "not sent: check the hospital and the text"})
		return
	}
	reply(w, http.StatusOK, map[string]string{"id": id})
}

func (s *Server) cut(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Cut bool `json:"cut"`
	}
	if !read(w, r, &in) {
		return
	}
	s.Cut(in.Cut)
	reply(w, http.StatusOK, map[string]bool{"cut": s.IsCut()})
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	if s.Logger != nil {
		s.Logger.Error("test page", "err", err)
	}
	reply(w, http.StatusInternalServerError, map[string]string{"error": "something went wrong"})
}

// read takes JSON only: a form posted by another site is refused.
func read(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.Header.Get("Content-Type") != "application/json" {
		reply(w, http.StatusUnsupportedMediaType, map[string]string{"error": "JSON only"})
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		reply(w, http.StatusBadRequest, map[string]string{"error": "not the expected JSON"})
		return false
	}
	return true
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
