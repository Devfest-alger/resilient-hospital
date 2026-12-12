package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/network/peer"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
	_ "modernc.org/sqlite"
)

func TestAuditCheckCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.db")
	l, err := audit.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, reason := range []string{"ward round", "consult", "follow-up"} {
		r := audit.Record{Who: "staff-017", Role: "doctor", Patient: "file-1", Action: "view", Decision: audit.Allowed, Reason: reason}
		if _, err := l.Append(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
	l.Close()

	var out bytes.Buffer
	if err := runAudit(context.Background(), []string{"check", "-db", path}, &out, &out); err != nil || !strings.Contains(out.String(), "intact: 3 lines") {
		t.Fatalf("intact chain: %v %q", err, out.String())
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"DROP TRIGGER audit_no_update", "UPDATE audit_log SET reason = 'edited' WHERE seq = 2"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	err = runAudit(context.Background(), []string{"check", "-db", path}, &out, &out)
	if err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("edited line not named: %v", err)
	}
}

func TestAuditCheckNeverCreatesADatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.db")
	var out bytes.Buffer
	if err := runAudit(context.Background(), []string{"check", "-db", path}, &out, &out); err == nil {
		t.Fatal("a missing database passed")
	}
	if err := runAudit(context.Background(), []string{"check"}, &out, &out); err == nil {
		t.Fatal("missing -db passed")
	}
}

// The checkpoint commands over the real peer port. Alone, nothing can be
// agreed, and only the hospital itself may ask.
func TestAuditCheckpointCommand(t *testing.T) {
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
	r := audit.Record{Who: "staff-017", Role: "doctor", Patient: "file-1", Action: "view", Decision: audit.Allowed, Reason: "ward round"}
	if _, err := trail.Append(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	g, err := loadNetwork(c, quiet)
	if err != nil {
		t.Fatal(err)
	}
	agreement, err := openAgreement(c, g, quiet)
	if err != nil {
		t.Fatal(err)
	}
	auditRoutes(c.Hospital, g, agreement, trail)
	directoryRoutes(c.Hospital, g, agreement, trail, quiet)
	book, err := openInvitations(data, c.Hospital, g)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	inviteRoutes(c.Hospital, g, book, trail, quiet)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- agreement.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := g.peer.Server()
	defer srv.Close()
	go srv.ServeTLS(ln, "", "")
	g.address = ln.Addr().String()

	var out strings.Builder
	for range 50 { // the peer port is opening
		out.Reset()
		if err = askAudit(ctx, g, c.Hospital, "check", &out); err == nil {
			break
		}
	}
	if err != nil || out.String() != "audit chain intact: 1 lines, no agreed checkpoint yet\n" {
		t.Errorf("check: %q, %v", out.String(), err)
	}
	if err := askAudit(ctx, g, c.Hospital, "checkpoint", &out); err == nil || !strings.Contains(err.Error(), "not agreed") {
		t.Errorf("checkpoint alone: %v", err)
	}

	// #179: proposing a list alone is not agreed, and the attempt is audited.
	stored, err := os.ReadFile(filepath.Join(data, storedDirectory))
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := askPropose(ctx, g, c.Hospital, stored, &out); err == nil || !strings.Contains(out.String(), "signed list version 1: not agreed") {
		t.Errorf("propose alone: %q %v", out.String(), err)
	}
	db, err := sql.Open("sqlite", filepath.Join(data, node.AuditFile))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var action, decision, reason string
	if err := db.QueryRow(`SELECT action, decision, reason FROM audit_log ORDER BY seq DESC LIMIT 1`).Scan(&action, &decision, &reason); err != nil {
		t.Fatal(err)
	}
	if action != "directory_propose" || decision != audit.Denied || !strings.Contains(reason, "signed list version 1: not agreed") {
		t.Errorf("audit: %s %s %s", action, decision, reason)
	}

	// #180: an invitation, audited without its code, redeemed once.
	out.Reset()
	if err := askInvite(ctx, g, c.Hospital, "D", &out); err != nil {
		t.Fatalf("invite: %v", err)
	}
	code := strings.Split(out.String(), "\n")[1]
	if err := db.QueryRow(`SELECT action, decision, reason FROM audit_log ORDER BY seq DESC LIMIT 1`).Scan(&action, &decision, &reason); err != nil {
		t.Fatal(err)
	}
	if action != "invite" || decision != audit.Allowed || !strings.HasPrefix(reason, "invitation for D, until ") || strings.Contains(reason, code) {
		t.Errorf("audit: %s %s %s", action, decision, reason)
	}
	if _, err := book.Use(ctx, code, "D", time.Now()); err != nil {
		t.Errorf("the code: %v", err)
	}
	for _, bad := range []string{"", "D E", "../x", strings.Repeat("d", 65)} {
		if err := askInvite(ctx, g, c.Hospital, bad, io.Discard); err == nil {
			t.Errorf("invite %q: made", bad)
		}
	}

	// Hospital A, listed, may not ask B about B's audit.
	_, keyA, err := readSigningKey(filepath.Join(keys, "A.key"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := peer.New("A", keyA, g.list, quiet)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Call(ctx, "B", g.address, http.MethodPost, invitePath, []byte("D"), 4<<10); !errors.As(err, new(*peer.StatusError)) {
		t.Errorf("invite by another hospital: %v", err)
	}
	if _, err := a.Call(ctx, "B", g.address, http.MethodPost, proposePath, stored, 4<<10); !errors.As(err, new(*peer.StatusError)) {
		t.Errorf("propose by another hospital: %v", err)
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		_, err := a.Call(ctx, "B", g.address, method, "/peer/audit/checkpoint", nil, 4<<10)
		if status := (*peer.StatusError)(nil); !errors.As(err, &status) || status.Code != http.StatusForbidden {
			t.Errorf("%s by another hospital: %v", method, err)
		}
	}

	for _, args := range [][]string{{"checkpoint"}, {"checkpoint", "-db", "x"}, {"check", "-db", "x", "-config", cfg}} {
		if err := runAudit(ctx, args, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("%v: %v", args, err)
		}
	}
}
