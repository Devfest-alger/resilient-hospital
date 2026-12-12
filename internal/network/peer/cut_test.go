package peer

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

// The test switch (#24): cut, B neither calls nor is reached by the others,
// an open connection ends, its own command still reaches it; back, all works.
func TestTheCutSwitch(t *testing.T) {
	ctx := context.Background()
	a, b := hospital(t, "A"), hospital(t, "B")
	echo := make(chan struct{}, 1)
	b.HandleProtocol("hold/1", func(conn net.Conn, _ string) { echo <- struct{}{}; io.Copy(conn, conn) })
	ab, bb := serve(t, a), serve(t, b)
	stream, err := a.Dial(ctx, "B", bb, "hold/1")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	<-echo

	b.Cut(true)
	if !b.IsCut() {
		t.Fatal("not cut")
	}
	if _, err := b.Hello(ctx, "A", ab); !errors.Is(err, ErrCut) {
		t.Errorf("B calls A: %v", err)
	}
	if _, err := a.Hello(ctx, "B", bb); err == nil {
		t.Error("A reached B")
	}
	// TLS 1.3: A's side may finish before B's refusal arrives, but nothing
	// passes.
	if c, err := a.Dial(ctx, "B", bb, "hold/1"); err == nil {
		c.SetDeadline(time.Now().Add(3 * time.Second))
		c.Write([]byte("x"))
		if _, err := c.Read(make([]byte, 1)); err == nil {
			t.Error("a new connection to B carries data")
		}
		c.Close()
	}
	if _, err := b.Hello(ctx, "B", bb); err != nil {
		t.Errorf("B's own command: %v", err)
	}
	// The connection opened before: ends at its next exchange, after a second.
	time.Sleep(1100 * time.Millisecond)
	stream.SetDeadline(time.Now().Add(3 * time.Second))
	stream.Write([]byte("x"))
	if _, err := stream.Read(make([]byte, 1)); err == nil {
		t.Error("the open connection still carries data")
	}

	b.Cut(false)
	if _, err := a.Hello(ctx, "B", bb); err != nil {
		t.Errorf("back, A calls B: %v", err)
	}
	if _, err := b.Hello(ctx, "A", ab); err != nil {
		t.Errorf("back, B calls A: %v", err)
	}
}
