package simulator

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const goodConfig = `demo: true
listen: "127.0.0.1:0"
compose: [../../demo/hospital-a/compose.yaml, ../../demo/network/compose.yaml]
actions: generated/actions.jsonl
`

func TestConfigNeedsDemoTrue(t *testing.T) {
	for name, raw := range map[string]string{
		"demo false":   strings.Replace(goodConfig, "demo: true", "demo: false", 1),
		"demo missing": strings.Replace(goodConfig, "demo: true\n", "", 1),
		"demo text":    strings.Replace(goodConfig, "demo: true", `demo: "yes please"`, 1),
	} {
		if _, err := ParseConfig([]byte(raw), "."); err == nil {
			t.Errorf("%s: accepted, want refused", name)
		}
	}
	if _, err := ParseConfig([]byte(goodConfig), "."); err != nil {
		t.Fatalf("demo: true refused: %v", err)
	}
}

func TestConfigListensOnLoopbackOnly(t *testing.T) {
	for _, listen := range []string{"0.0.0.0:18900", ":18900", "192.168.1.5:18900", "[::]:18900", "localhost:18900", "10.89.44.11:18900", "127.0.0.2:18900", "[::1]:18900"} {
		raw := strings.Replace(goodConfig, `"127.0.0.1:0"`, `"`+listen+`"`, 1)
		if _, err := ParseConfig([]byte(raw), "."); err == nil {
			t.Errorf("listen %q: accepted, want refused", listen)
		}
	}
}

func TestConfigRefusesUnknownFields(t *testing.T) {
	if _, err := ParseConfig([]byte(goodConfig+"demoo: true\n"), "."); err == nil {
		t.Fatal("a misspelled field was accepted")
	}
}

func TestConfigScreensAreLoopbackHTTPS(t *testing.T) {
	for _, url := range []string{"http://127.0.0.1:18080", "https://10.89.44.11:8080", "https://example.org"} {
		raw := goodConfig + "screens:\n  A: { url: \"" + url + "\", ca: x.pem }\n"
		if _, err := ParseConfig([]byte(raw), "."); err == nil {
			t.Errorf("screen %q: accepted, want refused", url)
		}
	}
	raw := goodConfig + "screens:\n  A: { url: \"https://127.0.0.1:18080\", ca: x.pem }\n"
	if _, err := ParseConfig([]byte(raw), "."); err != nil {
		t.Fatalf("a loopback screen was refused: %v", err)
	}
}

// Run is the whole program: with demo false it must not listen at all.
func TestRunDoesNotStartWithDemoFalse(t *testing.T) {
	testRunRefuses(t, strings.Replace(goodConfig, "demo: true", "demo: false", 1), "demo")
}

// Without the demo line at all, it does not start either.
func TestRunDoesNotStartWithDemoMissing(t *testing.T) {
	testRunRefuses(t, strings.Replace(goodConfig, "demo: true\n", "", 1), "demo")
}

// A listen address beyond this computer: the program does not start.
func TestRunRefusesNonLoopbackListen(t *testing.T) {
	testRunRefuses(t, strings.Replace(goodConfig, `"127.0.0.1:0"`, `"0.0.0.0:0"`, 1), "listen")
}

func testRunRefuses(t *testing.T, raw, want string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "simulator.yaml")
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	fake := newFake()
	listened := false
	err := Run(context.Background(), path, fake, func(net.Addr) { listened = true })
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("Run: %v, want a refusal naming %s", err, want)
	}
	if listened {
		t.Fatal("it listened before refusing")
	}
	if len(fake.calls()) != 0 {
		t.Fatalf("podman was called: %v", fake.calls())
	}
	if _, err := os.Stat(filepath.Join(dir, "generated")); !os.IsNotExist(err) {
		t.Fatal("it wrote the action log before refusing")
	}
}

// Run with a good configuration listens on 127.0.0.1 and stops with ctx.
func TestRunListensOnLoopback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "simulator.yaml")
	abs, err := filepath.Abs("../../demo")
	if err != nil {
		t.Fatal(err)
	}
	raw := strings.ReplaceAll(goodConfig, "../../demo", abs)
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() { done <- Run(ctx, path, newFake(), func(a net.Addr) { got <- a }) }()
	select {
	case a := <-got:
		if ip := a.(*net.TCPAddr).IP; !ip.Equal(net.IPv4(127, 0, 0, 1)) {
			t.Errorf("listens on %v, want 127.0.0.1", ip)
		}
	case err := <-done:
		t.Fatalf("Run stopped: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("never listened")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run after cancel: %v", err)
	}
}
