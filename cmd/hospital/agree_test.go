package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
)

// The command over the real peer port. Alone, nothing can be agreed.
func TestAgreeCommand(t *testing.T) {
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
	g, err := loadNetwork(c, quiet)
	if err != nil {
		t.Fatal(err)
	}
	agreement, err := openAgreement(c, g, quiet)
	if err != nil {
		t.Fatal(err)
	}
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
	ask := func(args ...string) (string, error) {
		var out strings.Builder
		err := askAgree(ctx, g, c.Hospital, args[0], strings.Join(args[1:], ""), &out)
		return out.String(), err
	}
	out := ""
	for range 50 { // the agreement is starting
		if out, err = ask("status"); err == nil {
			break
		}
	}
	if err != nil || !regexp.MustCompile(`^hospital B: leader nobody, last position 0`).MatchString(out) {
		t.Errorf("status: %q, %v", out, err)
	}
	if out, err := ask("list"); err != nil || out != "" {
		t.Errorf("list: %q, %v", out, err)
	}
	if _, err := ask("test", "invented"); err == nil || !strings.Contains(err.Error(), "not agreed") {
		t.Errorf("test: %v", err)
	}
	for _, args := range [][]string{{}, {"status"}, {"test", "-config", cfg}, {"list", "-config", cfg, "-text", "x"}} {
		if err := runAgree(ctx, args, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("%v: %v", args, err)
		}
	}
}
