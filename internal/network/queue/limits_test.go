package queue

import (
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// zeros is a body that never ends, and counts what the other side took.
type zeros struct {
	left int64
	read atomic.Int64
}

func (z *zeros) Read(p []byte) (int, error) {
	if z.left <= 0 {
		return 0, io.EOF
	}
	n := int(min(int64(len(p)), z.left))
	clear(p[:n])
	z.left -= int64(n)
	z.read.Add(int64(n))
	return n, nil
}

// clientFor is a hospital's TLS client, written by hand: the key is the
// identity, as on the real peer port.
func clientFor(t *testing.T, name string) *http.Client {
	t.Helper()
	k := key(name)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Unix(0, 0), NotAfter: time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, k.Public(), k)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{
		InsecureSkipVerify: true, MinVersion: tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: k}}}}}
}

// Done when: a very large message does not stop the program. 256 MB are
// offered where 64 KB are allowed. The receiver stops reading at the limit,
// refuses, and goes on receiving.
func TestAVeryLargeMessageDoesNotStopTheProgram(t *testing.T) {
	w := newWorld(t, "A", "B", "C")
	b, c := w.get("B"), w.get("C")
	b.up()
	c.run()

	const offered = 256 << 20
	body := &zeros{left: offered}
	req, err := http.NewRequest("POST", "https://"+w.addrOf("B")+Path, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Hospital-Name", "C")
	client := clientFor(t, "C")
	if resp, err := client.Do(req); err == nil {
		resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("B answered %d to 256 MB, want 413", resp.StatusCode)
		}
	}
	client.CloseIdleConnections()
	t.Logf("B took %d KB of the %d MB offered", body.read.Load()>>10, offered>>20)
	if took := body.read.Load(); took > 8<<20 {
		t.Fatalf("B took %d MB of the 256 MB offered: it must stop reading at its limit", took>>20)
	}
	if got := b.received("C"); len(got) != 0 {
		t.Fatalf("B stored %d messages from the huge call", len(got))
	}

	id := c.send("invented text after the large one", "B")
	eventually(t, "B still receives", func() bool { return c.outgoing(id).State == Delivered })
	if got := b.received("C"); len(got) != 1 || string(got[0].Body) != "invented text after the large one" {
		t.Fatalf("B received %+v", got)
	}
}

// Done when: a script inside a received note does not run. The note is kept
// as the text it is, and every place that shows it shows it quoted.
func TestAScriptInAReceivedNoteStaysText(t *testing.T) {
	w := newWorld(t, "A", "B", "C")
	b, c := w.get("B"), w.get("C")
	b.up()
	c.run()

	const note = `<script>alert(document.cookie)</script><img src=x onerror=alert(1)>`
	id := c.send(note, "B")
	eventually(t, "the note arrived", func() bool { return c.outgoing(id).State == Delivered })

	got := b.received("C")
	if len(got) != 1 || string(got[0].Body) != note {
		t.Fatalf("B stored %+v: the text must be kept exactly as sent", got)
	}
	if shown := Printable(got[0].Body); shown != `"`+note+`"` || !strings.HasPrefix(shown, `"`) {
		t.Fatalf("shown as %s", shown)
	}
	if shown := Printable([]byte("line\x1b[2J")); strings.ContainsRune(shown, 0x1b) {
		t.Fatalf("an escape code reaches the terminal: %q", shown)
	}
}

// A hospital over its hourly limit is told to wait. The message is not lost:
// it stays waiting and goes through when the hour allows it.
func TestAMessageRefusedForTheLimitIsNotLost(t *testing.T) {
	w := newWorld(t, "A", "B", "C")
	a, b := w.get("A"), w.get("B")
	b.p.LimitRequests(1)
	b.up()
	a.run()

	first := a.send("invented first", "B")
	eventually(t, "the first message arrived", func() bool { return a.outgoing(first).State == Delivered })
	second := a.send("invented second", "B")
	eventually(t, "the second was refused and is waiting", func() bool {
		m := a.outgoing(second)
		return m.State == Waiting && m.Attempts >= 2 && strings.Contains(m.Error, "429")
	})
	time.Sleep(100 * time.Millisecond)
	if m := a.outgoing(second); m.State != Waiting {
		t.Fatalf("a message refused for the limit is %s, want waiting", m.State)
	}
	if got := b.received("A"); len(got) != 1 {
		t.Fatalf("B received %d messages, want only the first", len(got))
	}
}
