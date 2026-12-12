package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/network/queue"
)

// gatewayC is hospital C's configuration, with the same signed list as B.
func gatewayC(t *testing.T, bConfig *config.Config, keys string) string {
	t.Helper()
	data, dir := t.TempDir(), t.TempDir()
	list, err := os.ReadFile(filepath.Join(bConfig.Data, storedDirectory))
	if err != nil {
		t.Fatal(err)
	}
	network, cfg := filepath.Join(dir, "network.yaml"), filepath.Join(dir, "c.yaml")
	for path, text := range map[string]string{
		filepath.Join(data, storedDirectory): string(list),
		network:                              "key: " + filepath.Join(keys, "C.key") + "\n",
		cfg:                                  fmt.Sprintf("hospital: C\ngateway: true\nlisten: \"127.0.0.1:8080\"\ndata: %s\nnetwork: %s\n", data, network),
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return cfg
}

// A message waits for C, who is cut off. B's gateway bundles it, a device
// carries it to C, C takes it in and signs a receipt, and the receipt carried
// back marks the bundle and the message delivered. Every step is the command
// a person runs.
func TestCourierCommands(t *testing.T) {
	bFile, bc, n, g, keys := gatewayB(t)
	cFile := gatewayC(t, bc, keys)
	tx, err := n.DB.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := queue.Enqueue(t.Context(), tx, "B", "C", queue.KindNote, []byte("invented"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	o := openOutbox(bc, n, g, nil, nil)
	if _, err := o.Fill(t.Context(), "C"); err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) string {
		t.Helper()
		var out strings.Builder
		if err := runCourier(t.Context(), args, &out, io.Discard); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out.String()
	}
	if got := run("list", "-config", bFile); !strings.Contains(got, "to C") || !strings.Contains(got, "waiting") {
		t.Fatalf("list: %s", got)
	}
	device := t.TempDir()
	run("export", "-config", bFile, "-to", "C", "-dir", device)
	files, _ := filepath.Glob(filepath.Join(device, "*.bundle"))
	if len(files) != 1 {
		t.Fatalf("on the device: %v", files)
	}
	if got := run("list", "-config", bFile); !strings.Contains(got, "in_transit") {
		t.Fatalf("list: %s", got)
	}
	receipt := filepath.Join(device, "receipt")
	run("receive", "-config", cFile, "-in", files[0], "-out", receipt)
	// The same exact bundle transports its cached receipt without reaccepting it.
	if err := runCourier(t.Context(), []string{"receive", "-config", cFile, "-in", files[0], "-out", receipt + "2"}, io.Discard, io.Discard); err != nil {
		t.Fatalf("receipt retry: %v", err)
	}
	run("confirm", "-config", bFile, "-in", receipt)
	if got := run("list", "-config", bFile); !strings.Contains(got, "delivered") {
		t.Fatalf("list: %s", got)
	}
	out, err := queue.Outbox(t.Context(), n.DB, 10)
	if err != nil || len(out) != 1 || out[0].ID != msg || out[0].State != queue.Delivered {
		t.Fatalf("outbox %+v %v", out, err)
	}
	// C cannot confirm with B's receipt file given to the wrong side.
	if err := runCourier(t.Context(), []string{"confirm", "-config", cFile, "-in", receipt}, io.Discard, io.Discard); err == nil {
		t.Error("C took its own receipt")
	}
	for _, args := range [][]string{nil, {"list"}, {"export", "-config", bFile}, {"list", "-config", bFile, "-to", "C"}, {"nope", "-config", bFile}} {
		if err := runCourier(t.Context(), args, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("%v: %v", args, err)
		}
	}
}
