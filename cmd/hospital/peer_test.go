package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
)

// gatewayData is a data folder holding the signed list of A, B and C, and each
// hospital's key file next to it.
func gatewayData(t *testing.T) (data, keys string) {
	t.Helper()
	keys = t.TempDir()
	at := func(name string) string { return filepath.Join(keys, name) }
	if err := os.WriteFile(at("ca.crt"), []byte(nebulaCA), 0o600); err != nil {
		t.Fatal(err)
	}
	public := map[string]string{}
	for _, name := range []string{"A", "B", "C"} {
		public[name] = must(t, "keygen", "-name", name, "-out", keys)
	}
	list := at("list.signed")
	must(t, "create", "-draft", draft(t, keys, "1", public), "-out", list)
	must(t, "sign", "-file", list, "-key", at("A.key"))
	must(t, "sign", "-file", list, "-key", at("B.key"))
	fp := regexp.MustCompile(`fingerprint: ([0-9a-f]{64})`).FindStringSubmatch(must(t, "show", "-file", list))
	data = t.TempDir()
	must(t, "import", "-data", data, "-file", list, "-fingerprint", fp[1])
	return data, keys
}

func TestGatewayNetworkFile(t *testing.T) {
	data, keys := gatewayData(t)
	quiet := slog.New(slog.DiscardHandler)
	network := filepath.Join(t.TempDir(), "network.yaml")
	load := func(text string, departments bool) (*gatewayNetwork, error) {
		if err := os.WriteFile(network, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		c := &config.Config{Hospital: "B", Gateway: true, Data: data, Network: network}
		if departments {
			c.Siblings = map[string]config.Sibling{"maternity": {}}
		}
		return loadNetwork(c, quiet)
	}
	key := "key: " + filepath.Join(keys, "B.key") + "\n"

	got, err := load(key, false)
	if err != nil {
		t.Fatal(err)
	}
	// The address is B's in the signed list: it cannot be set to something wider.
	if got.address != "10.42.2.1:8443" || got.departments != "" {
		t.Fatalf("got %q %q", got.address, got.departments)
	}
	if got, err = load(key+"departments_listen: 10.89.45.250:8443\n", true); err != nil || got.departments != "10.89.45.250:8443" {
		t.Fatalf("with departments: %v", err)
	}

	// The test page: on 127.0.0.1, or anywhere only as the demo's opt-in.
	for _, text := range []string{"test_page: 127.0.0.1:8090\n", "test_page: 0.0.0.0:8090\ndemo: true\n"} {
		if got, err = load(key+text, false); err != nil || got.testPage == "" {
			t.Errorf("%q: %v", text, err)
		}
	}

	for name, tt := range map[string]struct {
		text        string
		departments bool
		want        string
	}{
		"another hospital's key":         {"key: " + filepath.Join(keys, "A.key") + "\n", false, "does not give this key"},
		"no key":                         {"departments_listen: 10.0.0.1:8443\n", false, "key"},
		"unknown setting":                {key + "listen: 0.0.0.0:8443\n", false, "listen"},
		"departments, but no address":    {key, true, "departments_listen"},
		"departments on every address":   {key + "departments_listen: 0.0.0.0:8443\n", true, "departments_listen"},
		"departments on no address":      {key + "departments_listen: \":8443\"\n", true, "departments_listen"},
		"departments on the peers' port": {key + "departments_listen: 10.42.2.1:8443\n", true, "departments_listen"},
		"test page on every address":     {key + "test_page: 0.0.0.0:8090\n", false, "test_page"},
		"test page on a network":         {key + "test_page: 10.89.45.250:8090\ndemo: false\n", false, "test_page"},
	} {
		if _, err := load(tt.text, tt.departments); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestNoNetworkFileMeansNoPeers(t *testing.T) {
	quiet := slog.New(slog.DiscardHandler)
	for name, c := range map[string]*config.Config{
		"department node": {Hospital: "A"},
		"file not there":  {Hospital: "A", Gateway: true, Data: t.TempDir(), Network: filepath.Join(t.TempDir(), "none.yaml")},
	} {
		if got, err := loadNetwork(c, quiet); got != nil || err != nil {
			t.Errorf("%s: got %v, %v", name, got, err)
		}
	}
}

// Nebula may bring the address up after the program starts.
func TestPeerPortOpensOnceItsAddressIsFree(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := busy.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		servePeer(ctx, address, newServer(routes(nil), nil), slog.New(slog.DiscardHandler))
	}()
	time.Sleep(100 * time.Millisecond)
	busy.Close()
	ok := false
	for range 40 {
		c := &http.Client{Timeout: time.Second}
		resp, err := c.Get("http://" + address + "/healthz")
		if err == nil {
			resp.Body.Close()
			ok = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	cancel()
	<-done
	if !ok {
		t.Fatal("never opened")
	}
}

func TestPeerCommandRefusesWhatItCannotDo(t *testing.T) {
	for _, args := range [][]string{nil, {"hello"}, {"shout"}, {"hello", "-config", "none.yaml", "-to", "B"}} {
		if err := runPeer(context.Background(), args, io.Discard, io.Discard); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
}
