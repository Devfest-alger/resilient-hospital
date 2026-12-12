package simulator

import (
	"context"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
	"github.com/Devfest-alger/resilient-hospital/internal/nodetls"
)

// The real SQLite nodes, mTLS feed reader and screen status API drive the SSE
// department event. Only Podman's container inventory is fake in this test.
func TestRealDepartmentStatusPipelineWithin5s(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gd, pd := t.TempDir(), t.TempDir()
	gf, _, err := nodetls.Generate(gd, "gateway")
	if err != nil {
		t.Fatal(err)
	}
	pf, _, err := nodetls.Generate(pd, "pharmacy")
	if err != nil {
		t.Fatal(err)
	}
	gs, ps := httptest.NewUnstartedServer(nil), httptest.NewUnstartedServer(nil)
	defer gs.Close()
	defer ps.Close()
	gw, err := node.Open(ctx, &config.Config{Hospital: "A", Gateway: true, Departments: config.Departments, Data: gd, Siblings: map[string]config.Sibling{"pharmacy": {URL: "https://" + ps.Listener.Addr().String(), Fingerprint: pf}}}, nil, node.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	ph, err := node.Open(ctx, &config.Config{Hospital: "A", Departments: []string{"pharmacy"}, Data: pd, Siblings: map[string]config.Sibling{"gateway": {URL: "https://" + gs.Listener.Addr().String(), Fingerprint: gf}}}, nil, node.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer ph.Close()
	gs.Config.Handler, gs.TLS = gw.NodePort()
	gs.StartTLS()
	ps.Config.Handler, ps.TLS = ph.NodePort()
	ps.StartTLS()
	screen := httptest.NewTLSServer(gw.API())
	defer screen.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: screen.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	a := startAPI(t, 4)
	events, _ := a.stream(t)
	done := make(chan struct{})
	go func() { defer close(done); gw.Run(ctx) }()
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		(&Watcher{Ctl: a.ctl, Screens: map[string]Screen{"A": {URL: screen.URL, CA: ca}}}).Run(ctx)
	}()
	defer func() { cancel(); <-done; <-watchDone }()
	waitFor(t, events, 5*time.Second, "real pharmacy reachable", func(e Event) bool { return e.Type == "department" && e.Node == "pharmacy" && e.State == "reachable" })
	began := time.Now()
	ps.Close()
	waitFor(t, events, 5*time.Second, "real pharmacy unreachable", func(e Event) bool { return e.Type == "department" && e.Node == "pharmacy" && e.State == "unreachable" })
	t.Logf("real department mTLS reader -> SQLite node API -> simulator SSE: %s", time.Since(began))
}
