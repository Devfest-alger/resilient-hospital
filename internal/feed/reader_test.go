package feed

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/nodetls"
)

// applied records what Apply saw, in order.
type applied struct {
	mu   sync.Mutex
	seqs []int64
}

func (a *applied) apply(_ context.Context, _ *sql.Tx, e Event) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.seqs = append(a.seqs, e.Seq)
	return nil
}

func (a *applied) get() []int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]int64(nil), a.seqs...)
}

func lastSeq(t *testing.T, n *tnode) int64 {
	t.Helper()
	var last int64
	if err := n.db.QueryRow(`SELECT COALESCE(MAX(seq), 0) FROM events`).Scan(&last); err != nil {
		t.Fatal(err)
	}
	return last
}

// Done when: 20 actions during an outage arrive exactly once, in order.
func TestOutageThenCatchUp(t *testing.T) {
	maternity, pharmacy := newNode(t, "maternity"), newNode(t, "pharmacy")
	srv := serve(t, maternity, 0, false, pharmacy)
	net := newProxy(t, srv.Listener.Addr().String())
	net.setDown(true)

	r := newReader(pharmacy, sibling(pharmacy, maternity, net.url()))
	var seen applied
	r.Apply = seen.apply
	run(t, r)

	waitFor(t, "maternity shown unreachable", func() bool {
		st := r.Status.Snapshot()[0]
		return !st.Reachable && st.UnreachableSince != nil
	})

	// 20 actions for the pharmacy, mixed with others it must not receive.
	var want []Event
	for i := 0; i < 5; i++ {
		want = append(want, maternity.write(t, 4, "pharmacy")...)
		maternity.write(t, 1, "laboratory")
	}
	if got := received(t, pharmacy); len(got) != 0 {
		t.Fatalf("received %d events through a cut network", len(got))
	}

	net.setDown(false)
	waitFor(t, "the pharmacy confirms everything", func() bool {
		acked, _ := maternity.log.Acked(context.Background(), "pharmacy")
		return acked == lastSeq(t, maternity)
	})
	sameEvents(t, received(t, pharmacy), want)
	if got := seen.get(); len(got) != 20 {
		t.Fatalf("applied %d events, want 20 exactly once: %v", len(got), got)
	}
	for i, seq := range seen.get() {
		if seq != want[i].Seq {
			t.Fatalf("applied out of order: %v", seen.get())
		}
	}
	if st := r.Status.Snapshot()[0]; !st.Reachable || st.UnreachableSince != nil || st.LastHeard == nil {
		t.Fatalf("status after the outage = %+v", st)
	}
}

// Done when: the connection drops mid-way, and the result is the same.
func TestConnectionDropsMidway(t *testing.T) {
	maternity, pharmacy := newNode(t, "maternity"), newNode(t, "pharmacy")
	srv := serve(t, maternity, 3, false, pharmacy) // small pages: many requests
	net := newProxy(t, srv.Listener.Addr().String())
	want := maternity.write(t, 20, "pharmacy")
	// Each of the next 6 connections drops after 4 KB, in the middle of a
	// handshake or a page.
	net.cutNext(6, 4<<10)

	r := newReader(pharmacy, sibling(pharmacy, maternity, net.url()))
	var seen applied
	r.Apply = seen.apply
	run(t, r)

	waitFor(t, "the pharmacy confirms everything", func() bool {
		acked, _ := maternity.log.Acked(context.Background(), "pharmacy")
		return acked == 20
	})
	if left := net.cutsLeft(); left != 0 {
		t.Fatalf("%d cuts not used: the test did not drop the connection", left)
	}
	sameEvents(t, received(t, pharmacy), want)
	if got := seen.get(); len(got) != 20 {
		t.Fatalf("applied %d events, want 20", len(got))
	}
}

// Receiving the same page twice changes nothing, as when the answer is
// saved but the connection drops before the next ask.
func TestSamePageTwice(t *testing.T) {
	ctx := context.Background()
	maternity, pharmacy := newNode(t, "maternity"), newNode(t, "pharmacy")
	want := maternity.write(t, 5, "pharmacy")
	page, err := maternity.log.Page(ctx, "pharmacy", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	r := newReader(pharmacy)
	var seen applied
	r.Apply = seen.apply
	for i := 0; i < 2; i++ {
		if err := r.save(ctx, "maternity", page); err != nil {
			t.Fatal(err)
		}
	}
	sameEvents(t, received(t, pharmacy), want)
	if got := seen.get(); len(got) != 5 {
		t.Fatalf("applied %d times, want 5", len(got))
	}
}

// Attack: a sibling (or a machine with its key) sends a page that breaks
// the rules. Nothing of it is saved.
func TestReaderRejectsBadPages(t *testing.T) {
	ctx := context.Background()
	maternity, pharmacy := newNode(t, "maternity"), newNode(t, "pharmacy")
	maternity.write(t, 3, "pharmacy")
	base, err := maternity.log.Page(ctx, "pharmacy", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	encode := func(change func(*Page)) string {
		var p Page
		raw, _ := json.Marshal(base)
		json.Unmarshal(raw, &p)
		change(&p)
		out, _ := json.Marshal(p)
		return string(out)
	}
	goodJSON := encode(func(*Page) {})

	cases := []struct{ name, body, contentType string }{
		{"other hospital", encode(func(p *Page) { p.Source = strings.Replace(p.Source, "A.", "B.", 1); fix(p) }), ""},
		{"other department", encode(func(p *Page) { p.Source = strings.Replace(p.Source, "maternity", "surgery", 1); fix(p) }), ""},
		{"no life number", encode(func(p *Page) { p.Source = "A.maternity"; fix(p) }), ""},
		{"event from another feed", encode(func(p *Page) { p.Events[1].Source = "A.maternity.999" }), ""},
		{"out of order", encode(func(p *Page) { p.Events[0], p.Events[1] = p.Events[1], p.Events[0] }), ""},
		{"repeated seq", encode(func(p *Page) { p.Events[1].Seq = 1 }), ""},
		{"next goes back", encode(func(p *Page) { p.Next = 2 }), ""},
		{"not for the pharmacy", encode(func(p *Page) { p.Events[2].To = []string{"laboratory", "gateway"} }), ""},
		{"not for the gateway", encode(func(p *Page) { p.Events[2].To = []string{"pharmacy"} }), ""},
		{"bad id", encode(func(p *Page) { p.Events[0].ID = "1" }), ""},
		{"bad time", encode(func(p *Page) { p.Events[0].At = "yesterday" }), ""},
		{"bad type", encode(func(p *Page) { p.Events[0].Type = "DROP TABLE" }), ""},
		{"data not an object", encode(func(p *Page) { p.Events[0].Data = json.RawMessage(`"x"`) }), ""},
		{"unknown field", strings.Replace(goodJSON, `"next"`, `"admin":true,"next"`, 1), ""},
		{"two pages", goodJSON + goodJSON, ""},
		{"not JSON", "<html>", ""},
		{"wrong content type", goodJSON, "text/html"},
		{"too big", `{"source":"` + strings.Repeat("a", MaxPageBytes) + `"}`, ""},
	}
	var mu sync.Mutex
	var current, contentType string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		body, ct := current, contentType
		mu.Unlock()
		if ct == "" {
			ct = "application/json"
		}
		w.Header().Set("Content-Type", ct)
		io.WriteString(w, body)
	})
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = nodetls.ServerConfig(maternity.cert, map[string]string{pharmacy.fp: "pharmacy"})
	srv.StartTLS()
	defer srv.Close()
	r := newReader(pharmacy)
	s := sibling(pharmacy, maternity, srv.URL)

	for _, tt := range cases {
		mu.Lock()
		current, contentType = tt.body, tt.contentType
		mu.Unlock()
		_, err := r.Pull(ctx, s)
		if rejected := (errRejected{}); !errors.As(err, &rejected) {
			t.Errorf("%s: err = %v, want a rejected page", tt.name, err)
		}
		if got := received(t, pharmacy); len(got) != 0 {
			t.Fatalf("%s: saved %d events", tt.name, len(got))
		}
	}

	// The real page still goes through.
	mu.Lock()
	current, contentType = goodJSON, ""
	mu.Unlock()
	if _, err := r.Pull(ctx, s); err != nil {
		t.Fatal(err)
	}
	if got := received(t, pharmacy); len(got) != 3 {
		t.Fatalf("saved %d events, want 3", len(got))
	}
}

// fix gives every event the page's source, to test one fault at a time.
func fix(p *Page) {
	for i := range p.Events {
		p.Events[i].Source = p.Source
	}
}

// A rebuilt sibling starts a new life: the reader keeps what it had and
// reads the new life from the start.
func TestSiblingStartsNewLife(t *testing.T) {
	ctx := context.Background()
	maternity, pharmacy := newNode(t, "maternity"), newNode(t, "pharmacy")
	old := maternity.write(t, 2, "pharmacy")
	net := newProxy(t, serve(t, maternity, 0, false, pharmacy).Listener.Addr().String())
	r := newReader(pharmacy, sibling(pharmacy, maternity, net.url()))
	pullAll(t, r, r.Siblings[0])

	reborn := maternity.rebuilt(t)
	fresh := reborn.write(t, 1, "pharmacy")
	net.setTarget(serve(t, reborn, 0, false, pharmacy).Listener.Addr().String())
	pullAll(t, r, r.Siblings[0])

	sameEvents(t, received(t, pharmacy), append(old, fresh...))
	var source string
	pharmacy.db.QueryRowContext(ctx, `SELECT source FROM cursors WHERE sibling = 'maternity'`).Scan(&source)
	if source != reborn.log.Source() {
		t.Fatalf("cursor follows %q, want %q", source, reborn.log.Source())
	}
}

func pullAll(t *testing.T, r *Reader, s Sibling) {
	t.Helper()
	for i := 0; ; i++ {
		more, err := r.Pull(context.Background(), s)
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			return
		}
		if i > 100 {
			t.Fatal("pulling never ends")
		}
	}
}

// M1-15: a department's disk is lost. The new machine, with the same
// identity, recovers everything the gateway had received from it.
func TestRebuildFromGatewayCopy(t *testing.T) {
	ctx := context.Background()
	gateway, maternity, pharmacy := newNode(t, "gateway"), newNode(t, "maternity"), newNode(t, "pharmacy")
	lost := maternity.write(t, 4, "laboratory")
	pharmacy.write(t, 2, "laboratory")

	// The gateway copies both departments.
	g := newReader(gateway,
		sibling(gateway, maternity, serve(t, maternity, 0, false, gateway).URL),
		sibling(gateway, pharmacy, serve(t, pharmacy, 0, false, gateway).URL))
	pullAll(t, g, g.Siblings[0])
	pullAll(t, g, g.Siblings[1])

	// The maternity's disk is lost. The new machine works at once, and the
	// gateway copies its new life too.
	reborn := maternity.rebuilt(t)
	reborn.write(t, 1, "laboratory")
	net := newProxy(t, serve(t, reborn, 0, false, gateway).URL[len("https://"):])
	g.Siblings[0] = sibling(gateway, reborn, net.url())
	pullAll(t, g, g.Siblings[0])

	// It rebuilds from the gateway's copy: its old life only.
	copies := serve(t, gateway, 2, true, reborn, pharmacy)
	r := newReader(reborn)
	toGateway := sibling(reborn, gateway, copies.URL)
	for i := 0; ; i++ {
		more, err := r.RestoreOnce(ctx, toGateway)
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			break
		}
		if i > 10 {
			t.Fatal("the rebuild never ends")
		}
	}
	sameEvents(t, received(t, reborn), lost)
	if more, err := r.RestoreOnce(ctx, toGateway); more || err != nil {
		t.Fatalf("a finished rebuild runs again: %v, %v", more, err)
	}

	// Attack: the pharmacy asks for the copy and gets only its own events.
	pharmacyReborn := pharmacy.rebuilt(t)
	pr := newReader(pharmacyReborn)
	for {
		more, err := pr.RestoreOnce(ctx, sibling(pharmacyReborn, gateway, copies.URL))
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			break
		}
	}
	for _, e := range received(t, pharmacyReborn) {
		if !strings.HasPrefix(e.Source, "A.pharmacy.") {
			t.Fatalf("the pharmacy received %s from the gateway's copy", e.Source)
		}
	}
	if got := received(t, pharmacyReborn); len(got) != 2 {
		t.Fatalf("the pharmacy recovered %d events, want 2", len(got))
	}
}

// The gateway never marks itself for a rebuild; a new department does.
func TestRebuildMark(t *testing.T) {
	for name, want := range map[string]bool{"gateway": false, "maternity": true} {
		n := newNode(t, name)
		var v string
		err := n.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, restoreKey).Scan(&v)
		if got := err == nil; got != want {
			t.Errorf("%s marked for rebuild: %v, want %v", name, got, want)
		}
	}
}
