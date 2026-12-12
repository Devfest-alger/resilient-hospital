package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
)

// #181 on one gateway (B), over its real peer port and join door: D's PC
// sends public parts only; B's approval alone is 1 of the 2 needed. Agreeing
// between three hospitals is tested in internal/network/agree and the demo
// (demo/network/check_join.sh).
func TestJoinDoorOnOneGateway(t *testing.T) {
	data, keys := gatewayData(t)
	quiet := slog.New(slog.DiscardHandler)
	dir := t.TempDir()
	network := filepath.Join(dir, "network.yaml")
	cfg := filepath.Join(dir, "b.yaml")
	for path, text := range map[string]string{
		network: "key: " + filepath.Join(keys, "B.key") + "\n",
		cfg:     fmt.Sprintf("hospital: B\ndepartments: [maternity]\ngateway: true\nlisten: \"127.0.0.1:8080\"\ndata: %s\nnetwork: %s\n", data, network),
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c, err := config.Load(cfg)
	if err != nil {
		t.Fatal(err)
	}
	trail, err := audit.Open(filepath.Join(data, node.AuditFile))
	if err != nil {
		t.Fatal(err)
	}
	defer trail.Close()
	g, err := loadNetwork(c, quiet)
	if err != nil {
		t.Fatal(err)
	}
	g.peer.Cut(true) // A and C are not running: do not wait for them
	agreement, err := openAgreement(c, g, quiet)
	if err != nil {
		t.Fatal(err)
	}
	book, err := openInvitations(data, c.Hospital, g)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g.address = ln.Addr().String()
	door, h, address, err := openJoin(c, g, agreement, book, trail, quiet)
	if err != nil {
		t.Fatal(err)
	}
	defer door.Close()
	if !strings.HasSuffix(address, ":"+JoinPort) {
		t.Fatalf("the door listens at %s", address)
	}
	doorLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	doorSrv := newServer(h, nil)
	defer doorSrv.Close()
	go doorSrv.Serve(doorLn)
	peerSrv := g.peer.Server()
	defer peerSrv.Close()
	go peerSrv.ServeTLS(ln, "", "")
	ctx := t.Context()

	// D's own PC: its keys, its authority certificate.
	pcD := t.TempDir()
	os.WriteFile(filepath.Join(pcD, "ca.crt"), []byte(nebulaCA), 0o600)
	code, _, err := book.Make(ctx, "D", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-name", "D", "-via", doorLn.Addr().String(), "-code", code, "-keys", pcD,
		"-ca", filepath.Join(pcD, "ca.crt"), "-address", "10.42.4.1", "-range", "10.42.4.0/24"}

	// What leaves D's PC holds nothing of D's key file.
	r, err := joinRequest("D", code, pcD, filepath.Join(pcD, "ca.crt"), "10.42.4.1", "10.42.4.0/24", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	sent, _ := json.Marshal(r)
	private, _ := os.ReadFile(filepath.Join(pcD, "D.key"))
	for _, line := range strings.Split(string(private), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[0] != "name:" && strings.Contains(string(sent), strings.Trim(f[1], `"`)) {
			t.Fatalf("the request carries %s", f[0])
		}
	}

	var out strings.Builder
	if err := runJoin(ctx, args, &out, io.Discard); err != nil {
		t.Fatalf("join: %v", err)
	}
	fp := strings.TrimSpace(out.String()[strings.LastIndex(out.String(), ": ")+2:])
	if !strings.Contains(out.String(), "D wants to join") || len(fp) != 64 {
		t.Fatalf("join said: %s", out.String())
	}
	if err := runJoin(ctx, args, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "already used") {
		t.Fatalf("the same code twice: %v", err)
	}

	a, err := askGateway(ctx, g, c.Hospital, "GET", requestsMy, nil)
	if err != nil || len(a.Requests) != 1 || a.Requests[0].Fingerprint != fp {
		t.Fatalf("requests: %+v %v", a, err)
	}
	id := a.Requests[0].ID
	body, _ := json.Marshal(signAsk{At: "B", ID: id, Fingerprint: strings.Repeat("0", 64)})
	if _, err := askGateway(ctx, g, c.Hospital, "POST", approvePath, body); err == nil || !strings.Contains(err.Error(), "fingerprint") {
		t.Fatalf("another fingerprint: %v", err)
	}
	body, _ = json.Marshal(signAsk{At: "B", ID: id, Fingerprint: fp})
	a, err = askGateway(ctx, g, c.Hospital, "POST", approvePath, body)
	if err != nil || a.Request == nil || strings.Join(a.Request.SignedBy, ",") != "B" || a.Request.State != "pending" {
		t.Fatalf("B approves, 1 of the 2 needed: %+v %v", a.Request, err)
	}

	// Nothing changed in the list B trusts.
	raw, err := g.peer.Call(ctx, "B", g.address, "GET", agreedPath, nil, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if l, err := directory.Load(raw); err != nil || l.Version() != 1 {
		t.Fatalf("trusted: %v", err)
	}
}
