package agree

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/pem"
	"net/netip"
	"testing"

	"github.com/hashicorp/raft"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
)

// nextList is the trusted list's content at version v, with the majority
// rule and the extra hospitals, signed by signers.
func nextList(t *testing.T, base directory.Content, v uint64, extra []string, signers ...string) []byte {
	t.Helper()
	c := base
	c.Version, c.Rule = v, directory.Majority
	c.Members = append([]directory.Member(nil), base.Members...)
	for _, name := range extra {
		seed := sha256.Sum256([]byte("test seal " + name))
		sealing, err := envelope.KEM().DeriveKeyPair(seed[:])
		if err != nil {
			t.Fatal(err)
		}
		n := byte(len(c.Members) + 1)
		c.Members = append(c.Members, directory.Member{
			Name: name, Type: "hospital",
			Address:    netip.AddrFrom4([4]byte{10, 42, n, 1}),
			Range:      netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 42, n, 0}), 24),
			SigningKey: key(name).Public().(ed25519.PublicKey),
			SealingKey: sealing.PublicKey().Bytes(),
			NebulaCA:   string(pem.EncodeToMemory(&pem.Block{Type: "NEBULA CERTIFICATE V2", Bytes: []byte(name)})),
		})
	}
	raw, err := directory.New(c)
	for _, s := range signers {
		if err == nil {
			raw, err = directory.Sign(raw, s, key(s))
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func (n *net3) agreedList(h string) []byte {
	n.t.Helper()
	l, err := n.up[h].AgreedList(n.t.Context())
	if err != nil {
		n.t.Fatal(err)
	}
	return l
}

// #179: a new list, proposed once, is held by A, B and C at the same
// position. A list with 1 of 3 signatures is rejected by every hospital,
// with the same reason. The same list twice changes nothing.
func TestAListIsAgreedLikeAnyEntry(t *testing.T) {
	n := hospitals(t, quick, "A", "B", "C")
	base := n.list.Content()

	v2 := nextList(t, base, 2, nil, "A", "B") // two founders: the trusted list's rule
	at := n.agree("B", string(append([]byte(rules.ListPrefix), v2...)))
	for _, h := range []string{"A", "B", "C"} {
		n.until(h+" holds version 2", func() bool { return bytes.Equal(n.agreedList(h), v2) })
		if d, err := n.up[h].Decision(t.Context(), at); err != nil || d.Answer != rules.Accepted {
			t.Fatalf("%s: position %d: %+v %v", h, at, d, err)
		}
	}
	if again := n.agree("C", string(append([]byte(rules.ListPrefix), v2...))); again != at {
		t.Fatalf("the same list twice: positions %d and %d", at, again)
	}

	// Now under the majority rule: D needs 2 of A, B and C.
	v2l, err := directory.Load(v2)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		raw    []byte
		answer string
		reason string
	}{
		{nextList(t, v2l.Content(), 3, []string{"D"}, "A"), rules.Rejected, rules.BadSignature},
		{nextList(t, v2l.Content(), 3, []string{"D"}, "A", "D"), rules.Rejected, rules.BadSignature},
		{nextList(t, base, 2, nil, "A", "C"), rules.Rejected, rules.Outdated}, // other bytes, old version
		{[]byte("not a list"), rules.Rejected, rules.Malformed},
		{nextList(t, v2l.Content(), 3, []string{"D"}, "A", "C"), rules.Accepted, ""},
	}
	for i, c := range cases {
		p := n.agree("A", string(append([]byte(rules.ListPrefix), c.raw...)))
		for _, h := range []string{"A", "B", "C"} {
			n.until(h+" decided", func() bool { _, err := n.up[h].Decision(t.Context(), p); return err == nil })
			d, _ := n.up[h].Decision(t.Context(), p)
			if d.Answer != c.answer || d.Reason != c.reason {
				t.Errorf("case %d at %s: %+v, want %s %s", i+1, h, d, c.answer, c.reason)
			}
		}
	}
	for _, h := range []string{"A", "B", "C"} {
		l, err := directory.Load(n.agreedList(h))
		if err != nil || l.Version() != 3 {
			t.Fatalf("%s: %v %v", h, l, err)
		}
		if _, ok := l.Member("D"); !ok {
			t.Fatalf("%s: D is not in the agreed list", h)
		}
	}
	for _, h := range []string{"B", "C"} {
		n.until(h+" has every answer", func() bool { return n.answers(h) == n.answers("A") })
	}
	t.Logf("A, B and C: %s", n.answers("A"))

	// C loses its disk and receives the entries again as a snapshot: it
	// decides them again, from the list it trusts, and reaches the same
	// answers and the same agreed list.
	n.stop("C")
	n.loseDisk("C")
	for _, h := range []string{"A", "B"} {
		if err := n.up[h].running.Load().Snapshot().Error(); err != nil {
			t.Fatal(err)
		}
	}
	n.start("C")
	n.until("C has every answer again", func() bool { return n.answers("C") == n.answers("A") })
	if !bytes.Equal(n.agreedList("C"), n.agreedList("A")) {
		t.Fatal("C holds another agreed list")
	}
}

// C keeps its disk but misses lists while off; it catches up from a
// snapshot, deciding everything again, and reaches the same answers.
func TestAListMissedWhileOffIsCaughtUp(t *testing.T) {
	n := hospitals(t, func(c *raft.Config) { quick(c); c.TrailingLogs = 1 }, "A", "B", "C")
	base := n.list.Content()
	v2 := nextList(t, base, 2, nil, "A", "B")
	n.agree("A", string(append([]byte(rules.ListPrefix), v2...)))
	n.until("C holds version 2", func() bool { return bytes.Equal(n.agreedList("C"), v2) })

	n.stop("C")
	v2l, err := directory.Load(v2)
	if err != nil {
		t.Fatal(err)
	}
	v3 := nextList(t, v2l.Content(), 3, []string{"D"}, "A", "B")
	n.agree("A", string(append([]byte(rules.ListPrefix), v3...)))
	for _, h := range []string{"A", "B"} {
		if err := n.up[h].running.Load().Snapshot().Error(); err != nil {
			t.Fatal(err)
		}
	}
	n.start("C")
	n.until("C has every answer", func() bool { return n.answers("C") == n.answers("A") })
	if !bytes.Equal(n.agreedList("C"), v3) {
		t.Fatal("C does not hold version 3")
	}
	t.Logf("A and C: %s", n.answers("C"))
}
