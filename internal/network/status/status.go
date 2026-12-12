// Package status tells staff which hospitals can be reached now, and how many
// messages wait for each (#9). Each gateway asks the other hospitals in the
// background; what it learns is kept in memory only, so a restart starts
// again with "never seen".
package status

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

const (
	// Asking every 10 seconds is 360 requests an hour to each hospital, a tenth
	// of the peer port's quota, and a stopped hospital is seen within 15.
	defaultEvery   = 10 * time.Second
	defaultTimeout = 5 * time.Second
	// How long an answer counts. A check that stopped running must not leave
	// a hospital shown as reachable.
	defaultWindow = 30 * time.Second
)

// Peer is what staff see about one other hospital.
type Peer struct {
	Name      string    `json:"name"`
	Reachable bool      `json:"reachable"`
	LastSeen  time.Time `json:"last_seen"` // the zero time: never since this program started
	Waiting   int       `json:"waiting"`   // messages waiting to be sent to it
}

// Tracker asks the other hospitals and remembers the last answers.
type Tracker struct {
	// Self is this hospital: it is not listed.
	Self string
	// Ask checks one hospital, and fails when it does not answer as itself.
	Ask func(ctx context.Context, to string) error
	// Hospitals reads the signed list: names come from there, never from a peer.
	Hospitals func() ([]string, error)
	// Waiting counts the messages waiting for each hospital.
	Waiting func(ctx context.Context) (map[string]int, error)

	Every, Timeout, Window time.Duration // zero: the defaults above
	Logger                 *slog.Logger

	mu    sync.Mutex
	seen  map[string]time.Time // the last answer of each hospital
	right map[string]bool      // whether the last check succeeded
}

func (t *Tracker) every() time.Duration   { return orDefault(t.Every, defaultEvery) }
func (t *Tracker) timeout() time.Duration { return orDefault(t.Timeout, defaultTimeout) }
func (t *Tracker) window() time.Duration  { return orDefault(t.Window, defaultWindow) }

func orDefault(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return d
}

func (t *Tracker) logger() *slog.Logger {
	if t.Logger != nil {
		return t.Logger
	}
	return slog.New(slog.DiscardHandler)
}

// Run checks the other hospitals until ctx ends. A hospital that does not
// answer never delays the check of another.
func (t *Tracker) Run(ctx context.Context) {
	for {
		t.check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(t.every()):
		}
	}
}

func (t *Tracker) check(ctx context.Context) {
	names, err := t.Hospitals()
	if err != nil {
		// Without the signed list nobody is known: show nobody as reachable.
		t.logger().Warn("network status: cannot read the signed list", "error", err)
		t.mu.Lock()
		t.right = nil
		t.mu.Unlock()
		return
	}
	var wg sync.WaitGroup
	for _, name := range names {
		if name == t.Self {
			continue
		}
		wg.Go(func() {
			ask, cancel := context.WithTimeout(ctx, t.timeout())
			defer cancel()
			err := t.Ask(ask, name)
			if ctx.Err() != nil {
				return
			}
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.seen == nil {
				t.seen, t.right = map[string]time.Time{}, map[string]bool{}
			}
			t.right[name] = err == nil
			if err == nil {
				t.seen[name] = time.Now()
			}
		})
	}
	wg.Wait()
}

// Snapshot says what is known now about every other hospital in the signed
// list, in the order of the list (by name). A hospital is reachable when its last check succeeded,
// not longer ago than the window. An error means no answer at all.
func (t *Tracker) Snapshot(ctx context.Context) ([]Peer, error) {
	names, err := t.Hospitals()
	if err != nil {
		return nil, err
	}
	waiting, err := t.Waiting(ctx)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	out := []Peer{}
	for _, name := range names {
		if name == t.Self {
			continue
		}
		seen := t.seen[name]
		out = append(out, Peer{
			Name:      name,
			Reachable: t.right[name] && now.Sub(seen) <= t.window(),
			LastSeen:  seen,
			Waiting:   waiting[name],
		})
	}
	return out, nil
}

// Handler answers with the snapshot as JSON. It does no sign-in check: the
// caller wraps it, because who may see it is decided by the staff service.
func (t *Tracker) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		all, err := t.Snapshot(r.Context())
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			t.logger().Error("network status", "error", err)
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(map[string]any{"data": nil, "error": map[string]string{"code": "error", "message": "Something went wrong."}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"data": all, "error": nil})
	})
}
