package agree

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/pem"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/hashicorp/raft"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
	"github.com/Devfest-alger/resilient-hospital/internal/network/peer"
)

// listOf is a signed list where each member has the type given, at the same
// address whatever its type.
func listOf(t *testing.T, version uint64, types map[string]string) *directory.List {
	t.Helper()
	c := directory.Content{Version: version, Founders: []string{"A", "B", "C"}}
	for i, name := range []string{"A", "B", "C", "L"} {
		typ, ok := types[name]
		if !ok {
			continue
		}
		seed := sha256.Sum256([]byte("test seal " + name))
		sealing, err := envelope.KEM().DeriveKeyPair(seed[:])
		if err != nil {
			t.Fatal(err)
		}
		n := byte(i + 1)
		m := directory.Member{Name: name, Type: typ,
			Address:    netip.AddrFrom4([4]byte{10, 42, n, 1}),
			Range:      netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 42, n, 0}), 24),
			SigningKey: key(name).Public().(ed25519.PublicKey),
			SealingKey: sealing.PublicKey().Bytes(),
		}
		if typ == "hospital" {
			m.NebulaCA = string(pem.EncodeToMemory(&pem.Block{Type: "NEBULA CERTIFICATE V2", Bytes: []byte(name)}))
		}
		c.Members = append(c.Members, m)
	}
	raw, err := directory.New(c)
	for _, s := range []string{"A", "B"} {
		if err == nil {
			raw, err = directory.Sign(raw, s, key(s))
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	fp, _ := directory.Fingerprint(raw)
	l, err := directory.Found(raw, fp)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// Done when: a partner never votes and is never counted in agreement. The
// partner laboratory L is in the signed list from the first start. The
// voters are the three hospitals; L cannot run the peer port as itself, and
// a copy of the list that calls L a hospital does not convince A, whose own
// list says what L is.
func TestAPartnerNeverVotes(t *testing.T) {
	n := hospitals(t, quick)
	n.list = listOf(t, 1, map[string]string{"A": "hospital", "B": "hospital", "C": "hospital", "L": "lab"})
	for _, h := range []string{"A", "B", "C"} {
		n.start(h)
	}
	leader := n.ready()
	n.agree("A", "one")

	for h, a := range n.up {
		s, err := a.Status(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(s.Voters, []string{"A", "B", "C"}) {
			t.Errorf("%s counts %v", h, s.Voters)
		}
		c := a.running.Load().GetConfiguration()
		if err := c.Error(); err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(c.Configuration().Servers, func(s raft.Server) bool { return s.ID == "L" }) {
			t.Errorf("%s has L among its servers", h)
		}
	}

	// L, with its own key and the real list, cannot even start a peer port.
	if _, err := peer.New("L", key("L"), n.listed, slog.New(slog.DiscardHandler)); err == nil {
		t.Error("L runs a peer port")
	}
	// L brings a list of its own where it is a hospital. A trusts its own list.
	forged := listOf(t, 2, map[string]string{"A": "hospital", "B": "hospital", "C": "hospital", "L": "hospital"})
	l, err := peer.New("L", key("L"), func() (*directory.List, error) { return forged, nil }, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Hello(t.Context(), leader, n.at[leader]); err == nil {
		t.Error("the leader answered L")
	}
	if _, err := l.Call(t.Context(), leader, n.at[leader], "POST", "/peer/agreement/entries", []byte("from L"), 100); err == nil {
		t.Error("L proposed")
	}
	// Dial may hand back a connection before the other side has refused it:
	// the refusal shows on the first read, at once rather than by waiting.
	if conn, err := l.Dial(t.Context(), leader, n.at[leader], protocol); err == nil {
		defer conn.Close()
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		var timeout net.Error
		if _, err := conn.Read(make([]byte, 1)); err == nil || (errors.As(err, &timeout) && timeout.Timeout()) {
			t.Errorf("L reached Raft: %v", err)
		}
	}
	n.same([]string{"one"}, "A", "B", "C")
}
