package agree

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/raft"
)

// protocol is what Raft's connections ask the peer port for.
const protocol = "hospital-raft/1"

var errRecovering = errors.New("agree: no vote while catching up")

// stream carries Raft over the peer port, so over mutual TLS with keys from the
// signed list. Raft's address of a hospital is its name.
type stream struct {
	a      *Agreement
	in     chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newStream(a *Agreement) *stream {
	return &stream{a: a, in: make(chan net.Conn), closed: make(chan struct{})}
}

// take gives a connection to Raft, and returns when it is closed.
func (s *stream) take(conn net.Conn) {
	done := make(chan struct{})
	c := &tracked{Conn: conn, done: done}
	defer c.Close()
	select {
	case s.in <- c:
	case <-s.closed:
		return
	case <-time.After(5 * time.Second):
		return
	}
	select {
	case <-done:
	case <-s.closed:
	}
}

type tracked struct {
	net.Conn
	once sync.Once
	done chan struct{}
}

func (t *tracked) Close() error {
	err := net.ErrClosed
	t.once.Do(func() {
		err = t.Conn.Close()
		close(t.done)
	})
	return err
}

func (s *stream) Accept() (net.Conn, error) {
	select {
	case c := <-s.in:
		return c, nil
	case <-s.closed:
		return nil, net.ErrClosed
	}
}

func (s *stream) Close() error {
	s.once.Do(func() { close(s.closed) })
	return nil
}

func (s *stream) Addr() net.Addr { return named(s.a.name) }

func (s *stream) Dial(to raft.ServerAddress, timeout time.Duration) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	address, err := s.a.opt.Address(string(to))
	if err != nil {
		return nil, err
	}
	return s.a.peer.Dial(ctx, string(to), address, protocol)
}

type named string

func (named) Network() string  { return "hospital" }
func (n named) String() string { return string(n) }

// cautious is Raft's transport, except that a hospital that lost its disk
// neither votes nor asks for votes until it caught up. It has forgotten what
// it stored and whom it voted for: its vote could give the lead to a hospital
// that misses an agreed entry, which would then be lost.
type cautious struct {
	*raft.NetworkTransport
	recovering *atomic.Bool
	in         chan raft.RPC
}

func newCautious(t *raft.NetworkTransport, recovering *atomic.Bool, stop <-chan struct{}) *cautious {
	c := &cautious{t, recovering, make(chan raft.RPC)}
	go func() {
		for {
			select {
			case rpc := <-t.Consumer():
				if recovering.Load() && asksVote(rpc.Command) {
					rpc.Respond(nothing(rpc.Command), errRecovering)
					continue
				}
				select {
				case c.in <- rpc:
				case <-stop:
					return
				}
			case <-stop:
				return
			}
		}
	}()
	return c
}

func asksVote(command any) bool {
	switch command.(type) {
	case *raft.RequestVoteRequest, *raft.RequestPreVoteRequest, *raft.TimeoutNowRequest:
		return true
	}
	return false
}

// nothing is the empty answer that goes with a refusal.
func nothing(command any) any {
	switch command.(type) {
	case *raft.RequestVoteRequest:
		return &raft.RequestVoteResponse{}
	case *raft.RequestPreVoteRequest:
		return &raft.RequestPreVoteResponse{}
	default:
		return &raft.TimeoutNowResponse{}
	}
}

func (c *cautious) Consumer() <-chan raft.RPC { return c.in }

func (c *cautious) RequestVote(id raft.ServerID, to raft.ServerAddress, q *raft.RequestVoteRequest, r *raft.RequestVoteResponse) error {
	if c.recovering.Load() {
		return errRecovering
	}
	return c.NetworkTransport.RequestVote(id, to, q, r)
}

func (c *cautious) RequestPreVote(id raft.ServerID, to raft.ServerAddress, q *raft.RequestPreVoteRequest, r *raft.RequestPreVoteResponse) error {
	if c.recovering.Load() {
		return errRecovering
	}
	return c.NetworkTransport.RequestPreVote(id, to, q, r)
}
