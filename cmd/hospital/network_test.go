package main

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/network/peer"
	"github.com/Devfest-alger/resilient-hospital/internal/network/queue"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
)

// gatewayB is hospital B with its node open and its network read, as run does.
func gatewayB(t *testing.T) (cfg string, c *config.Config, n *node.Node, g *gatewayNetwork, keys string) {
	t.Helper()
	data, keys := gatewayData(t)
	dir := t.TempDir()
	network := filepath.Join(dir, "network.yaml")
	cfg = filepath.Join(dir, "b.yaml")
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
	n, err = node.Open(t.Context(), c, nil, node.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { n.Close() })
	g, err = loadNetwork(c, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return cfg, c, n, g, keys
}

// The command asks this hospital's own running gateway. A and C are in the
// signed list and not running, so both are unreachable, and B is not listed.
func TestPeersCommand(t *testing.T) {
	_, c, n, g, keys := gatewayB(t)
	openStatus(c, n, g, slog.New(slog.DiscardHandler))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := g.peer.Server()
	defer srv.Close()
	go srv.ServeTLS(ln, "", "")
	g.address = ln.Addr().String()

	// One message waits for C, in the real outbox.
	tx, err := n.DB.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := queue.Enqueue(t.Context(), tx, "B", "C", queue.KindNote, []byte("invented"), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var out strings.Builder
	if err := askPeers(t.Context(), g, c.Hospital, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "A ") || !strings.HasPrefix(lines[1], "C ") {
		t.Fatalf("output:\n%s", out.String())
	}
	if !strings.Contains(lines[0], "unreachable, never seen, 0 waiting") || !strings.Contains(lines[1], "unreachable, never seen, 1 waiting") {
		t.Errorf("output:\n%s", out.String())
	}

	// Only this hospital's own command may read it over the peer port: A,
	// which is in the signed list, is refused.
	_, aKey, err := readSigningKey(filepath.Join(keys, "A.key"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := peer.New("A", aKey, g.list, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Call(t.Context(), "B", g.address, "GET", "/peer/network", nil, 1<<20)
	if status := (*peer.StatusError)(nil); !errors.As(err, &status) || status.Code != http.StatusForbidden {
		t.Errorf("another hospital reads the status: %v", err)
	}

	for _, args := range [][]string{{}, {"-config", ""}, {"-config", "x", "extra"}} {
		if err := runPeers(t.Context(), args, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("%v: %v", args, err)
		}
	}
}

// The screens' route needs a signed-in account: anything else is denied.
func TestNetworkStatusRouteNeedsSignIn(t *testing.T) {
	_, c, n, g, _ := gatewayB(t)
	tracker := openStatus(c, n, g, slog.New(slog.DiscardHandler))
	if err := n.Staff.First(t.Context(), "admin-001", "Invented Admin", "admin invented 1"); err != nil {
		t.Fatal(err)
	}
	h := routes(withNetworkStatus(n.API(), n.Staff, tracker))

	get := func(cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/network/status", nil)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for name, cookie := range map[string]*http.Cookie{
		"no session":   nil,
		"invented one": {Name: "session-B-gateway", Value: "not-a-token"},
		"empty cookie": {Name: "session-B-gateway", Value: ""},
		"another name": {Name: "session", Value: "x"},
	} {
		w := get(cookie)
		if w.Code != 401 || strings.Contains(w.Body.String(), `"name"`) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := get(nil); w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("a refusal is JSON: %q", w.Header().Get("Content-Type"))
	}

	login := httptest.NewRequest("POST", "/api/session", strings.NewReader(`{"id":"admin-001","password":"admin invented 1"}`))
	login.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, login)
	if w.Code != 200 || len(w.Result().Cookies()) == 0 {
		t.Fatalf("sign in: %d %s", w.Code, w.Body)
	}
	signed := get(w.Result().Cookies()[0])
	if signed.Code != 200 || !strings.Contains(signed.Body.String(), `"name":"A"`) || !strings.Contains(signed.Body.String(), `"name":"C"`) {
		t.Errorf("signed in: %d %s", signed.Code, signed.Body)
	}
	// Only GET exists.
	r := httptest.NewRequest("POST", "/api/network/status", nil)
	r.AddCookie(w.Result().Cookies()[0])
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, r)
	if w2.Code == 200 {
		t.Errorf("POST answered %d", w2.Code)
	}
}
