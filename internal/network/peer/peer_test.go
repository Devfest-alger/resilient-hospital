package peer

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
)

// Invented keys, made from public labels. Never use them outside tests.
func key(label string) ed25519.PrivateKey {
	s := sha256.Sum256([]byte("test peer " + label))
	return ed25519.NewKeyFromSeed(s[:])
}

func member(t *testing.T, name, kind string, n byte) directory.Member {
	t.Helper()
	seed := sha256.Sum256([]byte("test seal " + name))
	sealing, err := envelope.KEM().DeriveKeyPair(seed[:])
	if err != nil {
		t.Fatal(err)
	}
	m := directory.Member{
		Name: name, Type: kind,
		Address:    netip.AddrFrom4([4]byte{10, 42, n, 1}),
		Range:      netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 42, n, 0}), 24),
		SigningKey: key(name).Public().(ed25519.PublicKey),
		SealingKey: sealing.PublicKey().Bytes(),
	}
	if kind == "hospital" {
		m.NebulaCA = string(pem.EncodeToMemory(&pem.Block{Type: "NEBULA CERTIFICATE V2", Bytes: []byte(name)}))
	}
	return m
}

// list is a signed list of the members named, plus a pharmacy.
func list(t *testing.T, names ...string) *directory.List {
	t.Helper()
	c := directory.Content{Version: 1, Founders: []string{"A", "B", "C"}}
	for i, name := range names {
		c.Members = append(c.Members, member(t, name, "hospital", byte(i+1)))
	}
	c.Members = append(c.Members, member(t, "pharma", "pharmacy", 9))
	raw, err := directory.New(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"A", "B"} {
		if raw, err = directory.Sign(raw, s, key(s)); err != nil {
			t.Fatal(err)
		}
	}
	fp, err := directory.Fingerprint(raw)
	if err != nil {
		t.Fatal(err)
	}
	l, err := directory.Found(raw, fp)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// book is what a node reads before every decision. Tests change it.
type book struct {
	mu   sync.Mutex
	list *directory.List
	err  error
}

func (b *book) read() (*directory.List, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.list, b.err
}

func (b *book) set(l *directory.List, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.list, b.err = l, err
}

type logs struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func node(t *testing.T, name string, b *book, log io.Writer) *Peer {
	t.Helper()
	p, err := New(name, key(name), b.read, slog.New(slog.NewTextHandler(log, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// serve runs p's peer port on this machine and returns its address.
func serve(t *testing.T, p *Peer) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := p.Server()
	go srv.ServeTLS(ln, "", "")
	t.Cleanup(func() { srv.Close() })
	return ln.Addr().String()
}

// call is a hand-made client, to try what an honest node never would.
func call(t *testing.T, address string, signer ed25519.PrivateKey, announce string, maxVersion uint16) (int, error) {
	t.Helper()
	cfg := &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12, MaxVersion: maxVersion}
	if signer != nil {
		cert, err := certificate("anyone", signer)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Certificates = []tls.Certificate{cert}
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: cfg}}
	defer client.CloseIdleConnections()
	req, err := http.NewRequest("GET", "https://"+address+"/peer/hello", nil)
	if err != nil {
		t.Fatal(err)
	}
	if announce != "" {
		req.Header.Set(announced, announce)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

func TestACallsBAndGetsItsName(t *testing.T) {
	b := &book{list: list(t, "A", "B", "C")}
	address := serve(t, node(t, "B", b, io.Discard))
	got, err := node(t, "A", b, io.Discard).Hello(context.Background(), "B", address)
	if err != nil {
		t.Fatal(err)
	}
	if got != (Greeting{Name: "B", Version: Version}) {
		t.Fatalf("got %+v", got)
	}
}

func TestAKeyOutsideTheListIsRefusedAndLogged(t *testing.T) {
	for name, signer := range map[string]ed25519.PrivateKey{
		"unknown key":                       key("stranger"),
		"a listed pharmacy, not a hospital": key("pharma"),
		"no certificate":                    nil,
	} {
		var log logs
		address := serve(t, node(t, "B", &book{list: list(t, "A", "B", "C")}, &log))
		if status, err := call(t, address, signer, "A", 0); err == nil {
			t.Errorf("%s: answered %d", name, status)
		}
		if signer != nil && !strings.Contains(log.String(), "refused") {
			t.Errorf("%s: not logged: %q", name, log.String())
		}
	}
}

func TestACallerAnnouncingAnotherNameIsRefused(t *testing.T) {
	var log logs
	address := serve(t, node(t, "B", &book{list: list(t, "A", "B", "C")}, &log))
	status, err := call(t, address, key("A"), "C", 0)
	if err != nil || status != http.StatusForbidden {
		t.Fatalf("got %d, %v", status, err)
	}
	if !strings.Contains(log.String(), "claims=C") || !strings.Contains(log.String(), "caller=A") {
		t.Fatalf("not logged: %q", log.String())
	}
	if status, err := call(t, address, key("A"), "A", 0); err != nil || status != http.StatusOK {
		t.Fatalf("its own name: %d, %v", status, err)
	}
}

func TestAnImpostorServerIsRefused(t *testing.T) {
	b := &book{list: list(t, "A", "B", "C")}
	address := serve(t, node(t, "C", b, io.Discard)) // C answers where B should
	if got, err := node(t, "A", b, io.Discard).Hello(context.Background(), "B", address); err == nil {
		t.Fatalf("got %+v", got)
	}
}

func TestRemovingAHospitalFromTheListCutsItOff(t *testing.T) {
	b := &book{list: list(t, "A", "B", "C", "D")}
	address := serve(t, node(t, "B", b, io.Discard))
	d := node(t, "D", b, io.Discard)
	if _, err := d.Hello(context.Background(), "B", address); err != nil {
		t.Fatalf("while listed: %v", err)
	}
	b.set(list(t, "A", "B", "C"), nil)
	if status, err := call(t, address, key("D"), "D", 0); err == nil {
		t.Fatalf("answered %d", status)
	}
}

func TestAnUnreadableListRefusesEveryone(t *testing.T) {
	b := &book{list: list(t, "A", "B", "C")}
	address := serve(t, node(t, "B", b, io.Discard))
	a := node(t, "A", b, io.Discard)
	b.set(nil, errors.New("disk error"))
	if _, err := a.Hello(context.Background(), "B", address); err == nil {
		t.Fatal("accepted without a list")
	}
	if status, err := call(t, address, key("A"), "A", 0); err == nil {
		t.Fatalf("answered %d", status)
	}
}

func TestOldTLSAndPlainHTTPAreRefused(t *testing.T) {
	address := serve(t, node(t, "B", &book{list: list(t, "A", "B", "C")}, io.Discard))
	if status, err := call(t, address, key("A"), "A", tls.VersionTLS12); err == nil {
		t.Errorf("TLS 1.2 answered %d", status)
	}
	resp, err := http.Get("http://" + address + "/peer/hello")
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Error("plain HTTP was served")
		}
	}
}

func TestAKeyThatIsNotOursInTheListIsRefusedAtStart(t *testing.T) {
	b := &book{list: list(t, "A", "B", "C")}
	if _, err := New("A", key("B"), b.read, slog.New(slog.DiscardHandler)); err == nil {
		t.Fatal("started with another hospital's key")
	}
}

// A long connection, as Raft uses, ends when the hospital leaves the list.
func TestALongConnectionIsCutOff(t *testing.T) {
	b := &book{list: list(t, "A", "B", "C", "D")}
	server := node(t, "B", b, io.Discard)
	server.HandleProtocol("test/1", func(conn net.Conn, caller string) {
		if caller == "D" {
			io.Copy(conn, conn)
		}
	})
	heard := make(chan int, 9)
	server.HandleProtocol("read/1", func(conn net.Conn, _ string) {
		for {
			n, err := conn.Read(make([]byte, 9))
			if err != nil {
				heard <- -1
				return
			}
			heard <- n
		}
	})
	address := serve(t, server)
	if _, err := node(t, "D", b, io.Discard).Dial(t.Context(), "C", address, "test/1"); err == nil {
		t.Error("B answered as C")
	}
	if _, err := node(t, "D", b, io.Discard).Dial(t.Context(), "B", address, "other/1"); err == nil {
		t.Error("an unknown protocol was accepted")
	}
	// D keeps its own old list, and would go on.
	conn, err := node(t, "D", &book{list: b.list}, io.Discard).Dial(t.Context(), "B", address, "test/1")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// One that the server only reads.
	speak, err := node(t, "D", &book{list: b.list}, io.Discard).Dial(t.Context(), "B", address, "read/1")
	if err != nil {
		t.Fatal(err)
	}
	defer speak.Close()
	speak.Write([]byte("x"))
	if n := <-heard; n != 1 {
		t.Fatalf("while listed, heard %d", n)
	}
	echo := func() error {
		conn.SetDeadline(time.Now().Add(3 * time.Second))
		if _, err := conn.Write([]byte("x")); err != nil {
			return err
		}
		_, err := io.ReadFull(conn, make([]byte, 1))
		return err
	}
	if err := echo(); err != nil {
		t.Fatalf("while listed: %v", err)
	}
	b.set(list(t, "A", "B", "C"), nil)
	time.Sleep(1100 * time.Millisecond)
	if err := echo(); err == nil {
		t.Fatal("still connected after leaving the list")
	}
	speak.Write([]byte("x"))
	if n := <-heard; n != -1 {
		t.Fatalf("after leaving the list, heard %d", n)
	}
}
