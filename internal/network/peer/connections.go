package peer

import (
	"net"
	"sync"
	"time"
)

const (
	// ConnectionsPerHospital is how many connections of a protocol (Raft) one
	// hospital may hold open at once on this peer port.
	ConnectionsPerHospital = 16
	// NewConnectionsPerHour is how many such connections it may open in an
	// hour. A working hospital opens a new one only when one broke.
	NewConnectionsPerHour = 600
)

// holds counts the open connections of each hospital, by the name its key has
// in the signed list. A hospital that opens connections without end would
// otherwise cost this one a goroutine and a file descriptor for each.
type holds struct {
	mu    sync.Mutex
	limit int
	open  map[string]int
	noise map[string]*throttle
	now   func() time.Time
}

func newHolds(limit int) *holds {
	return &holds{limit: limit, open: map[string]int{}, noise: map[string]*throttle{}, now: time.Now}
}

// take counts one more connection of who. When it is over the limit it says
// whether to write a log line, and how many were refused since the last one.
func (h *holds) take(who string) (ok, log bool, refused int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.open[who] < h.limit {
		h.open[who]++
		return true, false, 0
	}
	n := h.noise[who]
	if n == nil {
		n = &throttle{}
		h.noise[who] = n
	}
	log, refused = n.note(h.now())
	return false, log, refused
}

func (h *holds) release(who string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.open[who]--; h.open[who] <= 0 {
		delete(h.open, who)
	}
}

// admit lets a protocol connection of caller in, or closes it. It reports
// whether the connection may go on. The caller calls leave when it ends.
func (p *Peer) admit(conn net.Conn, caller string) (leave func(), ok bool) {
	taken, log, refused := p.holds.take(caller)
	if !taken {
		if log {
			p.log.Warn("peer refused", "from", caller, "reason", "too many open connections",
				"limit", p.holds.limit, "refused", refused)
		}
		conn.Close()
		return nil, false
	}
	if v := p.opened.ask(caller); !v.ok {
		if v.log {
			p.log.Warn("peer refused", "from", caller, "reason", "too many new connections",
				"limit", p.opened.limit, "refused", v.refused, "wait", v.wait.Round(time.Second))
		}
		p.holds.release(caller)
		conn.Close()
		return nil, false
	}
	return func() { p.holds.release(caller) }, true
}
