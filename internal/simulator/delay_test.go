package simulator

import (
	"net/http"
	"strings"
	"testing"
)

// Delay is bounded, expressed as argument words, and scoped to the selected peer.
func TestDelayAPI(t *testing.T) {
	a := startAPI(t, 4)
	for _, body := range []string{`{"milliseconds":-1}`, `{"milliseconds":10001}`} {
		if r := a.post(t, "/api/links/A/B/delay", body); r.StatusCode != http.StatusBadRequest {
			t.Fatalf("invalid delay: %s", r.Status)
		}
	}
	if r := a.post(t, "/api/links/A/B/delay", `{"milliseconds":250}`); r.StatusCode != http.StatusOK {
		t.Fatalf("delay: %s", r.Status)
	}
	seen := 0
	for _, call := range a.fake.calls() {
		if len(call) > 2 && call[0] == "exec" && call[2] == "tc" {
			words := strings.Join(call, " ")
			if strings.Contains(words, "netem delay 250ms") {
				seen++
			}
		}
	}
	if seen != 2 {
		t.Fatalf("delay on %d sides, want 2", seen)
	}
	if r := a.post(t, "/api/links/A/B/restore", ""); r.StatusCode != http.StatusOK {
		t.Fatalf("restore: %s", r.Status)
	}
}
