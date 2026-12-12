package simulator

import (
	"sync"
	"time"
)

// Event is one thing that happened, as the stream sends it.
type Event struct {
	Time     time.Time `json:"time"`
	Type     string    `json:"type"` // node, reachability, queue, leader, agreement, department, refusal, message, audit, log, action
	Hospital string    `json:"hospital,omitempty"`
	Node     string    `json:"node,omitempty"`
	Peer     string    `json:"peer,omitempty"`
	State    string    `json:"state,omitempty"`
	Value    string    `json:"value,omitempty"`
	Text     string    `json:"text,omitempty"`
}

// Hub hands each event to every connected stream. It holds at most
// maxClients streams; a slow client misses events rather than slowing the
// others.
type Hub struct {
	mu         sync.Mutex
	maxClients int
	clients    map[chan Event]struct{}
	latest     map[string]Event
}

// clientBuffer is how many events wait for one client before it misses some.
const clientBuffer = 128

// NewHub allows at most maxClients streams at once.
func NewHub(maxClients int) *Hub {
	return &Hub{maxClients: maxClients, clients: map[chan Event]struct{}{}, latest: map[string]Event{}}
}

// Subscribe takes a stream slot. ok is false when every slot is taken.
// cancel gives the slot back.
func (h *Hub) Subscribe() (events <-chan Event, cancel func(), ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.clients) >= h.maxClients {
		return nil, nil, false
	}
	ch := make(chan Event, clientBuffer)
	h.clients[ch] = struct{}{}
	for _, e := range h.latest {
		ch <- e
	}
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			delete(h.clients, ch)
		})
	}, true
}

// Publish sends e to every stream, without waiting for any.
func (h *Hub) Publish(e Event) {
	if e.Time.IsZero() {
		e.Time = time.Now().UTC()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	switch e.Type {
	case "node", "reachability", "queue", "leader", "agreement", "department":
		key := e.Type + "/" + e.Hospital + "/" + e.Node + "/" + e.Peer
		if _, exists := h.latest[key]; exists || len(h.latest) < clientBuffer {
			h.latest[key] = e
		}
	}
	for ch := range h.clients {
		select {
		case ch <- e:
		default:
		}
	}
}
