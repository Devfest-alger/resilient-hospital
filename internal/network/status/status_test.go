package status

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
	"github.com/Devfest-alger/resilient-hospital/internal/network/peer"
	"github.com/Devfest-alger/resilient-hospital/internal/network/queue"
	"github.com/Devfest-alger/resilient-hospital/internal/store"
)

// Invented keys, made from public labels. Never use them outside tests.
func key(label string) ed25519.PrivateKey {
	s := sha256.Sum256([]byte("test peer " + label))
	return ed25519.NewKeyFromSeed(s[:])
}

func member(t *testing.T, name string, n byte) directory.Member {
	t.Helper()
	seed := sha256.Sum256([]byte("test seal " + name))
	sealing, err := envelope.KEM().DeriveKeyPair(seed[:])
	if err != nil {
		t.Fatal(err)
	}
	return directory.Member{
		Name: name, Type: "hospital",
		Address:    netip.AddrFrom4([4]byte{10, 42, n, 1}),
		Range:      netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 42, n, 0}), 24),
		SigningKey: key(name).Public().(ed25519.PublicKey),
		SealingKey: sealing.PublicKey().Bytes(),
		NebulaCA:   string(pem.EncodeToMemory(&pem.Block{Type: "NEBULA CERTIFICATE V2", Bytes: []byte(name)})),
	}
}

func signedList(t *testing.T, names ...string) *directory.List {
	t.Helper()
	c := directory.Content{Version: 1, Founders: []string{"A", "B", "C"}}
	for i, name := range names {
		c.Members = append(c.Members, member(t, name, byte(i+1)))
	}
	raw, err := directory.New(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"A", "B"} {
		if raw, err = directory.Sign(raw, s, key(s)); err != nil {
			t.Fatal(err)
		}
	}
	fp, err := directory.Fingerprint(raw)
	if err != nil {
		t.Fatal(err)
	}
	l, err := directory.Found(raw, fp)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// site is one hospital's peer port, which can be stopped and started again at
// the same address, as a power cut and a restart would.
type site struct {
	t    *testing.T
	p    *peer.Peer
	mu   sync.Mutex // guards addr: the checker reads it while a restart sets it
	addr string
	srv  *http.Server
}

func (s *site) address() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

func newSite(t *testing.T, list *directory.List, name string, as string) *site {
	t.Helper()
	// as is the key the site answers with: the name itself, unless a test
	// makes one hospital pretend to be another.
	p, err := peer.New(as, key(as), func() (*directory.List, error) { return list, nil }, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	s := &site{t: t, p: p}
	t.Cleanup(s.down)
	return s
}

func (s *site) up() {
	s.t.Helper()
	addr := s.address()
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		s.t.Fatal(err)
	}
	s.mu.Lock()
	s.addr = ln.Addr().String()
	s.mu.Unlock()
	s.srv = s.p.Server()
	go s.srv.ServeTLS(ln, "", "")
}

func (s *site) down() {
	if s.srv != nil {
		s.srv.Close()
		s.srv = nil
	}
}

// watcher is hospital A: it asks B and C, and keeps its own outbox.
func watcher(t *testing.T, list *directory.List, where map[string]*site) (*Tracker, *sql.DB) {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), store.File))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	p, err := peer.New("A", key("A"), func() (*directory.List, error) { return list, nil }, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return &Tracker{
		Self:  "A",
		Every: 20 * time.Millisecond,
		Ask: func(ctx context.Context, to string) error {
			s := where[to]
			if s == nil {
				return nil
			}
			_, err := p.Hello(ctx, to, s.address())
			return err
		},
		Hospitals: func() ([]string, error) { return list.Hospitals(), nil },
		Waiting:   func(ctx context.Context) (map[string]int, error) { return queue.WaitingCounts(ctx, db) },
	}, db
}

func enqueue(t *testing.T, db *sql.DB, to string) {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := queue.Enqueue(t.Context(), tx, "A", to, queue.KindNote, []byte("invented"), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
	}
}

func state(t *testing.T, tr *Tracker, name string) Peer {
	t.Helper()
	all, err := tr.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range all {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("%s is not in the status", name)
	return Peer{}
}

// Done when 1 and 2: stop B and A shows it unreachable with its waiting
// messages; start it again and it is reachable.
func TestStopAndRestartAHospital(t *testing.T) {
	list := signedList(t, "A", "B", "C")
	b, c := newSite(t, list, "B", "B"), newSite(t, list, "C", "C")
	b.up()
	c.up()
	a, db := watcher(t, list, map[string]*site{"B": b, "C": c})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	defer func() { cancel(); <-done }()

	eventually(t, "B and C reachable", func() bool { return state(t, a, "B").Reachable && state(t, a, "C").Reachable })
	if p := state(t, a, "B"); p.LastSeen.IsZero() || p.Waiting != 0 {
		t.Errorf("B up: %+v", p)
	}
	seen := state(t, a, "B").LastSeen

	b.down()
	enqueue(t, db, "B")
	enqueue(t, db, "B")
	eventually(t, "B unreachable", func() bool { return !state(t, a, "B").Reachable })
	got := state(t, a, "B")
	if got.Waiting != 2 {
		t.Errorf("waiting = %d, want 2", got.Waiting)
	}
	if got.LastSeen.IsZero() || got.LastSeen.Before(seen) {
		t.Errorf("last seen = %v, was %v: it must stay the last time B answered", got.LastSeen, seen)
	}
	if !state(t, a, "C").Reachable {
		t.Error("C went unreachable when B stopped")
	}

	b.up()
	eventually(t, "B reachable again", func() bool { return state(t, a, "B").Reachable })
	if !state(t, a, "B").LastSeen.After(got.LastSeen) {
		t.Error("last seen did not move on")
	}
	if p := state(t, a, "B"); p.Waiting != 2 {
		t.Errorf("messages still waiting must still be counted: %+v", p)
	}
}

// A hospital is never shown reachable before it answered, and A does not list
// itself.
func TestNeverSeenAndNotSelf(t *testing.T) {
	list := signedList(t, "A", "B", "C")
	a, _ := watcher(t, list, map[string]*site{})
	all, err := a.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].Name != "B" || all[1].Name != "C" {
		t.Fatalf("status = %+v", all)
	}
	for _, p := range all {
		if p.Reachable || !p.LastSeen.IsZero() {
			t.Errorf("never asked yet: %+v", p)
		}
	}
}

// Trust nothing a peer says about itself: a machine that answers at B's
// address with C's key is not B.
func TestAnotherKeyIsNotReachable(t *testing.T) {
	list := signedList(t, "A", "B", "C")
	fake := newSite(t, list, "B", "C") // holds C's key, where B should be
	fake.up()
	a, _ := watcher(t, list, map[string]*site{"B": fake})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	defer func() { cancel(); <-done }()
	time.Sleep(300 * time.Millisecond)
	if p := state(t, a, "B"); p.Reachable || !p.LastSeen.IsZero() {
		t.Errorf("an impostor shows B as reachable: %+v", p)
	}
}

// A check that stops running must not leave a hospital shown reachable.
func TestStaleIsUnreachable(t *testing.T) {
	list := signedList(t, "A", "B", "C")
	b := newSite(t, list, "B", "B")
	b.up()
	a, _ := watcher(t, list, map[string]*site{"B": b})
	a.Window = 150 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	eventually(t, "B reachable", func() bool { return state(t, a, "B").Reachable })
	cancel()
	<-done
	eventually(t, "stale answer no longer reachable", func() bool { return !state(t, a, "B").Reachable })
}

// The checks stay far below the peer port's quota of one hospital.
func TestAsksSlowlyByDefault(t *testing.T) {
	var tr Tracker
	if per := time.Hour / tr.every(); per > peer.RequestsPerHour/4 {
		t.Errorf("%d checks an hour of %d allowed", per, peer.RequestsPerHour)
	}
	if tr.every()+tr.timeout() > 15*time.Second {
		t.Errorf("a stopped hospital would be seen only after %v", tr.every()+tr.timeout())
	}
}

func TestHandlerAnswersJSON(t *testing.T) {
	list := signedList(t, "A", "B", "C")
	a, _ := watcher(t, list, map[string]*site{})
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/network/status", nil))
	var got struct {
		Data []Peer `json:"data"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Data) != 2 || got.Data[0].Name != "B" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("content type %q", w.Header().Get("Content-Type"))
	}
	// An error is a refusal that says nothing about the inside.
	a.Waiting = func(context.Context) (map[string]int, error) { return nil, sql.ErrConnDone }
	w = httptest.NewRecorder()
	a.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/network/status", nil))
	if w.Code != 500 || w.Body.String() == "" || json.Valid(w.Body.Bytes()) && strings.Contains(w.Body.String(), "connection") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}
