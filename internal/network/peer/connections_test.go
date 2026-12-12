package peer

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// holder is a protocol that keeps each connection until the other side closes
// it, as Raft does, and remembers how many were held at once.
type holder struct {
	now, peak, total atomic.Int32
}

func (h *holder) serve(conn net.Conn, _ string) {
	h.total.Add(1)
	n := h.now.Add(1)
	for p := h.peak.Load(); n > p && !h.peak.CompareAndSwap(p, n); p = h.peak.Load() {
	}
	io.Copy(io.Discard, conn) // until the connection ends
	h.now.Add(-1)
}

// open dials n connections for protocol "hold/1" and keeps them open.
func open(t *testing.T, from *Peer, to, address string, n int) []net.Conn {
	t.Helper()
	var (
		mu    sync.Mutex
		conns []net.Conn
		wg    sync.WaitGroup
	)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if c, err := from.Dial(ctx, to, address, "hold/1"); err == nil {
				mu.Lock()
				conns = append(conns, c)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	t.Cleanup(func() {
		for _, c := range conns {
			c.Close()
		}
	})
	return conns
}

// protocolNode is B with the "hold/1" protocol, which allows each hospital
// open connections at once and perHour in an hour.
func protocolNode(t *testing.T, open, perHour int, log io.Writer) (address string, h *holder, c *clock) {
	t.Helper()
	h = &holder{}
	b := node(t, "B", &book{list: list(t, "A", "B", "C")}, log)
	b.LimitConnections(open, perHour)
	c = &clock{t: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)}
	b.opened.now, b.holds.now = c.now, c.now
	b.HandleProtocol("hold/1", h.serve)
	return serve(t, b), h, c
}

func hospital(t *testing.T, name string) *Peer {
	t.Helper()
	return node(t, name, &book{list: list(t, "A", "B", "C")}, io.Discard)
}

// settle waits for the connections that were refused to be closed on the
// receiver's side.
func settle() { time.Sleep(300 * time.Millisecond) }

// Done when: one hospital opening hundreds of connections does not stop the
// receiver from answering the other two, and is logged once, not once each.
func TestOneHospitalCannotHoldHundredsOfConnections(t *testing.T) {
	var log logs
	address, h, _ := protocolNode(t, ConnectionsPerHospital, NewConnectionsPerHour, &log)

	conns := open(t, hospital(t, "A"), "B", address, 300)
	settle()

	// A refused connection is closed, not left open on B's side.
	stillOpen := 0
	for _, c := range conns {
		c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		if _, err := c.Read(make([]byte, 1)); !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
			stillOpen++ // nothing came and nothing closed: B keeps it
		}
	}
	if stillOpen != ConnectionsPerHospital {
		t.Fatalf("%d of A's 300 connections are still open on B, want the %d it allows", stillOpen, ConnectionsPerHospital)
	}
	if peak := h.peak.Load(); peak > ConnectionsPerHospital {
		t.Fatalf("B held %d connections from A at once, want at most %d", peak, ConnectionsPerHospital)
	}
	if got := h.now.Load(); got != ConnectionsPerHospital {
		t.Fatalf("B holds %d connections from A, want the %d it allows", got, ConnectionsPerHospital)
	}
	if got := hello(t, address, key("C")); got.StatusCode != http.StatusOK {
		t.Fatalf("C was not answered while A held connections: %d", got.StatusCode)
	}
	out := log.String()
	if n := strings.Count(out, "too many open connections"); n != 1 || !strings.Contains(out, "from=A") {
		t.Fatalf("%d log lines for 284 refused connections, want 1 naming A: %q", n, out)
	}
}

// The other hospital keeps its own share, and a place that is freed is used.
func TestAFullHospitalDoesNotTakeAnothersPlaceAndFreedPlacesAreUsed(t *testing.T) {
	address, h, _ := protocolNode(t, 3, 1000, io.Discard)
	a, c := hospital(t, "A"), hospital(t, "C")

	held := open(t, a, "B", address, 10)
	settle()
	if got := h.now.Load(); got != 3 {
		t.Fatalf("B holds %d from A, want 3", got)
	}
	// C is not affected by A's full share.
	open(t, c, "B", address, 3)
	settle()
	if got := h.now.Load(); got != 6 {
		t.Fatalf("B holds %d, want 3 from A and 3 from C", got)
	}
	// One of A's ends: its place is free again, and only that one.
	for _, conn := range held {
		conn.Close()
	}
	settle()
	if got := h.now.Load(); got != 3 {
		t.Fatalf("after A closed all: B holds %d, want C's 3", got)
	}
	open(t, a, "B", address, 10)
	settle()
	if got, peak := h.now.Load(), h.peak.Load(); got != 6 || peak > 6 {
		t.Fatalf("after A came back: holds %d, peak %d, want 6 and never more", got, peak)
	}
}

// A hospital that keeps opening and closing connections is stopped by the
// hourly limit, even though it never holds many at once.
func TestOpeningConnectionsWithoutEndIsStoppedPerHour(t *testing.T) {
	var log logs
	address, h, c := protocolNode(t, 6, 5, &log)
	a := hospital(t, "A")

	for round := 0; round < 4; round++ {
		for _, conn := range open(t, a, "B", address, 3) {
			conn.Close()
		}
		settle()
	}
	if got := h.total.Load(); got != 5 {
		t.Fatalf("B let in %d connections of 12 in an hour, want the 5 it allows", got)
	}
	out := log.String()
	if n := strings.Count(out, "too many new connections"); n != 1 || !strings.Contains(out, "from=A") {
		t.Fatalf("%d log lines for the flood, want 1 naming A: %q", n, out)
	}

	// An hour later A is let in again.
	c.move(time.Hour + time.Second)
	open(t, a, "B", address, 1)
	settle()
	if got := h.total.Load(); got != 6 {
		t.Fatalf("after an hour B let in %d in all, want 6", got)
	}
}
