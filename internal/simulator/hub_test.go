package simulator

import "testing"

func TestNewStreamReceivesCurrentState(t *testing.T) {
	h := NewHub(1)
	h.Publish(Event{Type: "node", Hospital: "A", Node: "pharmacy", State: "running"})
	h.Publish(Event{Type: "node", Hospital: "A", Node: "pharmacy", State: "exited"})
	events, cancel, ok := h.Subscribe()
	if !ok {
		t.Fatal("subscribe refused")
	}
	defer cancel()
	select {
	case e := <-events:
		if e.State != "exited" {
			t.Fatalf("current state: %+v", e)
		}
	default:
		t.Fatal("current state missing")
	}
}
