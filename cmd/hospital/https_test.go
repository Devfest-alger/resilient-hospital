package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHTTPSInitAndServe(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pki")
	var out bytes.Buffer
	if err := runHTTPS([]string{"init", "-hospital", "B", "-names", "node-b.local,127.0.0.1", "-dir", dir}, &out, &out); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(filepath.Join(dir, "server-key.pem")); st.Mode().Perm() != 0o600 {
		t.Errorf("key mode %v", st.Mode())
	}
	if err := runHTTPS([]string{"init", "-hospital", "B", "-names", "x", "-dir", dir}, &out, &out); err == nil {
		t.Error("overwrote existing keys")
	}
	if err := runHTTPS([]string{"init"}, &out, &out); err == nil {
		t.Error("missing flags accepted")
	}
}

func TestPlainListenOffLoopbackIsRefused(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "n.yaml")
	os.WriteFile(cfg, []byte("hospital: B\ndepartments: [admission]\ngateway: true\nlisten: \":0\"\ndata: "+t.TempDir()+"\nnetwork: ./n.yaml\n"), 0o600)
	var out bytes.Buffer
	if err := run(t.Context(), []string{"-config", cfg}, io.Discard, &out); err == nil {
		t.Fatal("plain HTTP on every interface was allowed")
	}
}

func TestIsLoopback(t *testing.T) {
	for addr, want := range map[string]bool{"127.0.0.1:8080": true, "[::1]:8080": true, "localhost:80": true, ":8080": false, "0.0.0.0:80": false, "10.0.0.5:80": false, "bad": false} {
		if isLoopback(addr) != want {
			t.Errorf("%s", addr)
		}
	}
}

func TestServesHTTPSAndRedirectsPlainHTTP(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pki")
	var out bytes.Buffer
	if err := runHTTPS([]string{"init", "-hospital", "B", "-names", "127.0.0.1", "-dir", dir}, &out, &out); err != nil {
		t.Fatal(err)
	}
	// Free ports for the two listeners.
	httpsAddr, plainAddr := freeAddr(t), freeAddr(t)
	cfg := filepath.Join(t.TempDir(), "n.yaml")
	body := "hospital: B\ndepartments: [admission]\ngateway: true\nlisten: \"" + httpsAddr + "\"\nredirect_listen: \"" + plainAddr +
		"\"\ndata: " + t.TempDir() + "\nnetwork: ./n.yaml\ntls:\n  cert: " + filepath.Join(dir, "server.pem") + "\n  key: " + filepath.Join(dir, "server-key.pem") + "\n"
	os.WriteFile(cfg, []byte(body), 0o600)

	ctx := t.Context()
	done := make(chan error, 1)
	go func() { done <- run(ctx, []string{"-config", cfg}, io.Discard, &out) }()
	// The node closes its database before the temp folders are removed.
	t.Cleanup(func() {
		if err := <-done; err != nil {
			t.Error(err)
		}
	})

	ca, _ := os.ReadFile(filepath.Join(dir, "ca.pem"))
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(ca)
	c := &http.Client{
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       2 * time.Second,
	}
	var resp *http.Response
	var err error
	for range 50 {
		if resp, err = c.Get("https://" + httpsAddr + "/healthz"); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Strict-Transport-Security") == "" {
		t.Fatalf("%d %v", resp.StatusCode, resp.Header)
	}
	plain, err := c.Get("http://" + plainAddr + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	plain.Body.Close()
	if plain.StatusCode != http.StatusPermanentRedirect {
		t.Fatalf("plain HTTP answered %d", plain.StatusCode)
	}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// Done when: two nodes with different keys are both trusted through one
// ca.pem, and the authority's key is on no node.
func TestTwoNodesTrustedThroughOneAuthority(t *testing.T) {
	root := t.TempDir()
	caDir, a, b := filepath.Join(root, "ca"), filepath.Join(root, "node-a"), filepath.Join(root, "node-b")
	var out bytes.Buffer
	if err := runHTTPS([]string{"ca", "-hospital", "A", "-dir", caDir}, &out, &out); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(filepath.Join(caDir, "ca-key.pem")); st == nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("authority key %v", st)
	}
	for dir, names := range map[string]string{a: "a-maternity,127.0.0.1", b: "a-surgery,127.0.0.1"} {
		if err := runHTTPS([]string{"issue", "-ca", caDir, "-names", names, "-dir", dir}, &out, &out); err != nil {
			t.Fatal(err)
		}
		entries, _ := os.ReadDir(dir)
		var files []string
		for _, e := range entries {
			files = append(files, e.Name())
		}
		if len(files) != 2 || files[0] != "server-key.pem" || files[1] != "server.pem" {
			t.Fatalf("node folder holds %v", files)
		}
		if st, _ := os.Stat(filepath.Join(dir, "server-key.pem")); st.Mode().Perm() != 0o600 {
			t.Errorf("node key mode %v", st.Mode())
		}
	}
	keyA, _ := os.ReadFile(filepath.Join(a, "server-key.pem"))
	keyB, _ := os.ReadFile(filepath.Join(b, "server-key.pem"))
	if bytes.Equal(keyA, keyB) {
		t.Fatal("both nodes have the same key")
	}
	ca, _ := os.ReadFile(filepath.Join(caDir, "ca.pem"))
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(ca)
	other := filepath.Join(root, "other")
	runHTTPS([]string{"ca", "-hospital", "B", "-dir", other}, &out, &out)
	otherCA, _ := os.ReadFile(filepath.Join(other, "ca.pem"))
	strangers := x509.NewCertPool()
	strangers.AppendCertsFromPEM(otherCA)
	for _, dir := range []string{a, b} {
		cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "server.pem"), filepath.Join(dir, "server-key.pem"))
		if err != nil {
			t.Fatal(err)
		}
		if got := handshake(t, cert, roots); got != nil {
			t.Errorf("%s not trusted through ca.pem: %v", dir, got)
		}
		if got := handshake(t, cert, strangers); got == nil {
			t.Errorf("%s trusted through another hospital's authority", dir)
		}
	}
	// Issuing never overwrites, and needs a real authority.
	if err := runHTTPS([]string{"issue", "-ca", caDir, "-names", "x", "-dir", a}, &out, &out); err == nil {
		t.Error("overwrote a node's key")
	}
	if err := runHTTPS([]string{"issue", "-ca", a, "-names", "x", "-dir", filepath.Join(root, "c")}, &out, &out); err == nil {
		t.Error("issued from a node certificate")
	}
	if err := runHTTPS([]string{"ca", "-hospital", "A", "-dir", caDir}, &out, &out); err == nil {
		t.Error("replaced the authority")
	}
	for _, args := range [][]string{{"issue"}, {"issue", "-ca", caDir, "-dir", filepath.Join(root, "d")}, {"ca", "-dir", filepath.Join(root, "e")}} {
		if err := runHTTPS(args, &out, &out); err == nil {
			t.Errorf("missing flags accepted: %v", args)
		}
	}
}

// handshake connects a client trusting roots to a server with cert.
func handshake(t *testing.T, cert tls.Certificate, roots *x509.CertPool) error {
	t.Helper()
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			c.(*tls.Conn).Handshake()
			c.Close()
		}
	}()
	c, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{RootCAs: roots, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12})
	if err == nil {
		c.Close()
	}
	return err
}
