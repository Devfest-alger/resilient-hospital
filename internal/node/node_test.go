package node

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/nodetls"
)

// deadAddress returns an address where nothing listens.
func deadAddress(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

func fingerprint(t *testing.T) string {
	t.Helper()
	fp, _, err := nodetls.Generate(t.TempDir(), "other")
	if err != nil {
		t.Fatal(err)
	}
	return fp
}

// maternity returns the configuration of hospital A's maternity node, whose
// gateway and pharmacy are stopped.
func maternity(t *testing.T) *config.Config {
	t.Helper()
	data := filepath.Join(t.TempDir(), "maternity")
	if _, _, err := nodetls.Generate(data, "maternity"); err != nil {
		t.Fatal(err)
	}
	return &config.Config{
		Hospital:    "A",
		Departments: []string{"maternity"},
		Listen:      "127.0.0.1:0",
		Data:        data,
		Siblings: map[string]config.Sibling{
			"gateway":  {URL: "https://" + deadAddress(t), Fingerprint: fingerprint(t)},
			"pharmacy": {URL: "https://" + deadAddress(t), Fingerprint: fingerprint(t)},
		},
	}
}

// Done when: stop the gateway and the other departments, and maternity
// still works.
func TestMaternityWorksAlone(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n, err := Open(ctx, maternity(t), nil, Options{Every: 5 * time.Millisecond, MaxWait: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		n.Run(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()

	start := time.Now()
	for i := 0; i < 20; i++ {
		if _, err := n.Log.Write(ctx, feed.Draft{Type: "care.note", By: "staff-017", Subject: "patient-1", To: []string{"pharmacy"}}); err != nil {
			t.Fatal(err)
		}
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("20 local actions took %v: local work waited for others", took)
	}
	events, err := n.Log.Events(ctx, 0, 100)
	if err != nil || len(events) != 20 {
		t.Fatalf("read back %d events, %v", len(events), err)
	}

	// The banner says who is unreachable, and since when.
	deadline := time.Now().Add(10 * time.Second)
	for {
		var answer struct {
			Data  []feed.SiblingState `json:"data"`
			Error any                 `json:"error"`
		}
		w := httptest.NewRecorder()
		n.API().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/departments/status", nil))
		if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
			t.Fatal(err)
		}
		down := 0
		for _, s := range answer.Data {
			if !s.Reachable && s.UnreachableSince != nil {
				down++
			}
		}
		if len(answer.Data) == 2 && down == 2 && answer.Error == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("banner = %+v", answer.Data)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Hospitals B and C run one node with no siblings: no key, no node port.
func TestSingleNodeHospital(t *testing.T) {
	cfg := &config.Config{Hospital: "B", Departments: config.Departments, Gateway: true, Listen: ":0", Data: t.TempDir(), Network: "n.yaml"}
	n, err := Open(context.Background(), cfg, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	if h, _ := n.NodePort(); h != nil {
		t.Fatal("a node without siblings opened a node port")
	}
}

func TestRefusesMissingKey(t *testing.T) {
	cfg := maternity(t)
	cfg.Data = t.TempDir() // no key here
	if n, err := Open(context.Background(), cfg, nil, Options{}); err == nil {
		n.Close()
		t.Fatal("started a node port without a key")
	}
}

func TestRefusesOwnKeyAsSibling(t *testing.T) {
	cfg := maternity(t)
	own, _, err := nodetls.Generate(cfg.Data, "maternity")
	if err != nil {
		t.Fatal(err)
	}
	s := cfg.Siblings["pharmacy"]
	s.Fingerprint = own
	cfg.Siblings["pharmacy"] = s
	if n, err := Open(context.Background(), cfg, nil, Options{}); err == nil {
		n.Close()
		t.Fatal("accepted its own key as a sibling's")
	}
}
