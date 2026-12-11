package queue

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
	"github.com/Devfest-alger/resilient-hospital/internal/network/peer"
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

// signedList lists the hospitals named, signed by two of the founders.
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

// book is the signed list every hospital reads before each decision.
type book struct {
	mu   sync.Mutex
	list *directory.List
}

func (b *book) read() (*directory.List, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.list, nil
}

func (b *book) set(l *directory.List) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.list = l
}

// world holds the test hospitals, and where each one listens.
type world struct {
	t     *testing.T
	book  *book
	mu    sync.Mutex
	sites map[string]*hospital
}

func newWorld(t *testing.T, names ...string) *world {
	w := &world{t: t, book: &book{list: signedList(t, names...)}, sites: map[string]*hospital{}}
	for _, n := range names {
		w.sites[n] = w.open(n, filepath.Join(t.TempDir(), store.File))
	}
	return w
}

func (w *world) get(name string) *hospital {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sites[name]
}

// addrOf is where the hospital called name listens, or "".
func (w *world) addrOf(name string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if h := w.sites[name]; h != nil {
		return h.addr
	}
	return ""
}

// hospital is one gateway: its database, its peer port and its queue.
type hospital struct {
	w      *world
	name   string
	path   string
	addr   string
	db     *sql.DB
	trail  *audit.Log
	p      *peer.Peer
	q      *Queue
	srv    *http.Server
	cancel context.CancelFunc
	done   chan struct{}
	// drop makes the next answers get lost after the receiver stored the
	// message, as when a connection breaks just then.
	drop atomic.Int32
}

func (w *world) open(name, path string) *hospital {
	t := w.t
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	trail, err := audit.Open(filepath.Join(filepath.Dir(path), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := peer.New(name, key(name), w.book.read, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	h := &hospital{w: w, name: name, path: path, db: db, trail: trail, p: p}
	h.q = &Queue{
		DB: db, Self: name, Audit: trail, Every: 10 * time.Millisecond, MaxWait: 50 * time.Millisecond,
		Hospitals: func() ([]string, error) {
			l, err := w.book.read()
			if err != nil {
				return nil, err
			}
			return l.Hospitals(), nil
		},
		Call: func(ctx context.Context, to string, body []byte) ([]byte, error) {
			addr := w.addrOf(to)
			if addr == "" {
				return nil, errors.New("no such hospital here")
			}
			answer, err := p.Call(ctx, to, addr, "POST", Path, body, 4<<10)
			if err == nil && h.drop.Load() > 0 {
				h.drop.Add(-1)
				return nil, errors.New("connection lost before the receipt")
			}
			return answer, err
		},
	}
	p.Handle("POST "+Path, h.q.Receive)
	t.Cleanup(func() { h.halt(); h.down(); trail.Close(); db.Close() })
	return h
}

// up opens the peer port, on the same address as before if it had one.
func (h *hospital) up() {
	t := h.w.t
	t.Helper()
	h.w.mu.Lock()
	addr := h.addr
	h.w.mu.Unlock()
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	h.w.mu.Lock()
	h.addr = ln.Addr().String()
	h.w.mu.Unlock()
	h.srv = h.p.Server()
	go h.srv.ServeTLS(ln, "", "")
}

// down stops the peer port: the hospital is unreachable.
func (h *hospital) down() {
	if h.srv != nil {
		h.srv.Close()
		h.srv = nil
	}
}

// run starts sending; halt stops it.
func (h *hospital) run() {
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel, h.done = cancel, make(chan struct{})
	go func() {
		defer close(h.done)
		h.q.Run(ctx)
	}()
}

func (h *hospital) halt() {
	if h.cancel != nil {
		h.cancel()
		<-h.done
		h.cancel = nil
	}
}

// restart is a power cut and a new start of the program: the database stays.
func (h *hospital) restart() *hospital {
	h.halt()
	h.down()
	h.trail.Close()
	h.db.Close()
	again := h.w.open(h.name, h.path)
	h.w.mu.Lock()
	again.addr = h.addr
	h.w.sites[h.name] = again
	h.w.mu.Unlock()
	return again
}

func (h *hospital) send(text string, to string) string {
	h.w.t.Helper()
	id, err := h.q.Send(context.Background(), "test", to, KindNote, []byte(text))
	if err != nil {
		h.w.t.Fatal(err)
	}
	return id
}

func (h *hospital) outgoing(id string) Outgoing {
	h.w.t.Helper()
	all, err := Outbox(context.Background(), h.db, 100)
	if err != nil {
		h.w.t.Fatal(err)
	}
	for _, m := range all {
		if m.ID == id {
			return m
		}
	}
	h.w.t.Fatalf("%s has no message %s", h.name, id)
	return Outgoing{}
}

// received lists what h received from sender, oldest first.
func (h *hospital) received(from string) []Incoming {
	h.w.t.Helper()
	all, err := Inbox(context.Background(), h.db, 1000)
	if err != nil {
		h.w.t.Fatal(err)
	}
	var out []Incoming
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].From == from {
			out = append(out, all[i])
		}
	}
	return out
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
	}
}

// Done when: B is stopped, A sends, B restarts: the message arrives once.
func TestAMessageWaitsWhileTheHospitalIsDown(t *testing.T) {
	w := newWorld(t, "A", "B", "C")
	a, b := w.get("A"), w.get("B")
	b.up()
	b.down() // B has an address, and is stopped
	a.run()

	id := a.send("invented text while B is down", "B")
	eventually(t, "A tried and is waiting", func() bool {
		m := a.outgoing(id)
		return m.State == Waiting && m.Attempts >= 2 && m.Error != ""
	})
	if got := b.received("A"); len(got) != 0 {
		t.Fatalf("B received %d messages while stopped", len(got))
	}
	// The wait grows, but never past MaxWait.
	if m := a.outgoing(id); m.NextTry.Sub(time.Now()) > a.q.MaxWait {
		t.Fatalf("next try in %s, more than %s", time.Until(m.NextTry), a.q.MaxWait)
	}

	b = w.get("B")
	b.up()
	eventually(t, "the message was delivered", func() bool { return a.outgoing(id).State == Delivered })
	time.Sleep(100 * time.Millisecond) // more tries would show now
	got := b.received("A")
	if len(got) != 1 || got[0].ID != id || string(got[0].Body) != "invented text while B is down" {
		t.Fatalf("B received %+v, want the message once", got)
	}
	if n, _, err := b.trail.Check(context.Background()); err != nil || n == 0 {
		t.Fatalf("B's audit: %d lines, %v", n, err)
	}
}

// Done when: A restarts with a message waiting: it is still sent.
func TestAMessageWaitingSurvivesARestart(t *testing.T) {
	w := newWorld(t, "A", "B", "C")
	a, b := w.get("A"), w.get("B")
	b.up()
	b.down()
	a.run()
	id := a.send("invented text before a power cut", "B")
	eventually(t, "A tried once", func() bool { return a.outgoing(id).Attempts >= 1 })

	a = a.restart() // the program stops and starts again; the database stays
	b.up()
	a.run()
	eventually(t, "the message was delivered after the restart", func() bool { return a.outgoing(id).State == Delivered })
	if got := b.received("A"); len(got) != 1 || got[0].ID != id {
		t.Fatalf("B received %+v, want the message once", got)
	}
}

// Done when: the same message sent twice is stored once. Here the receipt
// is lost twice after B stored the message, so A sends it three times.
func TestTheSameMessageTwiceIsStoredOnce(t *testing.T) {
	w := newWorld(t, "A", "B", "C")
	a, b := w.get("A"), w.get("B")
	b.up()
	a.drop.Store(2)
	a.run()
	id := a.send("invented text, sent three times", "B")
	eventually(t, "delivered", func() bool { return a.outgoing(id).State == Delivered })
	if m := a.outgoing(id); m.Attempts != 3 {
		t.Fatalf("%d attempts, want 3", m.Attempts)
	}
	if got := b.received("A"); len(got) != 1 {
		t.Fatalf("B stored %d copies, want 1", len(got))
	}
}

// Messages to one hospital arrive in the order they were written.
func TestMessagesArriveInOrder(t *testing.T) {
	w := newWorld(t, "A", "B", "C")
	a, b := w.get("A"), w.get("B")
	b.up()
	b.down()
	a.run()
	var ids []string
	for _, text := range []string{"one", "two", "three", "four", "five"} {
		ids = append(ids, a.send(text, "B"))
	}
	b.up()
	eventually(t, "all delivered", func() bool { return a.outgoing(ids[4]).State == Delivered })
	got := b.received("A")
	if len(got) != 5 {
		t.Fatalf("received %d, want 5", len(got))
	}
	for i, m := range got {
		if m.ID != ids[i] {
			t.Fatalf("message %d is %s, want %s: out of order", i, m.ID, ids[i])
		}
	}
}

// One hospital down does not stop messages to the others.
func TestADownHospitalDoesNotHoldBackTheOthers(t *testing.T) {
	w := newWorld(t, "A", "B", "C")
	a, b, c := w.get("A"), w.get("B"), w.get("C")
	b.up()
	b.down()
	c.up()
	a.run()
	toB := a.send("for B", "B")
	toC := a.send("for C", "C")
	eventually(t, "C received", func() bool { return a.outgoing(toC).State == Delivered })
	if a.outgoing(toB).State != Waiting {
		t.Fatal("the message to B was not left waiting")
	}
}

// rawCall sends hand-made bytes from one hospital to another's peer port,
// as a hospital that does not follow the rules could.
func rawCall(t *testing.T, from, to *hospital, body []byte) error {
	t.Helper()
	answer, err := from.p.Call(context.Background(), to.name, to.w.addrOf(to.name), "POST", Path, body, 4<<10)
	if err != nil {
		return err
	}
	return checkReceipt(answer, extractID(body))
}

func extractID(body []byte) string {
	var m struct {
		ID string `json:"id"`
	}
	json.Unmarshal(body, &m)
	return m.ID
}

func wire(t *testing.T, m any) []byte {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func statusOf(err error) int {
	var s *peer.StatusError
	if errors.As(err, &s) {
		return s.Code
	}
	return 0
}

// Attacks: a hospital that does not follow the rules sends hand-made
// messages. Each is refused, and nothing is stored.
func TestBadMessagesAreRefused(t *testing.T) {
	w := newWorld(t, "A", "B", "C")
	b, c := w.get("B"), w.get("C")
	b.up()
	good := Message{ID: ulid.Make().String(), To: "B", Kind: KindNote, At: time.Now().UTC().Format(time.RFC3339), Body: []byte("invented")}

	for name, tt := range map[string]struct {
		body []byte
		code int
	}{
		"claims another sender": {[]byte(strings.Replace(string(wire(t, good)), `"id"`, `"from":"A","id"`, 1)), 400},
		"for another hospital":  {wire(t, Message{ID: good.ID, To: "A", Kind: KindNote, Body: good.Body}), 400},
		"unknown kind":          {wire(t, Message{ID: good.ID, To: "B", Kind: "script", Body: good.Body}), 400},
		"bad id":                {wire(t, Message{ID: "1", To: "B", Kind: KindNote, Body: good.Body}), 400},
		"control characters":    {wire(t, Message{ID: good.ID, To: "B", Kind: KindNote, Body: []byte("\x1b[2Jcleared")}), 400},
		"too large":             {wire(t, Message{ID: good.ID, To: "B", Kind: KindNote, Body: []byte(strings.Repeat("a", MaxBody+1))}), 413},
		"far too large":         {[]byte(`{"id":"` + strings.Repeat("a", maxMessage) + `"}`), 413},
		"two messages":          {append(wire(t, good), wire(t, good)...), 400},
		"not JSON":              {[]byte("<html>"), 400},
	} {
		err := rawCall(t, c, b, tt.body)
		if statusOf(err) != tt.code {
			t.Errorf("%s: %v, want %d", name, err, tt.code)
		}
	}
	if got := b.received("C"); len(got) != 0 {
		t.Fatalf("B stored %d refused messages", len(got))
	}

	// The sender is the key's hospital, whatever the message says.
	if err := rawCall(t, c, b, wire(t, good)); err != nil {
		t.Fatal(err)
	}
	if got := b.received("C"); len(got) != 1 || len(b.received("A")) != 0 {
		t.Fatal("the message is not stored as C's")
	}
}

// Attack: a machine whose key is not in the signed list.
func TestAnUnknownKeyIsRefused(t *testing.T) {
	w := newWorld(t, "A", "B", "C")
	b := w.get("B")
	b.up()
	stranger, err := peer.New("A", key("A"), w.book.read, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	// The same name, another key: the list gives "A" another key.
	w.book.set(signedListWithKey(t, "A", key("not A")))
	body := wire(t, Message{ID: ulid.Make().String(), To: "B", Kind: KindNote, Body: []byte("invented")})
	if _, err := stranger.Call(context.Background(), "B", w.addrOf("B"), "POST", Path, body, 4<<10); err == nil {
		t.Fatal("a key the list does not know was served")
	}
}

// signedListWithKey is A, B, C where name holds another key.
func signedListWithKey(t *testing.T, name string, k ed25519.PrivateKey) *directory.List {
	t.Helper()
	c := directory.Content{Version: 2, Founders: []string{"A", "B", "C"}}
	for i, n := range []string{"A", "B", "C"} {
		m := member(t, n, byte(i+1))
		if n == name {
			m.SigningKey = k.Public().(ed25519.PublicKey)
		}
		c.Members = append(c.Members, m)
	}
	raw, err := directory.New(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"B", "C"} {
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

// A message the receiver refuses for good is marked failed, and the next
// ones are not held back behind it.
func TestARefusedMessageDoesNotBlockTheNext(t *testing.T) {
	w := newWorld(t, "A", "B", "C")
	a, b := w.get("A"), w.get("B")
	b.up()
	tx, err := a.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	bad, err := Enqueue(context.Background(), tx, "A", "B", "unknown_kind", []byte("invented"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	next := a.send("after the refused one", "B")
	a.run()
	eventually(t, "the next one arrived", func() bool { return a.outgoing(next).State == Delivered })
	if m := a.outgoing(bad); m.State != Failed || !strings.Contains(m.Error, "400") {
		t.Fatalf("the refused message is %s (%s), want failed", m.State, m.Error)
	}
}

// Messages waiting for a hospital removed from the signed list fail.
func TestARemovedHospitalsMessagesFail(t *testing.T) {
	w := newWorld(t, "A", "B", "C", "D")
	a := w.get("A")
	id := a.send("for a hospital about to leave", "D")
	w.book.set(signedList(t, "A", "B", "C"))
	a.run()
	eventually(t, "failed", func() bool { return a.outgoing(id).State == Failed })
	if m := a.outgoing(id); !strings.Contains(m.Error, "signed list") {
		t.Fatalf("error %q", m.Error)
	}
}

func TestEnqueueRefuses(t *testing.T) {
	w := newWorld(t, "A", "B", "C")
	a := w.get("A")
	for name, tt := range map[string]struct{ to, kind, body string }{
		"itself":          {"A", KindNote, "x"},
		"no name":         {"", KindNote, "x"},
		"strange name":    {"../B", KindNote, "x"},
		"strange kind":    {"B", "Note!", "x"},
		"empty note":      {"B", KindNote, ""},
		"too large":       {"B", KindNote, strings.Repeat("a", MaxBody+1)},
		"not text":        {"B", KindNote, "\xff\xfe"},
		"escape sequence": {"B", KindNote, "\x1b]0;title\x07"},
	} {
		if _, err := a.q.Send(context.Background(), "test", tt.to, tt.kind, []byte(tt.body)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v, want refused", name, err)
		}
	}
}

// Received messages are never changed or deleted, even by hand.
func TestReceivedMessagesAreKept(t *testing.T) {
	w := newWorld(t, "A", "B", "C")
	a, b := w.get("A"), w.get("B")
	b.up()
	a.run()
	id := a.send("kept", "B")
	eventually(t, "delivered", func() bool { return a.outgoing(id).State == Delivered })
	for _, q := range []string{`UPDATE inbox SET body = x'00'`, `DELETE FROM inbox`} {
		if _, err := b.db.Exec(q); err == nil || !strings.Contains(err.Error(), "never") {
			t.Errorf("%s: %v", q, err)
		}
	}
}

func TestPrintableQuotes(t *testing.T) {
	if got := Printable([]byte("<script>alert(1)</script>\n")); got != `"<script>alert(1)</script>\n"` {
		t.Fatalf("Printable = %s", got)
	}
}
