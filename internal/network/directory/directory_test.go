package directory

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/sha256"
	"encoding/pem"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
)

// A Directory built from the signed list is what envelope trusts.
var _ envelope.Directory = (*List)(nil)

// Invented keys, made from public labels. Never use them outside tests.
func signKey(label string) ed25519.PrivateKey {
	s := sha256.Sum256([]byte("test sign " + label))
	return ed25519.NewKeyFromSeed(s[:])
}

func sealKey(label string) hpke.PrivateKey {
	s := sha256.Sum256([]byte("test seal " + label))
	k, err := envelope.KEM().DeriveKeyPair(s[:])
	if err != nil {
		panic(err)
	}
	return k
}

const testCA = "-----BEGIN NEBULA CERTIFICATE V2-----\naW52ZW50ZWQ=\n-----END NEBULA CERTIFICATE V2-----\n"

func member(name, kind, address, rng string) Member {
	m := Member{
		Name: name, Type: kind,
		Address:    netip.MustParseAddr(address),
		Range:      netip.MustParsePrefix(rng),
		SigningKey: signKey(name).Public().(ed25519.PublicKey),
		SealingKey: sealKey(name).PublicKey().Bytes(),
	}
	if kind == "hospital" {
		m.NebulaCA = testCA
	}
	return m
}

func content(version uint64) Content {
	return Content{
		Version:  version,
		Founders: []string{"A", "B", "C"},
		Members: []Member{
			member("A", "hospital", "10.42.1.1", "10.42.1.0/24"),
			member("B", "hospital", "10.42.2.1", "10.42.2.0/24"),
			member("C", "hospital", "10.42.3.1", "10.42.3.0/24"),
		},
	}
}

// signed makes a file of c signed with the usual key of each signer.
func signed(t *testing.T, c Content, signers ...string) []byte {
	t.Helper()
	raw, err := New(c)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for _, s := range signers {
		raw = signWith(t, raw, s, signKey(s))
	}
	return raw
}

func signWith(t *testing.T, raw []byte, name string, key ed25519.PrivateKey) []byte {
	t.Helper()
	out, err := Sign(raw, name, key)
	if err != nil {
		t.Fatalf("Sign as %s: %v", name, err)
	}
	return out
}

func fingerprint(t *testing.T, raw []byte) string {
	t.Helper()
	f, err := Fingerprint(raw)
	if err != nil {
		t.Fatalf("Fingerprint: %v", err)
	}
	return f
}

// founding is the version 1 list a node already trusts.
func founding(t *testing.T) *List {
	t.Helper()
	raw := signed(t, content(1), "A", "B")
	l, err := Found(raw, fingerprint(t, raw))
	if err != nil {
		t.Fatalf("Found: %v", err)
	}
	return l
}

func refuse(t *testing.T, current *List, raw []byte, want error) {
	t.Helper()
	got, err := current.Update(raw)
	if !errors.Is(err, want) {
		t.Fatalf("Update: got error %v, want %v", err, want)
	}
	if got != nil {
		t.Fatal("a refused file must give no list")
	}
}

func TestTwoSignaturesAndNewerVersionAreAccepted(t *testing.T) {
	for _, signers := range [][]string{{"A", "B"}, {"A", "C"}, {"B", "C"}, {"A", "B", "C"}} {
		got, err := founding(t).Update(signed(t, content(2), signers...))
		if err != nil {
			t.Fatalf("%v: %v", signers, err)
		}
		if got.Version() != 2 {
			t.Fatalf("%v: version %d", signers, got.Version())
		}
	}
}

func TestOneSignatureIsRefused(t *testing.T) {
	cur := founding(t)
	refuse(t, cur, signed(t, content(2), "A"), ErrSignatures)
	refuse(t, cur, signed(t, content(2)), ErrSignatures)
	refuse(t, cur, signed(t, content(2), "A", "A"), ErrSignatures) // one hospital counts once
}

func TestOlderVersionIsRefused(t *testing.T) {
	cur, err := founding(t).Update(signed(t, content(3), "A", "B"))
	if err != nil {
		t.Fatal(err)
	}
	refuse(t, cur, signed(t, content(2), "A", "B"), ErrVersion)

	other := content(3)
	other.Members = append(other.Members, member("D", "hospital", "10.42.4.1", "10.42.4.0/24"))
	refuse(t, cur, signed(t, other, "A", "B"), ErrVersion) // same number, other content
}

func TestSameFileAgainChangesNothing(t *testing.T) {
	cur := founding(t)
	got, err := cur.Update(cur.File())
	if err != nil || !bytes.Equal(got.File(), cur.File()) {
		t.Fatalf("got %v", err)
	}
}

func TestChangedKeyWithoutTwoSignaturesIsRefusedAndNamed(t *testing.T) {
	c := content(2)
	c.Members[1].SigningKey = signKey("intruder").Public().(ed25519.PublicKey)
	cur := founding(t)

	_, err := cur.Update(signed(t, c, "A"))
	var change *KeyChangeError
	if !errors.As(err, &change) || !slices.Equal(change.Members, []string{"B"}) {
		t.Fatalf("got %v", err)
	}
	if !errors.Is(err, ErrSignatures) || !strings.Contains(err.Error(), "B") {
		t.Fatalf("got %v", err)
	}
}

// The attack: replace B's key, then sign "as B" with the replacement.
func TestNewKeyCannotVouchForItself(t *testing.T) {
	c := content(2)
	intruder := signKey("intruder")
	c.Members[1].SigningKey = intruder.Public().(ed25519.PublicKey)
	raw := signWith(t, signed(t, c, "A"), "B", intruder)
	refuse(t, founding(t), raw, ErrSignatures)
}

func TestChangedKeyWithTwoCurrentSignaturesIsAccepted(t *testing.T) {
	c := content(2)
	next := signKey("B-next").Public().(ed25519.PublicKey)
	c.Members[1].SigningKey = next
	got, err := founding(t).Update(signed(t, c, "A", "C"))
	if err != nil {
		t.Fatal(err)
	}
	if k, ok := got.SigningKey("B"); !ok || !k.Equal(next) {
		t.Fatal("B's key was not replaced")
	}
}

func TestOnlyFoundersCanSign(t *testing.T) {
	c := content(2)
	c.Members = append(c.Members, member("D", "hospital", "10.42.4.1", "10.42.4.0/24"))
	cur := founding(t)
	refuse(t, cur, signed(t, c, "A", "D"), ErrSignatures)
	refuse(t, cur, signed(t, c, "A", "B", "D"), ErrSignatures) // an unexpected signature refuses the file
}

func TestFoundersCannotChange(t *testing.T) {
	c := content(2)
	c.Members = append(c.Members, member("D", "hospital", "10.42.4.1", "10.42.4.0/24"))
	c.Founders = []string{"A", "B", "D"}
	refuse(t, founding(t), signed(t, c, "A", "B"), ErrFounders)
}

func TestEveryByteIsProtected(t *testing.T) {
	cur := founding(t)
	raw := signed(t, content(2), "A", "B")
	for i := range raw {
		bad := bytes.Clone(raw)
		bad[i] ^= 1
		if got, err := cur.Update(bad); err == nil && got.Version() != 1 {
			// Only a change that leaves the signed list itself untouched may pass.
			if fingerprint(t, bad) != fingerprint(t, raw) {
				t.Fatalf("byte %d changed and the new list was accepted", i)
			}
		}
	}
}

func TestGarbageAndHugeFilesAreRefused(t *testing.T) {
	cur := founding(t)
	refuse(t, cur, []byte("not a list"), ErrMalformed)
	refuse(t, cur, nil, ErrMalformed)
	refuse(t, cur, make([]byte, maxFile+1), ErrMalformed)
}

func TestFoundingNeedsTheCheckedFingerprintAndTwoSignatures(t *testing.T) {
	raw := signed(t, content(1), "A", "B")
	other := content(1)
	other.Members[2].SigningKey = signKey("intruder").Public().(ed25519.PublicKey)

	if _, err := Found(raw, fingerprint(t, signed(t, other, "A", "B"))); !errors.Is(err, ErrFingerprint) {
		t.Fatalf("wrong fingerprint: %v", err)
	}
	if _, err := Found(raw, ""); !errors.Is(err, ErrFingerprint) {
		t.Fatalf("no fingerprint: %v", err)
	}
	one := signed(t, content(1), "A")
	if _, err := Found(one, fingerprint(t, one)); !errors.Is(err, ErrSignatures) {
		t.Fatalf("one signature: %v", err)
	}
}

func TestStoredFileNeedsTwoSignatures(t *testing.T) {
	if _, err := Load(signed(t, content(5), "A", "C")); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(signed(t, content(5), "A")); !errors.Is(err, ErrSignatures) {
		t.Fatalf("got %v", err)
	}
}

func TestInvalidListsCannotBeMade(t *testing.T) {
	cases := map[string]func(*Content){
		"version 0":              func(c *Content) { c.Version = 0 },
		"two founders":           func(c *Content) { c.Founders = []string{"A", "B"} },
		"repeated founder":       func(c *Content) { c.Founders = []string{"A", "B", "B"} },
		"founder not listed":     func(c *Content) { c.Founders = []string{"A", "B", "Z"} },
		"founder not a hospital": func(c *Content) { c.Members[2] = member("C", "lab", "10.42.3.1", "10.42.3.0/24") },
		"repeated name":          func(c *Content) { c.Members[1].Name = "A" },
		"bad name":               func(c *Content) { c.Members[1].Name = "B\n" },
		"unknown type":           func(c *Content) { c.Members[1].Type = "root" },
		"repeated address":       func(c *Content) { c.Members[1].Address, c.Members[1].Range = c.Members[0].Address, c.Members[0].Range },
		"address outside range":  func(c *Content) { c.Members[1].Address = netip.MustParseAddr("10.42.9.9") },
		"shared signing key":     func(c *Content) { c.Members[1].SigningKey = c.Members[0].SigningKey },
		"short signing key":      func(c *Content) { c.Members[1].SigningKey = []byte("short") },
		"short sealing key":      func(c *Content) { c.Members[1].SealingKey = []byte("short") },
		"hospital without CA":    func(c *Content) { c.Members[1].NebulaCA = "" },
		"CA is not a Nebula one": func(c *Content) { c.Members[1].NebulaCA = "hello" },
	}
	for name, spoil := range cases {
		c := content(1)
		spoil(&c)
		if _, err := New(c); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestKeysComeOnlyFromHospitalsOnTheList(t *testing.T) {
	c := content(2)
	c.Members = append(c.Members, member("labX", "lab", "10.42.9.1", "10.42.9.0/24"))
	l, err := founding(t).Update(signed(t, c, "A", "B"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := l.SigningKey("labX"); ok {
		t.Error("a partner must not sign shared entries")
	}
	if _, ok := l.SigningKey("Z"); ok {
		t.Error("unknown hospital")
	}
	if _, ok := l.SealingKey("Z"); ok {
		t.Error("unknown hospital")
	}
	if m, ok := l.Member("labX"); !ok || m.Type != "lab" {
		t.Error("member type comes from the list")
	}
	if k, ok := l.SealingKey("A"); !ok || !bytes.Equal(k.Bytes(), sealKey("A").PublicKey().Bytes()) {
		t.Error("sealing key of A")
	}
}

func TestRemovedHospitalCanNoLongerSignEntries(t *testing.T) {
	c := content(1)
	c.Members = append(c.Members, member("D", "hospital", "10.42.4.1", "10.42.4.0/24"))
	raw := signed(t, c, "A", "B")
	with, err := Found(raw, fingerprint(t, raw))
	if err != nil {
		t.Fatal(err)
	}
	entry, err := envelope.Seal(
		envelope.Header{Version: 1, EntryID: "e1", FileID: "f1", Type: "summary", Hospital: "D", Author: "staff-1", CreatedAt: time.Now().Unix()},
		[]byte("\xa0"), map[string]hpke.PublicKey{"D": sealKey("D").PublicKey()}, signKey("D"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := envelope.Verify(entry, with); err != nil {
		t.Fatalf("listed hospital: %v", err)
	}
	without, err := with.Update(signed(t, content(2), "A", "B"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := envelope.Verify(entry, without); !errors.Is(err, envelope.ErrSignature) {
		t.Fatalf("removed hospital: %v", err)
	}
}

// A founder's key is replaced by the other two, so that every accepted file
// can still be checked later, on reload or by a hospital joining afterwards.
func TestFounderTakesNoPartInReplacingItsOwnKey(t *testing.T) {
	c := content(2)
	c.Members[1].SigningKey = signKey("B-next").Public().(ed25519.PublicKey)
	cur := founding(t)
	refuse(t, cur, signed(t, c, "A", "B"), ErrSignatures)

	got, err := cur.Update(signed(t, c, "A", "C"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Load(got.File()); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if _, err := Found(got.File(), fingerprint(t, got.File())); err != nil {
		t.Fatalf("joining later: %v", err)
	}
}

// After a key replacement, an older file fails the signature check too. The
// refusal must still say what is wrong with it: it is old.
func TestOlderFileFromBeforeAKeyReplacementIsReportedAsOld(t *testing.T) {
	c := content(2)
	c.Members[1].SigningKey = signKey("B-next").Public().(ed25519.PublicKey)
	first := founding(t)
	cur, err := first.Update(signed(t, c, "A", "C"))
	if err != nil {
		t.Fatal(err)
	}
	refuse(t, cur, first.File(), ErrVersion)
}

// pki.ca decides who may join the network, so it holds the listed hospitals'
// authorities and nothing else (#4).
func TestNebulaAuthoritiesAreThoseOfListedHospitals(t *testing.T) {
	ca := func(label string) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: "NEBULA CERTIFICATE V2", Bytes: []byte(label)}))
	}
	c := content(2)
	for i, name := range []string{"A", "B", "C"} {
		c.Members[i].NebulaCA = ca(name)
	}
	partner := member("labX", "lab", "10.42.1.9", "10.42.1.0/24")
	partner.NebulaCA = ca("labX")
	c.Members = append(c.Members, partner)
	l, err := founding(t).Update(signed(t, c, "A", "B"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := l.NebulaCAs(), ca("A")+ca("B")+ca("C"); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

// A caller is identified by its key, and only hospitals are callers (#7).
func TestHospitalByKey(t *testing.T) {
	c := content(2)
	c.Members = append(c.Members, member("labX", "lab", "10.42.1.9", "10.42.1.0/24"))
	l, err := founding(t).Update(signed(t, c, "A", "B"))
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := l.HospitalByKey(signKey("B").Public().(ed25519.PublicKey)); !ok || m.Name != "B" {
		t.Errorf("B's key: %q %v", m.Name, ok)
	}
	for _, label := range []string{"labX", "stranger"} {
		if m, ok := l.HospitalByKey(signKey(label).Public().(ed25519.PublicKey)); ok {
			t.Errorf("%s accepted as %q", label, m.Name)
		}
	}
	if _, ok := l.HospitalByKey(nil); ok {
		t.Error("no key accepted")
	}
}
