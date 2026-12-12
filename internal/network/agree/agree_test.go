package agree

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/raft"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
	"github.com/Devfest-alger/resilient-hospital/internal/network/peer"
)

// Invented keys, made from public labels. Never use them outside tests.
func key(label string) ed25519.PrivateKey {
	s := sha256.Sum256([]byte("test agree " + label))
	return ed25519.NewKeyFromSeed(s[:])
}

func signedList(t *testing.T, names ...string) *directory.List {
	t.Helper()
	c := directory.Content{Version: 1, Founders: []string{"A", "B", "C"}}
	for i, name := range names {
		seed := sha256.Sum256([]byte("test seal " + name))
		sealing, err := envelope.KEM().DeriveKeyPair(seed[:])
		if err != nil {
			t.Fatal(err)
		}
		n := byte(i + 1)
		c.Members = append(c.Members, directory.Member{
			Name: name, Type: "hospital",
			Address:    netip.AddrFrom4([4]byte{10, 42, n, 1}),
			Range:      netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 42, n, 0}), 24),
			SigningKey: key(name).Public().(ed25519.PublicKey),
			SealingKey: sealing.PublicKey().Bytes(),
			NebulaCA:   string(pem.EncodeToMemory(&pem.Block{Type: "NEBULA CERTIFICATE V2", Bytes: []byte(name)})),
		})
	}
	raw, err := directory.New(c)
	for _, s := range []string{"A", "B"} {
		if err == nil {
			raw, err = directory.Sign(raw, s, key(s))
		}
	}
	if err != nil {
		t.Fatal(err)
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

func quick(c *raft.Config) {
	c.HeartbeatTimeout, c.ElectionTimeout, c.LeaderLeaseTimeout = 400*time.Millisecond, 400*time.Millisecond, 300*time.Millisecond
	c.CommitTimeout = 20 * time.Millisecond
}

// net3 is three hospitals on this machine, over the real mutual TLS.
type net3 struct {
	t    *testing.T
	tune func(*raft.Config)
	list *directory.List

	mu   sync.Mutex
	at   map[string]string // where each peer port is
	dirs map[string]string
	up   map[string]*Agreement
	halt map[string]func()
	hold map[string]chan struct{} // entries wait for it before being saved
}

func hospitals(t *testing.T, tune func(*raft.Config), start ...string) *net3 {
	t.Helper()
	n := &net3{t: t, tune: tune, list: signedList(t, "A", "B", "C"),
		at: map[string]string{}, dirs: map[string]string{}, up: map[string]*Agreement{}, halt: map[string]func(){}, hold: map[string]chan struct{}{}}
	for _, h := range []string{"A", "B", "C"} {
		n.dirs[h] = t.TempDir()
	}
	for _, h := range start {
		n.start(h)
	}
	t.Cleanup(func() {
		for h := range n.dirs {
			n.stop(h)
		}
	})
	return n
}

func (n *net3) listed() (*directory.List, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.list, nil
}

func (n *net3) start(h string) {
	n.t.Helper()
	list := n.listed
	p, err := peer.New(h, key(h), list, slog.New(slog.DiscardHandler))
	if err != nil {
		n.t.Fatal(err)
	}
	a, err := New(h, n.dirs[h], p, list, Options{
		Every: 50 * time.Millisecond, Tune: n.tune,
		Address: func(to string) (string, error) {
			n.mu.Lock()
			defer n.mu.Unlock()
			if n.at[to] == "" {
				return "", errors.New("off")
			}
			return n.at[to], nil
		},
	})
	if err != nil {
		n.t.Fatal(err)
	}
	n.mu.Lock()
	a.entries.hold = n.hold[h]
	n.mu.Unlock()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		n.t.Fatal(err)
	}
	srv := p.Server()
	go srv.ServeTLS(ln, "", "")
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- a.Run(ctx) }()
	n.mu.Lock()
	defer n.mu.Unlock()
	n.at[h], n.up[h] = ln.Addr().String(), a
	n.halt[h] = func() {
		srv.Close()
		cancel()
		if err := <-ended; err != nil {
			n.t.Errorf("%s: %v", h, err)
		}
	}
}

func (n *net3) stop(h string) {
	n.mu.Lock()
	halt := n.halt[h]
	delete(n.halt, h)
	delete(n.up, h)
	delete(n.at, h)
	n.mu.Unlock()
	if halt != nil {
		halt()
	}
}

// loseDisk removes all that a hospital kept about the agreement.
func (n *net3) loseDisk(h string) {
	n.t.Helper()
	if err := os.RemoveAll(filepath.Join(n.dirs[h], Folder)); err != nil {
		n.t.Fatal(err)
	}
}

func (n *net3) until(what string, ok func() bool) {
	n.t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			n.t.Fatalf("never happened: %s", what)
		}
	}
}

func (n *net3) leader() string {
	for h, a := range n.up {
		if r := a.running.Load(); r != nil && r.State() == raft.Leader {
			return h
		}
	}
	return ""
}

func (n *net3) ready() string {
	n.t.Helper()
	n.until("a leader", func() bool { return n.leader() != "" })
	return n.leader()
}

// agree proposes until it works, as the queue (#8) will.
func (n *net3) agree(h, text string) uint64 {
	n.t.Helper()
	var position uint64
	var err error
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if position, err = n.up[h].Propose(context.Background(), []byte(text)); err == nil {
			return position
		}
		if time.Now().After(end) {
			n.t.Fatalf("%s: %v", h, err)
		}
	}
}

func (n *net3) texts(h string) (out []string) {
	all, err := n.up[h].Entries(context.Background(), 0, 10000)
	if err != nil {
		n.t.Fatal(err)
	}
	for i, e := range all {
		if e.Position != uint64(i+1) {
			n.t.Fatalf("%s: position %d at place %d", h, e.Position, i+1)
		}
		out = append(out, string(e.Bytes))
	}
	return out
}

// same waits until these hospitals hold exactly this list.
func (n *net3) same(want []string, hs ...string) {
	n.t.Helper()
	for _, h := range hs {
		n.until(fmt.Sprintf("%s holds %d entries", h, len(want)), func() bool { return len(n.texts(h)) >= len(want) })
		if got := n.texts(h); !slices.Equal(got, want) {
			n.t.Fatalf("%s: %q, want %q", h, got, want)
		}
	}
}

// Done when: all three show an entry at the same position.
func TestAllShowTheSamePosition(t *testing.T) {
	n := hospitals(t, quick, "A", "B", "C")
	n.ready()
	var want []string
	for i, h := range []string{"A", "B", "C", "A", "B", "C"} {
		text := fmt.Sprintf("invented %d", i)
		want = append(want, text)
		if got := n.agree(h, text); got != uint64(i+1) {
			t.Fatalf("%s proposed entry %d: position %d", h, i+1, got)
		}
		// Told only once it is saved here.
		if got := n.texts(h); !slices.Contains(got, text) {
			t.Fatalf("%s was told %q is agreed, but does not have it", h, text)
		}
	}
	n.same(want, "A", "B", "C")
	for _, h := range []string{"A", "B", "C"} { // again
		if got := n.agree(h, "invented 2"); got != 3 {
			t.Errorf("proposed again by %s: position %d", h, got)
		}
	}
	n.same(want, "A", "B", "C")
	for _, bad := range [][]byte{nil, make([]byte, MaxEntry+1)} {
		if _, err := n.up["B"].Propose(context.Background(), bad); err != ErrEntry {
			t.Errorf("%d bytes: %v", len(bad), err)
		}
	}
}

func TestManyAtOnce(t *testing.T) {
	// Sixty proposals at once, on a machine that may be busy: slower heartbeats
	// keep a late one from costing the leader its place mid-commit (#162).
	calm := func(c *raft.Config) {
		quick(c)
		c.HeartbeatTimeout, c.ElectionTimeout, c.LeaderLeaseTimeout = 1500*time.Millisecond, 1500*time.Millisecond, 1000*time.Millisecond
	}
	n := hospitals(t, calm, "A", "B", "C")
	n.agree("A", "invented 0") // the leader is settled
	var wg sync.WaitGroup
	for i := range 60 {
		wg.Go(func() {
			if _, err := n.up[[]string{"A", "B", "C"}[i%3]].Propose(context.Background(), fmt.Appendf(nil, "invented %d", i/2)); err != nil {
				t.Error(err) // each text twice, from two hospitals
			}
		})
	}
	wg.Wait()
	want := n.texts("A")
	if len(want) != 30 {
		t.Fatalf("%d entries", len(want))
	}
	n.same(want, "A", "B", "C")
}

// Done when: stop one hospital, the other two still agree.
func TestOneStopped(t *testing.T) {
	n := hospitals(t, quick, "A", "B", "C")
	n.agree("A", "one")
	n.same([]string{"one"}, "A", "B", "C")
	stopped := "B"
	if n.ready() == "B" {
		stopped = "C"
	}
	n.stop(stopped)
	n.agree("A", "two")
	n.start(stopped) // and it receives what it missed
	n.same([]string{"one", "two"}, "A", "B", "C")
}

// Done when: stop the leader, another takes over, and the time is measured.
func TestLeaderStopped(t *testing.T) {
	n := hospitals(t, nil, "A", "B", "C") // the real settings
	n.agree("A", "one")
	n.same([]string{"one"}, "A", "B", "C")
	old := n.ready()
	other := map[string]string{"A": "B", "B": "C", "C": "A"}[old]
	start := time.Now()
	n.stop(old)
	n.agree(other, "two")
	t.Logf("after the leader stopped, the next entry was agreed in %s", time.Since(start).Round(10*time.Millisecond))
	n.start(old)
	n.same([]string{"one", "two"}, "A", "B", "C")
}

// Done when: stop two, nothing new is agreed.
func TestTwoStopped(t *testing.T) {
	n := hospitals(t, quick, "A", "B", "C")
	n.agree("A", "one")
	n.same([]string{"one"}, "A", "B", "C")
	n.stop("B")
	n.stop("C")
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		if p, err := n.up["A"].Propose(ctx, []byte("alone")); !errors.Is(err, ErrNotAgreed) {
			t.Fatalf("agreed alone: position %d, %v", p, err)
		}
		cancel()
	}
	n.same([]string{"one"}, "A")
	// Alone, A never shows it. Back together, it is agreed once.
	n.start("B")
	n.agree("A", "alone")
	n.start("C")
	n.same([]string{"one", "alone"}, "A", "B", "C")
}

// Done when: a hospital that lost its disk receives everything again.
func TestLostDisk(t *testing.T) {
	for name, forget := range map[string]bool{"from the log": false, "from a snapshot": true} {
		t.Run(name, func(t *testing.T) {
			n := hospitals(t, func(c *raft.Config) {
				quick(c)
				if forget {
					c.TrailingLogs = 1
				}
			}, "A", "B", "C")
			var want []string
			for i := range 20 {
				want = append(want, fmt.Sprintf("invented %d", i))
				n.agree("A", want[i])
			}
			n.same(want, "A", "B", "C")
			n.stop("C")
			n.loseDisk("C")
			if forget {
				for _, h := range []string{"A", "B"} {
					if err := n.up[h].running.Load().Snapshot().Error(); err != nil {
						t.Fatal(err)
					}
				}
			}
			want = append(want, "while C was away")
			n.agree("A", want[20])
			n.start("C")
			n.same(want, "A", "B", "C")
			n.until("C votes again", func() bool { return !n.up["C"].recovering.Load() })
			if _, err := os.Stat(n.up["C"].marker()); !os.IsNotExist(err) {
				t.Error("still marked as catching up")
			}
			// Now it counts: with another one off, C and the last one agree.
			n.stop("A")
			n.agree("C", "with C")
			n.same(append(want, "with C"), "B", "C")
		})
	}
}

// The dangerous one. A and B agreed on an entry while C was away. Then B loses
// its disk and A stops. B and C are two of three, but neither has the entry:
// choosing a leader among themselves would erase it.
func TestALostDiskNeverErasesAnAgreedEntry(t *testing.T) {
	n := hospitals(t, quick, "A", "B", "C")
	n.agree("A", "one")
	n.same([]string{"one"}, "A", "B", "C")
	n.stop("C")
	n.agree("A", "two")
	n.same([]string{"one", "two"}, "A", "B")
	n.stop("A")
	n.stop("B")
	n.loseDisk("B")
	n.start("C")
	n.start("B")
	for end := time.Now().Add(4 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if h := n.leader(); h != "" {
			t.Fatalf("%s leads without the agreed entry", h)
		}
	}
	n.stop("B") // it remembers, after a restart, that it may not vote
	n.start("B")
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if h := n.leader(); h != "" {
			t.Fatalf("after a restart, %s leads without the agreed entry", h)
		}
	}
	n.start("A")
	n.same([]string{"one", "two"}, "A", "B", "C")
	n.until("B votes again", func() bool { return !n.up["B"].recovering.Load() })
}

// The first start needs everyone, or a lost disk could not be told apart.
func TestFirstStartNeedsAllThree(t *testing.T) {
	n := hospitals(t, quick, "A", "B")
	time.Sleep(time.Second)
	for h, a := range n.up {
		if a.running.Load() != nil {
			t.Errorf("%s started without C", h)
		}
		if _, err := a.Propose(context.Background(), []byte("x")); !errors.Is(err, ErrNotAgreed) {
			t.Errorf("%s: %v", h, err)
		}
	}
	n.start("C")
	n.agree("A", "one")
	n.same([]string{"one"}, "A", "B", "C")
}

func TestEveryoneRestarts(t *testing.T) {
	n := hospitals(t, quick, "A", "B", "C")
	n.agree("A", "one")
	n.same([]string{"one"}, "A", "B", "C")
	for _, h := range []string{"A", "B", "C"} {
		n.stop(h)
	}
	n.start("A")
	n.start("C") // two are enough this time
	if got := n.agree("C", "two"); got != 2 {
		t.Errorf("position %d", got)
	}
	n.same([]string{"one", "two"}, "A", "C")
}

// A hospital that joined the list later is not one of those that agree yet.
func TestALaterHospitalCannotSteer(t *testing.T) {
	n := hospitals(t, quick, "A", "B", "C")
	n.agree("A", "one")
	leader := n.ready()
	n.mu.Lock()
	n.list = signedList(t, "A", "B", "C", "D")
	n.mu.Unlock()
	list := n.listed
	d, err := peer.New("D", key("D"), list, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Hello(t.Context(), leader, n.at[leader]); err != nil {
		t.Fatalf("D is listed: %v", err)
	}
	var refused *peer.StatusError
	if _, err := d.Call(t.Context(), leader, n.at[leader], "POST", "/peer/agreement/entries", []byte("from D"), 100); !errors.As(err, &refused) {
		t.Errorf("D proposed: %v", err)
	}
	if _, err := d.Call(t.Context(), leader, n.at[leader], "GET", "/peer/agreement/entries", nil, 1e6); !errors.As(err, &refused) {
		t.Errorf("D read: %v", err)
	}
	conn, err := d.Dial(t.Context(), leader, n.at[leader], protocol)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var timeout net.Error
	if _, err := conn.Read(make([]byte, 1)); err == nil || (errors.As(err, &timeout) && timeout.Timeout()) {
		t.Errorf("D reached Raft: %v", err)
	}
	n.same([]string{"one"}, "A", "B", "C")
}

// --- the list itself

type sink struct{ bytes.Buffer }

func (*sink) ID() string           { return "x" }
func (*sink) Cancel() error        { return nil }
func (*sink) Close() error         { return nil }
func (s *sink) reader() *closeable { return &closeable{bytes.NewReader(s.Bytes())} }

type closeable struct{ *bytes.Reader }

func (closeable) Close() error { return nil }

func opened(t *testing.T) *entries {
	t.Helper()
	e, err := openEntries(t.TempDir(), func() (envelope.Directory, error) { return signedList(t, "A", "B", "C"), nil }, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.db.Close() })
	return e
}

func apply(e *entries, index uint64, text string) any {
	return e.Apply(&raft.Log{Index: index, Data: []byte(text)})
}

func TestReplayAndRepeats(t *testing.T) {
	e := opened(t)
	for i, tt := range []struct {
		index uint64
		text  string
		want  uint64
	}{{5, "a", 1}, {6, "b", 2}, {5, "a", 1}, {6, "b", 2}, {7, "a", 1}, {9, "c", 3}} {
		if got := apply(e, tt.index, tt.text); got != tt.want {
			t.Errorf("%d: %v, want %d", i, got, tt.want)
		}
	}
	if got := apply(e, 10, ""); got != ErrEntry {
		t.Errorf("empty: %v", got)
	}
	if n, _ := e.last(t.Context()); n != 3 {
		t.Errorf("%d entries", n)
	}
}

func TestSnapshot(t *testing.T) {
	e, fresh := opened(t), opened(t)
	for i := range 250 { // more than a page
		apply(e, uint64(i+1), fmt.Sprintf("invented %d", i))
	}
	s, err := e.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	apply(e, 300, "added while the snapshot is written")
	var out sink
	if err := s.Persist(&out); err != nil {
		t.Fatal(err)
	}
	if err := fresh.Restore(out.reader()); err != nil {
		t.Fatal(err)
	}
	a, _ := e.list(t.Context(), 0, 250)
	b, _ := fresh.list(t.Context(), 0, 1000)
	if !slices.EqualFunc(a, b, func(x, y Entry) bool { return x.Position == y.Position && bytes.Equal(x.Bytes, y.Bytes) }) {
		t.Fatalf("%d entries became %d", len(a), len(b))
	}
	// At a start, an old snapshot takes nothing away.
	if err := e.Restore(out.reader()); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.last(t.Context()); n != 251 {
		t.Errorf("%d entries after an old snapshot", n)
	}
	// A damaged one changes nothing.
	for _, cut := range []int{0, 10, 24, out.Len() - 1} {
		other := opened(t)
		if err := other.Restore(closeable{bytes.NewReader(out.Bytes()[:cut])}); err == nil {
			t.Errorf("%d bytes: accepted", cut)
		}
		if n, _ := other.last(t.Context()); n != 0 {
			t.Errorf("%d bytes: kept %d entries", cut, n)
		}
	}
}
