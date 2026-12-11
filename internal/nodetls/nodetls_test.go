package nodetls

import (
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"
	"time"
)

type identity struct {
	cert tls.Certificate
	fp   string
}

func newIdentity(t *testing.T, name string) identity {
	t.Helper()
	dir := t.TempDir()
	fp, created, err := Generate(dir, name)
	if err != nil || !created {
		t.Fatalf("Generate = %v, %v", created, err)
	}
	cert, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return identity{cert, fp}
}

func TestGenerate(t *testing.T) {
	dir := t.TempDir()
	fp, created, err := Generate(dir, "maternity")
	if err != nil || !created {
		t.Fatalf("Generate = %v, %v", created, err)
	}
	if !regexp.MustCompile(`^sha256:[0-9a-f]{64}$`).MatchString(fp) {
		t.Fatalf("fingerprint %q", fp)
	}
	again, created, err := Generate(dir, "maternity")
	if err != nil || created || again != fp {
		t.Fatalf("second Generate = %q, %v, %v; want the same key kept", again, created, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dir, KeyFile))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("key mode = %v, want 0600", info.Mode().Perm())
		}
	}
}

func TestGenerateRefusesHalfPair(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := Generate(dir, "maternity"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, CertFile)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Generate(dir, "maternity"); err == nil {
		t.Fatal("made a new key next to an existing one")
	}
}

// serve starts a TLS server that accepts the given clients and answers with
// the caller's sibling name.
func serve(t *testing.T, server identity, clients map[string]string) string {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, ok := PeerName(r.TLS, clients)
		if !ok {
			http.Error(w, "unknown", http.StatusForbidden)
			return
		}
		io.WriteString(w, name)
	}))
	srv.TLS = ServerConfig(server.cert, clients)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv.URL
}

func get(client identity, want, url string) (string, error) {
	c := &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{TLSClientConfig: ClientConfig(client.cert, want)},
	}
	resp, err := c.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return string(body), err
}

func TestPinnedPeersConnect(t *testing.T) {
	gateway, maternity := newIdentity(t, "gateway"), newIdentity(t, "maternity")
	url := serve(t, gateway, map[string]string{maternity.fp: "maternity"})
	name, err := get(maternity, gateway.fp, url)
	if err != nil || name != "maternity" {
		t.Fatalf("got %q, %v; want the server to know the client as maternity", name, err)
	}
}

// Attack: a machine with a key nobody pinned tries to read the feed.
func TestUnknownClientRefused(t *testing.T) {
	gateway, maternity, stranger := newIdentity(t, "gateway"), newIdentity(t, "maternity"), newIdentity(t, "maternity")
	url := serve(t, gateway, map[string]string{maternity.fp: "maternity"})
	if body, err := get(stranger, gateway.fp, url); err == nil {
		t.Fatalf("an unknown key was served: %q", body)
	}
}

// Attack: a machine pretends to be the gateway with its own key.
func TestUnknownServerRefused(t *testing.T) {
	gateway, maternity, impostor := newIdentity(t, "gateway"), newIdentity(t, "maternity"), newIdentity(t, "gateway")
	url := serve(t, impostor, map[string]string{maternity.fp: "maternity"})
	if body, err := get(maternity, gateway.fp, url); err == nil {
		t.Fatalf("talked to an impostor: %q", body)
	}
}

// Attack: a client without any certificate.
func TestClientWithoutCertificateRefused(t *testing.T) {
	gateway, maternity := newIdentity(t, "gateway"), newIdentity(t, "maternity")
	url := serve(t, gateway, map[string]string{maternity.fp: "maternity"})
	config := ClientConfig(maternity.cert, gateway.fp)
	config.Certificates = nil
	c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: config}}
	if resp, err := c.Get(url); err == nil {
		resp.Body.Close()
		t.Fatal("served a client with no certificate")
	}
}

// Attack: plain HTTP to the node port.
func TestPlainHTTPRefused(t *testing.T) {
	gateway, maternity := newIdentity(t, "gateway"), newIdentity(t, "maternity")
	url := serve(t, gateway, map[string]string{maternity.fp: "maternity"})
	c := &http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get("http" + url[len("https"):])
	if err != nil {
		return // refused outright
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Fatal("plain HTTP was served")
	}
}

func TestPeerNameDeniesByDefault(t *testing.T) {
	if _, ok := PeerName(nil, map[string]string{}); ok {
		t.Fatal("a request without TLS got a name")
	}
	if _, ok := PeerName(&tls.ConnectionState{}, map[string]string{}); ok {
		t.Fatal("a request without a certificate got a name")
	}
}
