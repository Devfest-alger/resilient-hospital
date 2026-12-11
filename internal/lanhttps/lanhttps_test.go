package lanhttps

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var now = time.Now()

func mustCA(t *testing.T, name string) Pair {
	t.Helper()
	ca, err := NewCA(name, now)
	if err != nil {
		t.Fatal(err)
	}
	return ca
}

func pool(t *testing.T, ca Pair) *x509.CertPool {
	t.Helper()
	p := x509.NewCertPool()
	if !p.AppendCertsFromPEM(ca.CertPEM) {
		t.Fatal("bad CA")
	}
	return p
}

// startTLS serves handler over HTTPS with a certificate from ca.
func startTLS(t *testing.T, ca Pair, h http.Handler) string {
	t.Helper()
	srvPair, err := IssueServer(ca, []string{"node-b.local", "127.0.0.1"}, now)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cert, key := filepath.Join(dir, "c.pem"), filepath.Join(dir, "k.pem")
	os.WriteFile(cert, srvPair.CertPEM, 0o600)
	os.WriteFile(key, srvPair.KeyPEM, 0o600)
	cfg, err := TLSConfig(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: time.Second}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return ln.Addr().String()
}

func client(roots *x509.CertPool) *http.Client {
	return &http.Client{
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       3 * time.Second,
	}
}

var ok = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok") })

func TestPreparedPCSeesNoWarning(t *testing.T) {
	ca := mustCA(t, "B")
	addr := startTLS(t, ca, Secure(ok))
	resp, err := client(pool(t, ca)).Get("https://" + addr + "/")
	if err != nil {
		t.Fatalf("a PC that trusts the hospital authority got an error: %v", err)
	}
	resp.Body.Close()
	if resp.TLS.Version < tls.VersionTLS12 {
		t.Error("old TLS version")
	}
}

func TestOtherAuthorityIsNotTrusted(t *testing.T) {
	addr := startTLS(t, mustCA(t, "B"), ok)
	if _, err := client(pool(t, mustCA(t, "C"))).Get("https://" + addr + "/"); err == nil {
		t.Fatal("a certificate from another authority was accepted")
	}
	if _, err := client(x509.NewCertPool()).Get("https://" + addr + "/"); err == nil {
		t.Fatal("an unprepared PC accepted the certificate")
	}
}

func TestCertificateNamesAndLimits(t *testing.T) {
	ca := mustCA(t, "B")
	srv, err := IssueServer(ca, []string{"node-b.local", "10.0.0.5"}, now)
	if err != nil {
		t.Fatal(err)
	}
	c, err := tls.X509KeyPair(srv.CertPEM, srv.KeyPEM)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(c.Certificate[0])
	if leaf.IsCA || len(leaf.DNSNames) != 1 || len(leaf.IPAddresses) != 1 {
		t.Fatalf("leaf: ca=%v dns=%v ip=%v", leaf.IsCA, leaf.DNSNames, leaf.IPAddresses)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool(t, ca), DNSName: "other.local"}); err == nil {
		t.Error("certificate accepted for a name it was not issued for")
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool(t, ca), CurrentTime: now.Add(2 * serverLifetime), DNSName: "node-b.local"}); err == nil {
		t.Error("expired certificate accepted")
	}
	// The authority can sign servers only: it cannot make another authority.
	caCert, _, _ := parseCA(ca)
	if !caCert.MaxPathLenZero || caCert.KeyUsage&x509.KeyUsageCertSign == 0 {
		t.Error("authority is not limited to signing servers")
	}
	if _, err := IssueServer(ca, nil, now); err == nil {
		t.Error("certificate without a name")
	}
	if _, err := IssueServer(srv, []string{"x"}, now); err == nil {
		t.Error("a server certificate was used as an authority")
	}
}

func TestPlainHTTPRedirectsOrIsRefused(t *testing.T) {
	h := Redirect("8443")
	get := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "http://node-b.local:8080/patients?id=1", nil)
	h.ServeHTTP(get, req)
	if get.Code != http.StatusPermanentRedirect || get.Header().Get("Location") != "https://node-b.local:8443/patients?id=1" {
		t.Fatalf("%d %q", get.Code, get.Header().Get("Location"))
	}
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(m, "http://node-b.local/login", strings.NewReader("password=x")))
		if rec.Code != http.StatusForbidden || rec.Header().Get("Location") != "" {
			t.Errorf("%s over plain HTTP: %d", m, rec.Code)
		}
	}
	// A crafted Host header must not send the browser elsewhere.
	rec := httptest.NewRecorder()
	bad := httptest.NewRequest("GET", "/", nil)
	bad.Host = "evil.example/@x"
	h.ServeHTTP(rec, bad)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("odd Host header: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	v6 := httptest.NewRecorder()
	r6 := httptest.NewRequest("GET", "/", nil)
	r6.Host = "[::1]:8080"
	Redirect("").ServeHTTP(v6, r6)
	if v6.Header().Get("Location") != "https://[::1]/" {
		t.Errorf("IPv6: %q", v6.Header().Get("Location"))
	}
}

func TestSessionCookie(t *testing.T) {
	c, err := SessionCookie("sid", "abc", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.MaxAge != 3600 {
		t.Fatalf("%+v", c)
	}
	if _, err := SessionCookie("", "x", time.Hour); err == nil {
		t.Error("cookie without a name")
	}
	if _, err := SessionCookie("sid", "x", 0); err == nil {
		t.Error("cookie that never expires")
	}
}

func TestSecureHeaders(t *testing.T) {
	rec := httptest.NewRecorder()
	Secure(ok).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	for _, h := range []string{"Strict-Transport-Security", "X-Content-Type-Options", "X-Frame-Options", "Permissions-Policy", "Content-Security-Policy", "Cache-Control"} {
		if rec.Header().Get(h) == "" {
			t.Errorf("missing %s", h)
		}
	}
	if !strings.Contains(rec.Header().Get("Permissions-Policy"), "camera=(self)") {
		t.Error("the camera is not allowed for the site")
	}
}

// sniffer is a TCP relay that keeps every byte, as someone tapping the ward
// network would.
type sniffer struct {
	ln   net.Listener
	mu   sync.Mutex
	seen bytes.Buffer
}

func newSniffer(t *testing.T, target string) *sniffer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &sniffer{ln: ln}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.relay(c, target)
		}
	}()
	return s
}

func (s *sniffer) relay(c net.Conn, target string) {
	up, err := net.Dial("tcp", target)
	if err != nil {
		c.Close()
		return
	}
	copyTap := func(dst, src net.Conn) {
		buf := make([]byte, 4096)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				s.mu.Lock()
				s.seen.Write(buf[:n])
				s.mu.Unlock()
				dst.Write(buf[:n])
			}
			if err != nil {
				dst.Close()
				return
			}
		}
	}
	go copyTap(up, c)
	copyTap(c, up)
}

func (s *sniffer) contains(sub string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return bytes.Contains(s.seen.Bytes(), []byte(sub))
}

const secret = "correct-horse-battery-staple-INVENTED"

func TestCaptureShowsNoReadablePassword(t *testing.T) {
	ca := mustCA(t, "B")
	addr := startTLS(t, ca, Secure(ok))
	tap := newSniffer(t, addr)

	c := client(pool(t, ca))
	// The certificate is for 127.0.0.1, which is also the tap's address.
	resp, err := c.Post("https://"+tap.ln.Addr().String()+"/login", "application/x-www-form-urlencoded", strings.NewReader("user=staff-017&password="+secret))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if tap.contains(secret) || tap.contains("staff-017") {
		t.Fatal("the password crossed the network readable")
	}
}

// The control: the same tap does see a password sent over plain HTTP. Without
// it, the test above could pass just because the tap is broken.
func TestControlTapSeesPlainHTTP(t *testing.T) {
	plain := httptest.NewServer(ok)
	defer plain.Close()
	tap := newSniffer(t, strings.TrimPrefix(plain.URL, "http://"))
	resp, err := http.Post("http://"+tap.ln.Addr().String()+"/login", "application/x-www-form-urlencoded", strings.NewReader("password="+secret))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if !tap.contains(secret) {
		t.Fatal("the tap does not work, so the capture test proves nothing")
	}
}

func TestWriteFileNeverOverwritesAndKeysArePrivate(t *testing.T) {
	p := filepath.Join(t.TempDir(), "k.pem")
	if err := WriteFile(p, []byte("x"), true); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(p, []byte("y"), true); err == nil {
		t.Fatal("overwrote an existing key")
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("key mode %v", st.Mode())
	}
}

// An authority whose key does not match its certificate, or that has
// expired, issues nothing.
func TestIssueNeedsAMatchingLiveAuthority(t *testing.T) {
	now := time.Now()
	a, err := NewCA("A", now)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewCA("B", now)
	if _, err := IssueServer(Pair{CertPEM: a.CertPEM, KeyPEM: b.KeyPEM}, []string{"x"}, now); err == nil {
		t.Error("issued with another authority's key")
	}
	if _, err := IssueServer(a, []string{"x"}, now.Add(6*365*24*time.Hour)); err == nil {
		t.Error("issued from an expired authority")
	}
	if _, err := IssueServer(a, []string{"x"}, now); err != nil {
		t.Errorf("a good authority: %v", err)
	}
	// Late in the authority's life, a node certificate ends with it.
	late, err := IssueServer(a, []string{"x"}, now.Add(4*365*24*time.Hour+300*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	cb, _ := pem.Decode(late.CertPEM)
	ab, _ := pem.Decode(a.CertPEM)
	leaf, _ := x509.ParseCertificate(cb.Bytes)
	auth, _ := x509.ParseCertificate(ab.Bytes)
	if leaf.NotAfter.After(auth.NotAfter) {
		t.Errorf("node certificate ends %v, after its authority %v", leaf.NotAfter, auth.NotAfter)
	}
}
