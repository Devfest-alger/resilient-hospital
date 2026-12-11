package feed

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/nodetls"
	"github.com/Devfest-alger/resilient-hospital/internal/store"
)

// tnode is one test node of hospital A: a database, a feed and a key.
type tnode struct {
	name string
	dir  string // holds the key; a rebuilt node keeps it
	db   *sql.DB
	log  *Log
	cert tls.Certificate
	fp   string
}

func newNode(t *testing.T, name string) *tnode {
	t.Helper()
	dir := t.TempDir()
	fp, _, err := nodetls.Generate(dir, name)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := nodetls.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	n := &tnode{name: name, dir: dir, cert: cert, fp: fp}
	n.openDB(t)
	return n
}

// rebuilt returns the same node on a new, empty disk, with the same key.
func (n *tnode) rebuilt(t *testing.T) *tnode {
	t.Helper()
	m := *n
	m.openDB(t)
	if m.log.Source() == n.log.Source() {
		t.Fatal("a rebuilt node reused its life number")
	}
	return &m
}

func (n *tnode) openDB(t *testing.T) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), store.File))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	log, err := OpenLog(context.Background(), db, "A", n.name, nil)
	if err != nil {
		t.Fatal(err)
	}
	n.db, n.log = db, log
}

// write adds count events addressed to `to`, with some padding in data.
func (n *tnode) write(t *testing.T, count int, to ...string) []Event {
	t.Helper()
	var out []Event
	for i := 0; i < count; i++ {
		data, _ := json.Marshal(map[string]any{"n": i, "note": fmt.Sprintf("%0300d", i)})
		e, err := n.log.Write(context.Background(), Draft{
			Type: "care.note", By: "staff-017", To: to, Subject: "patient-1", Data: data,
		})
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

// serve starts the node port of owner, accepting the given readers.
func serve(t *testing.T, owner *tnode, pageSize int, copies bool, readers ...*tnode) *httptest.Server {
	t.Helper()
	names := map[string]string{}
	for _, r := range readers {
		names[r.fp] = r.name
	}
	s := &Server{Log: owner.log, Names: names, Copies: copies, PageSize: pageSize}
	srv := httptest.NewUnstartedServer(s.Handler())
	srv.TLS = nodetls.ServerConfig(owner.cert, names)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

// sibling is how reader reaches owner at url.
func sibling(reader, owner *tnode, url string) Sibling {
	return Sibling{
		Name: owner.name,
		URL:  url,
		Client: &http.Client{
			Timeout:   5 * time.Second,
			Transport: &http.Transport{TLSClientConfig: nodetls.ClientConfig(reader.cert, owner.fp)},
		},
	}
}

func newReader(n *tnode, siblings ...Sibling) *Reader {
	names := make([]string, len(siblings))
	for i, s := range siblings {
		names[i] = s.Name
	}
	return &Reader{
		DB: n.db, Log: n.log, Siblings: siblings, Status: NewStatus(names),
		Every: 5 * time.Millisecond, MaxWait: 20 * time.Millisecond,
	}
}

// run runs r until the test ends.
func run(t *testing.T, r *Reader) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
}

// received returns the events n saved from others, in the order saved.
func received(t *testing.T, n *tnode) []Event {
	t.Helper()
	rows, err := n.db.Query(`SELECT source, seq, id, type, at, by, "to", subject, data FROM received ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var source string
		e, err := scanEvent(scanFunc(func(dest ...any) error {
			return rows.Scan(append([]any{&source}, dest...)...)
		}))
		if err != nil {
			t.Fatal(err)
		}
		e.Source = source
		out = append(out, e)
	}
	return out
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// sameEvents fails unless got and want hold the same events in the same order.
func sameEvents(t *testing.T, got, want []Event) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d events, want %d", len(got), len(want))
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.Source != w.Source || g.Seq != w.Seq || g.ID != w.ID || string(g.Data) != string(w.Data) {
			t.Fatalf("event %d = %s %d %s, want %s %d %s", i, g.Source, g.Seq, g.ID, w.Source, w.Seq, w.ID)
		}
	}
}

// proxy stands between two nodes, to cut the network on demand.
type proxy struct {
	ln     net.Listener
	mu     sync.Mutex
	target string
	down   bool
	cut    int64 // bytes forwarded back before a connection is cut
	cuts   int   // connections still to cut
	conns  []net.Conn
}

func newProxy(t *testing.T, target string) *proxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &proxy{ln: ln, target: target}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.handle(c)
		}
	}()
	t.Cleanup(func() {
		ln.Close()
		p.setDown(true)
	})
	return p
}

func (p *proxy) url() string { return "https://" + p.ln.Addr().String() }

func (p *proxy) handle(c net.Conn) {
	p.mu.Lock()
	down, target, cut := p.down, p.target, int64(0)
	if !down && p.cuts > 0 {
		cut = p.cut
		p.cuts--
	}
	p.mu.Unlock()
	if down {
		c.Close()
		return
	}
	s, err := net.Dial("tcp", target)
	if err != nil {
		c.Close()
		return
	}
	p.mu.Lock()
	p.conns = append(p.conns, c, s)
	p.mu.Unlock()
	go func() {
		io.Copy(s, c)
		s.Close()
	}()
	if cut > 0 {
		io.CopyN(c, s, cut)
	} else {
		io.Copy(c, s)
	}
	c.Close()
	s.Close()
}

// setDown cuts every open connection and, while down, refuses new ones.
func (p *proxy) setDown(down bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down = down
	if down {
		for _, c := range p.conns {
			c.Close()
		}
		p.conns = nil
	}
}

func (p *proxy) setTarget(target string) {
	p.setDown(true)
	p.mu.Lock()
	p.target = target
	p.mu.Unlock()
	p.setDown(false)
}

// cutNext makes the next n connections drop after `after` bytes.
func (p *proxy) cutNext(n int, after int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cuts, p.cut = n, after
}

func (p *proxy) cutsLeft() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cuts
}
