package rules

import (
	"context"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/sha256"
	"encoding/pem"
	"net/netip"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
)

// withPartner is a real signed list: hospitals A, B and C, and the partner
// laboratory L, which A sponsors.
func withPartner(t *testing.T) *directory.List {
	t.Helper()
	c := directory.Content{Version: 1, Founders: []string{"A", "B", "C"}}
	for i, m := range []struct{ name, typ string }{{"A", "hospital"}, {"B", "hospital"}, {"C", "hospital"}, {"L", "lab"}} {
		n := byte(i + 1)
		member := directory.Member{Name: m.name, Type: m.typ,
			Address:    netip.AddrFrom4([4]byte{10, 42, n, 1}),
			Range:      netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 42, n, 0}), 24),
			SigningKey: signing(m.name).Public().(ed25519.PublicKey),
			SealingKey: sealing(t, m.name).Bytes(),
		}
		if m.typ == "hospital" {
			member.NebulaCA = string(pem.EncodeToMemory(&pem.Block{Type: "NEBULA CERTIFICATE V2", Bytes: []byte(m.name)}))
		}
		c.Members = append(c.Members, member)
	}
	raw, err := directory.New(c)
	for _, s := range []string{"A", "B"} {
		if err == nil {
			raw, err = directory.Sign(raw, s, signing(s))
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

// Done when: a partner never holds a file key. Every entry's key is locked
// for its receivers, so a partner that is a receiver holds that key. The
// rules, with the real signed list, refuse any entry locked for a partner,
// a grant first of all, whoever signs it.
func TestAPartnerNeverHoldsAFileKey(t *testing.T) {
	list := withPartner(t)
	db := newHospital(t).db
	decide := func(raw []byte) Decision {
		t.Helper()
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		sum := sha256.Sum256(raw)
		d, err := Decide(context.Background(), tx, raw, sum[:], list)
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return d
	}
	sealFor := func(id, typ, by string, to ...string) []byte {
		t.Helper()
		receivers := map[string]hpke.PublicKey{}
		for _, name := range to {
			k, ok := list.SealingKey(name) // the partner's real key, from the list
			if !ok {
				t.Fatalf("no sealing key for %s", name)
			}
			receivers[name] = k
		}
		h := envelope.Header{Version: 1, EntryID: id, FileID: "file-1", Type: typ, Hospital: by, Author: "staff-017", CreatedAt: 1_800_000_000}
		raw, err := envelope.Seal(h, []byte("\xa1\x64note\x68invented"), receivers, signing(by))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}

	want(t, "A opens the file", decide(sealFor("a-1", "lab", "A", "A")), Accepted, "")
	grant := sealFor("grant-l", "access_grant", "A", "L")
	want(t, "A gives L access", decide(grant), Rejected, NotHospital)
	want(t, "the same grant again", decide(grant), Rejected, NotHospital)
	want(t, "A locks a result for L too", decide(sealFor("a-2", "lab", "A", "A", "L")), Rejected, NotHospital)
	want(t, "A opens a new file for itself and L", decide(sealFor("a-3", "access_grant", "A", "A", "L")), Rejected, NotHospital)
	want(t, "L writes, signing as itself", decide(sealFor("l-1", "lab", "L", "A")), Rejected, BadSignature)
	// What a grant to a hospital does, it does not do for a partner.
	want(t, "A gives B access", decide(sealFor("grant-b", "access_grant", "A", "B")), Accepted, "")
	var n int
	db.QueryRow(`SELECT COUNT(*) FROM rule_access WHERE hospital = 'L'`).Scan(&n)
	if n != 0 {
		t.Errorf("L has access to %d files", n)
	}
}
