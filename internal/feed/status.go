package feed

import (
	"net/http"
	"sort"
	"sync"
	"time"
)

// SiblingState is what the banner shows about another node of the hospital.
type SiblingState struct {
	Name      string `json:"name"`
	Reachable bool   `json:"reachable"`
	// UnreachableSince is when the first failure after the last success
	// happened. Empty while reachable, or before the first try.
	UnreachableSince *time.Time `json:"unreachable_since"`
	// LastHeard is the last successful contact, kept across restarts.
	LastHeard *time.Time `json:"last_heard"`
}

// Status tracks which siblings answer. It is safe for concurrent use.
type Status struct {
	mu     sync.Mutex
	states map[string]*SiblingState
}

// NewStatus starts with every sibling not yet reached.
func NewStatus(names []string) *Status {
	s := &Status{states: map[string]*SiblingState{}}
	for _, n := range names {
		s.states[n] = &SiblingState{Name: n}
	}
	return s
}

func (s *Status) state(name string) *SiblingState {
	st, ok := s.states[name]
	if !ok {
		st = &SiblingState{Name: name}
		s.states[name] = st
	}
	return st
}

// heard records a last contact known from before, such as from the
// database. It never moves LastHeard back.
func (s *Status) heard(name string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state(name)
	if st.LastHeard == nil || at.After(*st.LastHeard) {
		st.LastHeard = &at
	}
}

// ok records a successful contact. It returns true if the sibling was not
// reachable before.
func (s *Status) ok(name string, at time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state(name)
	changed := !st.Reachable
	st.Reachable, st.UnreachableSince, st.LastHeard = true, nil, &at
	return changed
}

// failed records a failed contact. It returns true if this starts an outage.
func (s *Status) failed(name string, at time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state(name)
	if st.UnreachableSince != nil {
		return false
	}
	st.Reachable, st.UnreachableSince = false, &at
	return true
}

// Snapshot returns every sibling's state, sorted by name.
func (s *Status) Snapshot() []SiblingState {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SiblingState, 0, len(s.states))
	for _, st := range s.states {
		c := *st
		if c.UnreachableSince != nil {
			t := *c.UnreachableSince
			c.UnreachableSince = &t
		}
		if c.LastHeard != nil {
			t := *c.LastHeard
			c.LastHeard = &t
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Handler serves GET /api/departments/status for the banner, in the screens'
// answer format.
func (s *Status) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, struct {
			Data  []SiblingState `json:"data"`
			Error any            `json:"error"`
		}{s.Snapshot(), nil})
	})
}
