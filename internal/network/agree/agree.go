// Package agree keeps one list of entries that is the same, in the same order,
// in every hospital. There is no central server: an entry is agreed when two of
// the three hospitals stored it (Raft, through hashicorp/raft).
//
// Entries are only bytes here. Whether one is acceptable is decided in #40.
//
// It protects against hospitals that stop or are cut off, not against one that
// cheats.
package agree

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hashicorp/go-hclog"
	"github.com/hashicorp/raft"
	raftboltdb "github.com/hashicorp/raft-boltdb/v2"
	"go.etcd.io/bbolt"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
	"github.com/Devfest-alger/resilient-hospital/internal/network/peer"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
)

const (
	// Folder is the name inside the node's data folder. It is kept or lost as a
	// whole: a hospital without it starts empty and receives everything again.
	Folder = "agreement"
	// MaxEntry leaves room for the largest sealed entry.
	MaxEntry = envelope.MaxContent + 64<<10

	// Wait is how long Propose waits for the others.
	Wait = 8 * time.Second

	needed = 3 // hospitals, to start
)

var (
	ErrEntry = errors.New("agree: the entry is empty or too large")
	// ErrNotAgreed means "not known to be agreed": keep the entry and propose
	// it again later. Proposing it twice is harmless.
	ErrNotAgreed = errors.New("agree: not agreed yet")
)

func checkEntry(entry []byte) error {
	if len(entry) == 0 || len(entry) > MaxEntry {
		return ErrEntry
	}
	return nil
}

// Options of New. Only Address is required.
type Options struct {
	// Address says where a hospital's peer port is, as host:port.
	Address func(hospital string) (string, error)
	Every   time.Duration      // between two tries at starting or catching up
	Tune    func(*raft.Config) // for tests
	Logger  *slog.Logger
}

// Agreement is this hospital's part in the agreement.
type Agreement struct {
	name    string
	dir     string
	peer    *peer.Peer
	list    func() (*directory.List, error)
	opt     Options
	log     *slog.Logger
	entries *entries

	running    atomic.Pointer[running]
	ready      atomic.Bool // it knows whether it took part before
	before     atomic.Bool // it took part before
	recovering atomic.Bool
}

type running struct {
	*raft.Raft
	stream *stream
}

// New adds the agreement to p's peer port, so call it before p.Server. Nothing
// happens until Run.
func New(name, data string, p *peer.Peer, list func() (*directory.List, error), opt Options) (*Agreement, error) {
	if opt.Every == 0 {
		opt.Every = time.Second
	}
	if opt.Logger == nil {
		opt.Logger = slog.New(slog.DiscardHandler)
	}
	a := &Agreement{name: name, dir: filepath.Join(data, Folder), peer: p, list: list, opt: opt, log: opt.Logger}
	if err := os.MkdirAll(a.dir, 0o700); err != nil {
		return nil, err
	}
	var err error
	if a.entries, err = openEntries(a.dir, func() (envelope.Directory, error) { return list() }, a.log); err != nil {
		return nil, fmt.Errorf("agreement: %w", err)
	}
	p.HandleProtocol(protocol, func(conn net.Conn, caller string) {
		r := a.running.Load()
		if r == nil || !a.voter(r, caller) {
			return
		}
		r.stream.take(conn)
	})
	a.routes()
	return a, nil
}

// voter reports whether a hospital is one of those that agree. One that only
// joined the list later may not steer the agreement.
func (a *Agreement) voter(r *running, hospital string) bool {
	c := r.GetConfiguration()
	if c.Error() != nil {
		return false
	}
	servers := c.Configuration().Servers
	return len(servers) == 0 || // it lost its disk, and does not know yet
		slices.ContainsFunc(servers, func(s raft.Server) bool { return string(s.ID) == hospital })
}

func (a *Agreement) marker() string { return filepath.Join(a.dir, "recovering") }

// Run takes part in the agreement until ctx ends. It closes the Agreement.
func (a *Agreement) Run(ctx context.Context) error {
	defer a.entries.db.Close()
	defer a.entries.stop()

	bolt, err := raftboltdb.New(raftboltdb.Options{
		Path:        filepath.Join(a.dir, "raft.db"),
		BoltOptions: &bbolt.Options{Timeout: 2 * time.Second},
	})
	if err != nil {
		return fmt.Errorf("agreement: %w", err)
	}
	defer bolt.Close()

	config := raft.DefaultConfig()
	config.LocalID = raft.ServerID(a.name)
	config.Logger = a.raftLogger()
	if a.opt.Tune != nil {
		a.opt.Tune(config)
	}
	snaps, err := raft.NewFileSnapshotStoreWithLogger(a.dir, 2, config.Logger)
	if err != nil {
		return fmt.Errorf("agreement: %w", err)
	}

	old, err := raft.HasExistingState(bolt, bolt, snaps)
	if err != nil {
		return fmt.Errorf("agreement: %w", err)
	}
	if _, err := os.Stat(a.marker()); err == nil {
		old = true
		a.recovering.Store(true)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("agreement: %w", err)
	}
	took, err := tookPart(bolt, snaps)
	if err != nil {
		return fmt.Errorf("agreement: %w", err)
	}
	// Started but nothing agreed (#102): the others may still start too.
	a.before.Store(took || a.recovering.Load())
	a.ready.Store(true)

	var voters []string
	if !old {
		if voters, err = a.begin(ctx); err != nil {
			return nil // ctx ended
		}
		if voters == nil {
			if err := os.WriteFile(a.marker(), nil, 0o600); err != nil {
				return fmt.Errorf("agreement: %w", err)
			}
			a.recovering.Store(true)
		}
	}

	stopped := make(chan struct{})
	defer close(stopped)
	stream := newStream(a)
	transport := newCautious(raft.NewNetworkTransportWithConfig(&raft.NetworkTransportConfig{
		Stream: stream, MaxPool: 3, Timeout: 10 * time.Second, Logger: config.Logger,
	}), &a.recovering, stopped)
	defer transport.Close()

	if voters != nil {
		var c raft.Configuration
		for _, v := range voters {
			c.Servers = append(c.Servers, raft.Server{ID: raft.ServerID(v), Address: raft.ServerAddress(v)})
		}
		if err := raft.BootstrapCluster(config, bolt, bolt, snaps, transport, c); err != nil {
			return fmt.Errorf("agreement: %w", err)
		}
	}
	r, err := raft.NewRaft(config, a.entries, bolt, bolt, snaps, transport)
	if err != nil {
		return fmt.Errorf("agreement: %w", err)
	}
	a.running.Store(&running{r, stream})
	a.log.Info("agreement started", "catching_up", a.recovering.Load())

	if a.recovering.Load() {
		a.catchUp(ctx, r)
	}
	<-ctx.Done()
	a.entries.stop()
	return r.Shutdown().Error()
}

// tookPart reports whether a hospital's disk holds more than the first list of
// voters. Nothing can be agreed without a leader, and a leader's first act is
// to write an entry after that list, on itself and then on most hospitals.
func tookPart(logs raft.LogStore, snaps raft.SnapshotStore) (bool, error) {
	last, err := logs.LastIndex()
	if err != nil {
		return false, err
	}
	kept, err := snaps.List()
	return last > 1 || len(kept) > 0, err
}

// begin decides how a hospital with nothing on its disk starts. Either nobody
// has started yet, and it returns the hospitals that will agree; or another
// one has, so this one lost its disk (or is late): it returns nil.
//
// It needs every hospital's answer to say "nobody". Guessing would let a
// hospital that lost its disk forget what it had stored.
func (a *Agreement) begin(ctx context.Context) ([]string, error) {
	for said := ""; ; {
		voters, why := a.ask(ctx)
		if why == "" {
			return voters, nil
		}
		if why != said {
			a.log.Warn("agreement not started yet", "reason", why)
			said = why
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(a.opt.Every):
		}
	}
}

func (a *Agreement) ask(ctx context.Context) (voters []string, why string) {
	voters, err := a.voters()
	if err != nil {
		return nil, err.Error()
	}
	for _, other := range voters {
		if other == a.name {
			continue
		}
		s, err := a.status(ctx, other)
		switch {
		case err != nil:
			why = fmt.Sprintf("hospital %s does not answer", other)
		case s.Before:
			a.log.Warn("the others already agree: catching up before voting", "hospital", other)
			return nil, ""
		case !slices.Equal(s.Voters, voters):
			why = fmt.Sprintf("hospital %s has another list of hospitals", other)
		}
	}
	return voters, why
}

func (a *Agreement) voters() ([]string, error) {
	l, err := a.list()
	if err != nil {
		return nil, fmt.Errorf("signed list: %w", err)
	}
	voters := l.Hospitals()
	if len(voters) < needed {
		return nil, fmt.Errorf("the signed list has %d hospitals, agreement needs %d", len(voters), needed)
	}
	if !slices.Contains(voters, a.name) {
		return nil, errors.New("this hospital is not in the signed list")
	}
	return voters, nil
}

// catchUp lets a hospital that lost its disk vote again, once it holds
// everything that was agreed. A leader proves it still leads and that an entry
// of its own time is agreed: everything agreed before comes earlier.
func (a *Agreement) catchUp(ctx context.Context, r *raft.Raft) {
	tick := time.NewTicker(a.opt.Every)
	defer tick.Stop()
	var until uint64
	asked := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if !asked {
			_, leader := r.LeaderWithID()
			if leader == "" || string(leader) == a.name {
				continue
			}
			if err := a.call(ctx, string(leader), http.MethodGet, "/peer/agreement/confirmed", nil, &until); err != nil {
				a.log.Warn("catching up", "error", err)
				continue
			}
			asked = true
		}
		// What is saved, not what Raft has handed over: Raft counts an entry
		// applied before it is saved (#102).
		if saved, err := a.entries.saved(ctx); err != nil || saved < until {
			continue
		}
		if err := os.Remove(a.marker()); err != nil {
			a.log.Error("catching up", "error", err)
			continue
		}
		a.recovering.Store(false)
		a.log.Info("caught up: this hospital votes again")
		return
	}
}

// Propose asks the hospitals to agree on an entry. It returns the entry's
// position once it is agreed and saved here. Proposing the same entry again
// gives the same position.
func (a *Agreement) Propose(ctx context.Context, entry []byte) (uint64, error) {
	if err := checkEntry(entry); err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, Wait)
	defer cancel()
	r := a.running.Load()
	if r == nil {
		return 0, fmt.Errorf("%w: not started", ErrNotAgreed)
	}
	var err error
	switch leader := r.waitLeader(ctx); leader {
	case "":
		err = errors.New("no hospital leads")
	case a.name:
		_, err = a.apply(ctx, r, entry)
	default:
		err = a.call(ctx, leader, http.MethodPost, "/peer/agreement/entries", entry, new(Result))
	}
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrNotAgreed, err)
	}
	position, err := a.entries.wait(ctx, entry)
	if err != nil {
		return 0, fmt.Errorf("%w: agreed, but not saved here yet: %v", ErrNotAgreed, err)
	}
	return position, nil
}

// waitLeader names the leader, or "" if there is none before ctx ends.
func (r *running) waitLeader(ctx context.Context) string {
	for {
		if _, leader := r.LeaderWithID(); leader != "" {
			return string(leader)
		}
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// apply runs on the leader.
func (a *Agreement) apply(ctx context.Context, r *running, entry []byte) (uint64, error) {
	f := r.Apply(entry, time.Second)
	done := make(chan error, 1)
	go func() { done <- f.Error() }()
	select {
	case err := <-done:
		if err != nil {
			return 0, err
		}
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	switch v := f.Response().(type) {
	case uint64:
		return v, nil
	case error:
		return 0, v
	default:
		return 0, fmt.Errorf("agree: unexpected answer %T", v)
	}
}

// Decision returns the answer every hospital gave the entry at a position.
func (a *Agreement) Decision(ctx context.Context, position uint64) (rules.Decision, error) {
	return a.entries.decision(ctx, position)
}

// AgreedList is the last agreed list of hospitals (#179), or nil before any.
// Applying it is #172.
func (a *Agreement) AgreedList(ctx context.Context) ([]byte, error) {
	return rules.AgreedList(ctx, a.entries.db)
}

// Entries returns at most limit agreed entries after a position.
func (a *Agreement) Entries(ctx context.Context, after uint64, limit int) ([]Entry, error) {
	return a.entries.list(ctx, after, limit)
}

// Result is where an entry was agreed, and the answer.
type Result struct {
	Position uint64 `json:"position"`
	rules.Decision
}

// Line describes an agreed entry, without its content.
type Line struct {
	Position uint64 `json:"position"`
	Hash     string `json:"hash"` // SHA-256
	Size     int    `json:"size"`
	rules.Decision
}

// Status is where a hospital is in the agreement.
type Status struct {
	Hospital   string   `json:"hospital"`
	Before     bool     `json:"before"` // it has taken part
	Voters     []string `json:"voters"`
	Leader     string   `json:"leader"` // "" when nobody leads
	CatchingUp bool     `json:"catching_up"`
	Position   uint64   `json:"position"` // of its last agreed entry
}

// Status of this hospital.
func (a *Agreement) Status(ctx context.Context) (Status, error) {
	s := Status{Hospital: a.name, Before: a.before.Load(), CatchingUp: a.recovering.Load()}
	s.Voters, _ = a.voters()
	if r := a.running.Load(); r != nil {
		_, leader := r.LeaderWithID()
		s.Leader = string(leader)
		// Starting writes index 1 in time 1. More means that votes or entries
		// were given.
		s.Before = s.Before || r.LastIndex() > 1 || r.CurrentTerm() > 1
	}
	s.Before = s.Before || s.CatchingUp
	var err error
	s.Position, err = a.entries.last(ctx)
	return s, err
}

func (a *Agreement) status(ctx context.Context, hospital string) (s Status, err error) {
	err = a.call(ctx, hospital, http.MethodGet, "/peer/agreement", nil, &s)
	return s, err
}

func (a *Agreement) call(ctx context.Context, hospital, method, path string, body []byte, out any) error {
	address, err := a.opt.Address(hospital)
	if err != nil {
		return err
	}
	raw, err := a.peer.Call(ctx, hospital, address, method, path, body, 4<<10)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// routes of the peer port. Only listed hospitals reach them.
func (a *Agreement) routes() {
	answer := func(w http.ResponseWriter, v any, err error) {
		if err != nil {
			a.log.Info("agreement", "error", err)
			code := http.StatusServiceUnavailable
			if errors.Is(err, ErrEntry) {
				code = http.StatusBadRequest
			}
			http.Error(w, "not now", code)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	a.peer.Handle("GET /peer/agreement", func(w http.ResponseWriter, r *http.Request, _ string) {
		if !a.ready.Load() {
			answer(w, nil, errors.New("not started"))
			return
		}
		s, err := a.Status(r.Context())
		answer(w, s, err)
	})
	// The leader says how far a hospital that lost its disk must read.
	a.peer.Handle("GET /peer/agreement/confirmed", func(w http.ResponseWriter, req *http.Request, _ string) {
		r := a.running.Load()
		if r == nil {
			answer(w, nil, errors.New("not started"))
			return
		}
		// The Barrier returns once everything agreed before it is saved
		// here: then what is saved here is everything agreed.
		err := r.VerifyLeader().Error()
		if err == nil {
			err = r.Barrier(5 * time.Second).Error()
		}
		var saved uint64
		if err == nil {
			saved, err = a.entries.saved(req.Context())
		}
		answer(w, saved, err)
	})
	a.peer.Handle("POST /peer/agreement/entries", func(w http.ResponseWriter, req *http.Request, caller string) {
		entry, err := io.ReadAll(http.MaxBytesReader(w, req.Body, MaxEntry+1))
		if err != nil || checkEntry(entry) != nil {
			answer(w, nil, ErrEntry)
			return
		}
		ctx, cancel := context.WithTimeout(req.Context(), Wait)
		defer cancel()
		r := a.running.Load()
		var position uint64
		switch {
		case caller == a.name: // the command "hospital agree"
			position, err = a.Propose(ctx, entry)
		case r == nil || !a.voter(r, caller):
			err = errors.New("not a hospital that agrees")
		default: // never passed on again: two hospitals could each think the other leads
			position, err = a.apply(ctx, r, entry)
		}
		var d rules.Decision
		if err == nil {
			d, err = a.Decision(ctx, position)
		}
		answer(w, Result{position, d}, err)
	})
	a.peer.Handle("GET /peer/agreement/entries", func(w http.ResponseWriter, req *http.Request, caller string) {
		if caller != a.name {
			http.Error(w, "refused", http.StatusForbidden)
			return
		}
		all, err := a.Entries(req.Context(), 0, 1000)
		out := []Line{}
		for _, e := range all {
			out = append(out, Line{e.Position, fmt.Sprintf("%x", sha256.Sum256(e.Bytes)), len(e.Bytes), e.Decision})
		}
		answer(w, out, err)
	})
}

// raftLogger writes Raft's warnings in the program's log.
func (a *Agreement) raftLogger() hclog.Logger {
	return hclog.New(&hclog.LoggerOptions{Output: lines{a.log}, Level: hclog.Warn, DisableTime: true})
}

type lines struct{ log *slog.Logger }

func (l lines) Write(p []byte) (int, error) {
	l.log.Warn("raft", "says", strings.TrimSpace(string(p)))
	return len(p), nil
}
