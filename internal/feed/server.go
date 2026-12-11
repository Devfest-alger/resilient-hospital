package feed

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/Devfest-alger/resilient-hospital/internal/nodetls"
)

// DefaultPageSize is the number of events in one page.
const DefaultPageSize = 100

// Server answers the node's siblings on the node port. It runs behind
// mutual TLS: the reader's name comes from its pinned key, never from what
// it says about itself.
type Server struct {
	Log *Log
	// Names maps each pinned fingerprint to a sibling name.
	Names map[string]string
	// Copies is true on the gateway: it hands a rebuilt node its old events.
	Copies   bool
	PageSize int
	Logger   *slog.Logger
}

// Handler returns the routes of the node port.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /feed", s.feed)
	if s.Copies {
		mux.HandleFunc("GET /copy", s.copy)
	}
	return mux
}

func (s *Server) pageSize() int {
	if s.PageSize <= 0 || s.PageSize > MaxPageSize {
		return DefaultPageSize
	}
	return s.PageSize
}

// reader returns the sibling that sent r, or answers 403 and false.
func (s *Server) reader(w http.ResponseWriter, r *http.Request) (string, bool) {
	name, ok := nodetls.PeerName(r.TLS, s.Names)
	if !ok {
		http.Error(w, "unknown node", http.StatusForbidden)
	}
	return name, ok
}

// after reads the required "after" parameter, or answers 400.
func after(w http.ResponseWriter, r *http.Request) (int64, bool) {
	n, err := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	if err != nil || n < 0 {
		http.Error(w, "after: a number from 0 is required", http.StatusBadRequest)
		return 0, false
	}
	return n, true
}

// feed serves GET /feed?after=N. With &source=S, a reader whose cursor
// belongs to an older life of this node gets an empty page with the new
// source, and starts again from 0. Its receipt is not recorded, because it
// was about another life.
func (s *Server) feed(w http.ResponseWriter, r *http.Request) {
	reader, ok := s.reader(w, r)
	if !ok {
		return
	}
	n, ok := after(w, r)
	if !ok {
		return
	}
	if source := r.URL.Query().Get("source"); source != "" && source != s.Log.Source() {
		writeJSON(w, Page{Source: s.Log.Source(), Events: []Event{}, Next: 0})
		return
	}
	page, err := s.Log.Page(r.Context(), reader, n, s.pageSize())
	if errors.Is(err, errBeyond) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err != nil {
		s.fail(w, r.Context(), "feed", err)
		return
	}
	writeJSON(w, page)
}

// copy serves GET /copy?after=N on the gateway: the events it received from
// the asking node, in any earlier life, in the order it received them.
func (s *Server) copy(w http.ResponseWriter, r *http.Request) {
	reader, ok := s.reader(w, r)
	if !ok {
		return
	}
	n, ok := after(w, r)
	if !ok {
		return
	}
	page, err := s.Log.copyPage(r.Context(), reader, n, s.pageSize())
	if err != nil {
		s.fail(w, r.Context(), "copy", err)
		return
	}
	writeJSON(w, page)
}

func (s *Server) fail(w http.ResponseWriter, ctx context.Context, what string, err error) {
	if s.Logger != nil {
		s.Logger.ErrorContext(ctx, "serving a sibling failed", "route", what, "err", err)
	}
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}
