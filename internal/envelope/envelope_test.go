package envelope

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fxamacker/cbor/v2"
	"github.com/veraison/go-cose"
)

var update = flag.Bool("update", false, "write the test vector again")

const vectorFile = "testdata/entry-v1.hex"

type hospital struct {
	sign ed25519.PrivateKey
	seal hpke.PrivateKey
}

// Invented keys, made from public labels. Never use them outside tests.
func testHospital(name string) hospital {
	s := sha256.Sum256([]byte("test sign " + name))
	r := sha256.Sum256([]byte("test seal " + name))
	k, err := KEM().DeriveKeyPair(r[:])
	if err != nil {
		panic(err)
	}
	return hospital{ed25519.NewKeyFromSeed(s[:]), k}
}

var (
	hosp = map[string]hospital{"A": testHospital("A"), "B": testHospital("B"), "D": testHospital("D")}
	now  = time.Unix(1_800_000_000, 0)
	// {"note": "invented"}
	content = []byte("\xa1\x64note\x68invented")
)

type directory struct{}

func (directory) SigningKey(name string) (ed25519.PublicKey, bool) {
	h, ok := hosp[name]
	if !ok {
		return nil, false
	}
	return h.sign.Public().(ed25519.PublicKey), true
}

func header() Header {
	return Header{Version: 1, EntryID: "entry-1", FileID: "file-1", Type: "summary", Hospital: "B", Author: "staff-017", CreatedAt: now.Unix()}
}

func pubs(names ...string) map[string]hpke.PublicKey {
	m := map[string]hpke.PublicKey{}
	for _, n := range names {
		m[n] = hosp[n].seal.PublicKey()
	}
	return m
}

// seal makes an entry from B that A and B can read.
func seal(t *testing.T, h Header) []byte {
	t.Helper()
	raw, err := Seal(h, content, pubs("A", "B"), hosp["B"].sign)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func verify(t *testing.T, raw []byte) *Entry {
	t.Helper()
	e, err := Verify(raw, directory{})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestReceiversCanOpen(t *testing.T) {
	e := verify(t, seal(t, header()))
	if e.Header().FileID != "file-1" {
		t.Fatalf("header = %+v", e.Header())
	}
	for _, name := range []string{"A", "B"} {
		got, _, err := e.Open(name, hosp[name].seal, now)
		if err != nil || !bytes.Equal(got, content) {
			t.Errorf("%s: content %q, error %v", name, got, err)
		}
	}
}

func TestContentIsHidden(t *testing.T) {
	if raw := seal(t, header()); bytes.Contains(raw, []byte("invented")) {
		t.Fatal("the entry shows its content")
	}
}

func TestWrongReceiver(t *testing.T) {
	e := verify(t, seal(t, header()))
	if _, _, err := e.Open("D", hosp["D"].seal, now); !errors.Is(err, ErrNotReceiver) {
		t.Errorf("D as itself: %v", err)
	}
	// D pretends to be A, but does not hold A's key.
	if _, _, err := e.Open("A", hosp["D"].seal, now); !errors.Is(err, ErrCannotOpen) {
		t.Errorf("D as A: %v", err)
	}
	if _, _, err := e.Open("A", nil, now); !errors.Is(err, ErrCannotOpen) {
		t.Errorf("no key: %v", err)
	}
}

// Every byte of the entry, so content, header, receivers and signature.
func TestAnyChangedByteIsRefused(t *testing.T) {
	raw := seal(t, header())
	for i := range raw {
		for bit := range 8 {
			bad := bytes.Clone(raw)
			bad[i] ^= 1 << bit
			if _, err := Verify(bad, directory{}); err == nil {
				t.Fatalf("byte %d, bit %d changed, and accepted", i, bit)
			}
		}
	}
	for n := range raw {
		if _, err := Verify(raw[:n], directory{}); err == nil {
			t.Fatalf("cut at %d, and accepted", n)
		}
	}
	if _, err := Verify(append(bytes.Clone(raw), 0), directory{}); err == nil {
		t.Fatal("extra byte accepted")
	}
}

// rebuild lets a hospital that holds real keys alter an entry and sign again.
func rebuild(t *testing.T, raw []byte, kid string, key ed25519.PrivateKey, change func(*Header, *payload)) []byte {
	t.Helper()
	e := verify(t, raw)
	h, p := e.header, e.payload
	change(&h, &p)
	var err error
	if p.Header, err = encMode.Marshal(h); err != nil {
		t.Fatal(err)
	}
	body, err := encMode.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	out, err := sign(body, kid, key)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A may read B's record. It must not be able to pass it to D as B's word.
func TestResealedForAnotherHospital(t *testing.T) {
	raw := seal(t, header())
	_, key, err := verify(t, raw).Open("A", hosp["A"].seal, now)
	if err != nil {
		t.Fatal(err)
	}
	addD := func(h *Header, p *payload) {
		head, _ := encMode.Marshal(h)
		grant, err := hpke.Seal(hosp["D"].seal.PublicKey(), hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), bind(labelKey, "D", head), key[:])
		if err != nil {
			t.Fatal(err)
		}
		p.Grants["D"] = grant
	}
	t.Run("says it is B", func(t *testing.T) {
		if _, err := Verify(rebuild(t, raw, "B", hosp["A"].sign, addD), directory{}); !errors.Is(err, ErrSignature) {
			t.Fatal(err)
		}
	})
	t.Run("signs as A, header says B", func(t *testing.T) {
		if _, err := Verify(rebuild(t, raw, "A", hosp["A"].sign, addD), directory{}); !errors.Is(err, ErrSignature) {
			t.Fatal(err)
		}
	})
	t.Run("claims B's content as A's", func(t *testing.T) {
		e := verify(t, rebuild(t, raw, "A", hosp["A"].sign, func(h *Header, p *payload) {
			h.Hospital = "A"
			addD(h, p)
		}))
		if _, _, err := e.Open("D", hosp["D"].seal, now); !errors.Is(err, ErrCannotOpen) {
			t.Fatal(err)
		}
	})
}

// Even a correct signature does not free a lock from its header.
func TestHeaderIsBoundToTheLocks(t *testing.T) {
	raw := seal(t, header())
	for name, change := range map[string]func(*Header, *payload){
		"file":    func(h *Header, _ *payload) { h.FileID = "file-2" },
		"id":      func(h *Header, _ *payload) { h.EntryID = "entry-2" },
		"type":    func(h *Header, _ *payload) { h.Type = "lab" },
		"expiry":  func(h *Header, _ *payload) { h.ExpiresAt = now.Unix() + 60 },
		"grant":   func(_ *Header, p *payload) { p.Grants["A"] = p.Grants["B"] },
		"content": func(_ *Header, p *payload) { p.Content[len(p.Content)-1] ^= 1 },
		"empty":   func(_ *Header, p *payload) { p.Content = nil },
	} {
		t.Run(name, func(t *testing.T) {
			e := verify(t, rebuild(t, raw, "B", hosp["B"].sign, change))
			if _, _, err := e.Open("A", hosp["A"].seal, now); !errors.Is(err, ErrCannotOpen) {
				t.Fatalf("error = %v", err)
			}
		})
	}
	// The content lock alone: the right key, under another header.
	e := verify(t, raw)
	_, key, err := e.Open("A", hosp["A"].seal, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unlock(e.payload.Content, key, []byte("other header")); !errors.Is(err, ErrCannotOpen) {
		t.Fatal("content opened under another header")
	}
}

func TestRefusedEvenWhenSigned(t *testing.T) {
	raw := seal(t, header())
	for name, change := range map[string]func(*Header, *payload){
		"version":      func(h *Header, _ *payload) { h.Version = 2 },
		"type":         func(h *Header, _ *payload) { h.Type = "gossip" },
		"file":         func(h *Header, _ *payload) { h.FileID = "../x" },
		"no receivers": func(_ *Header, p *payload) { p.Grants = nil },
	} {
		if _, err := Verify(rebuild(t, raw, "B", hosp["B"].sign, change), directory{}); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, body := range map[string][]byte{
		"unknown field":  {0xa1, 0x61, 'z', 0x01},
		"same key twice": {0xa2, 0x61, 'c', 0x40, 0x61, 'c', 0x40},
	} {
		signed, err := sign(body, "B", hosp["B"].sign)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Verify(signed, directory{}); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnsignedHeaderIsRefused(t *testing.T) {
	m := cose.NewSign1Message()
	if err := m.UnmarshalCBOR(seal(t, header())); err != nil {
		t.Fatal(err)
	}
	m.Headers.Unprotected[int64(99)] = []byte("not signed")
	m.Headers.RawUnprotected = nil
	raw, err := m.MarshalCBOR()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(raw, directory{}); !errors.Is(err, ErrMalformed) {
		t.Fatal(err)
	}
}

func TestUnknownHospital(t *testing.T) {
	h := header()
	h.Hospital = "Z"
	raw, err := Seal(h, content, pubs("A"), testHospital("Z").sign)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(raw, directory{}); !errors.Is(err, ErrSignature) {
		t.Fatal(err)
	}
}

func TestExpiry(t *testing.T) {
	h := header()
	h.ExpiresAt = now.Unix() + 60
	e := verify(t, seal(t, h))
	if _, _, err := e.Open("A", hosp["A"].seal, now); err != nil {
		t.Fatalf("before: %v", err)
	}
	if _, _, err := e.Open("A", hosp["A"].seal, now.Add(time.Minute)); !errors.Is(err, ErrExpired) {
		t.Fatalf("after: %v", err)
	}
}

func TestRepeatedID(t *testing.T) {
	var s Seen
	raw := seal(t, header())
	if first, err := s.Add(verify(t, raw)); !first || err != nil {
		t.Fatalf("first: %v %v", first, err)
	}
	if first, err := s.Add(verify(t, raw)); first || err != nil {
		t.Fatalf("exact repeat: %v %v", first, err)
	}
	// Sealed again, so other bytes under the same ID.
	if first, err := s.Add(verify(t, seal(t, header()))); first || !errors.Is(err, ErrIDReused) {
		t.Fatalf("other entry, same ID: %v %v", first, err)
	}
	// A uses B's ID: that must not block B, nor be blocked by it.
	h := header()
	h.Hospital = "A"
	fromA, err := Seal(h, content, pubs("B"), hosp["A"].sign)
	if err != nil {
		t.Fatal(err)
	}
	if first, err := s.Add(verify(t, fromA)); !first || err != nil {
		t.Fatalf("other hospital, same ID: %v %v", first, err)
	}
}

func TestSizeLimits(t *testing.T) {
	huge, err := cbor.Marshal(strings.Repeat("a", MaxContent))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Seal(header(), huge, pubs("A"), hosp["B"].sign); !errors.Is(err, ErrTooLarge) {
		t.Errorf("seal: %v", err)
	}
	if _, err := Verify(make([]byte, maxEntry+1), directory{}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("verify: %v", err)
	}
	// A hostile sender locks a small message that unpacks to a large one.
	bomb, err := lock(huge, EntryKey{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unlock(bomb, EntryKey{}, nil); !errors.Is(err, ErrTooLarge) {
		t.Errorf("open: %v", err)
	}
}

func TestSealRefusesBadInput(t *testing.T) {
	good := hosp["B"].sign
	bad := header()
	bad.EntryID = ""
	for name, err := range map[string]error{
		"header":       second(Seal(bad, content, pubs("A"), good)),
		"content":      second(Seal(header(), []byte{0xff}, pubs("A"), good)),
		"no receiver":  second(Seal(header(), content, nil, good)),
		"nil receiver": second(Seal(header(), content, map[string]hpke.PublicKey{"A": nil}, good)),
		"no signer":    second(Seal(header(), content, pubs("A"), nil)),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func sealFor(t *testing.T, id string, receivers ...string) *Entry {
	t.Helper()
	h := header()
	h.EntryID = id
	raw, err := Seal(h, content, pubs(receivers...), hosp["B"].sign)
	if err != nil {
		t.Fatal(err)
	}
	return verify(t, raw)
}

// A loses access after entry-1. Nothing it kept opens entry-2.
func TestRemovedHospital(t *testing.T) {
	before, after := sealFor(t, "entry-1", "A", "B"), sealFor(t, "entry-2", "B")
	_, kept, err := before.Open("A", hosp["A"].seal, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := after.Receivers(); !slices.Equal(got, []string{"B"}) {
		t.Fatalf("receivers = %v", got)
	}
	if _, _, err := after.Open("A", hosp["A"].seal, now); !errors.Is(err, ErrNotReceiver) {
		t.Errorf("as itself: %v", err)
	}
	if _, _, err := after.Open("B", hosp["A"].seal, now); !errors.Is(err, ErrCannotOpen) {
		t.Errorf("as B: %v", err)
	}
	if _, err := after.OpenWithKey(kept, now); !errors.Is(err, ErrCannotOpen) {
		t.Errorf("with the key it kept: %v", err)
	}
	if _, _, err := after.Open("B", hosp["B"].seal, now); err != nil {
		t.Errorf("B lost access too: %v", err)
	}
}

// The same entry sealed twice still gets two keys.
func TestEveryEntryHasItsOwnKey(t *testing.T) {
	_, one, err1 := sealFor(t, "entry-1", "A").Open("A", hosp["A"].seal, now)
	_, two, err2 := sealFor(t, "entry-1", "A").Open("A", hosp["A"].seal, now)
	if err1 != nil || err2 != nil || one == two || one == (EntryKey{}) {
		t.Fatalf("errors %v %v, same key: %v", err1, err2, one == two)
	}
}

// D is given access later: an access_grant carries the older keys.
func TestOlderEntriesThroughAGrant(t *testing.T) {
	old, other := sealFor(t, "entry-1", "A", "B"), sealFor(t, "entry-2", "A", "B")
	_, key, err := old.Open("B", hosp["B"].seal, now)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := cbor.Marshal(map[string][]byte{"entry-1": key[:]})
	if err != nil {
		t.Fatal(err)
	}
	h := header()
	h.EntryID, h.Type = "entry-3", "access_grant"
	raw, err := Seal(h, keys, pubs("D"), hosp["B"].sign)
	if err != nil {
		t.Fatal(err)
	}
	opened, _, err := verify(t, raw).Open("D", hosp["D"].seal, now)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string][]byte
	if err := cbor.Unmarshal(opened, &got); err != nil {
		t.Fatal(err)
	}
	granted := EntryKey(got["entry-1"])
	if c, err := old.OpenWithKey(granted, now); err != nil || !bytes.Equal(c, content) {
		t.Errorf("granted entry: %q %v", c, err)
	}
	if _, err := other.OpenWithKey(granted, now); !errors.Is(err, ErrCannotOpen) {
		t.Errorf("entry not granted: %v", err)
	}
}

func TestExpiryWithKey(t *testing.T) {
	h := header()
	h.ExpiresAt = now.Unix() + 60
	e := verify(t, seal(t, h))
	_, key, err := e.Open("A", hosp["A"].seal, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.OpenWithKey(key, now.Add(time.Minute)); !errors.Is(err, ErrExpired) {
		t.Fatal(err)
	}
}

func TestCopyOf(t *testing.T) {
	original := sealFor(t, "entry-1", "A", "B")
	from := func(hospital, file string) *Entry {
		h := header()
		h.Hospital, h.FileID, h.EntryID = hospital, file, "entry-9"
		raw, err := Seal(h, content, pubs("A"), hosp[hospital].sign)
		if err != nil {
			t.Fatal(err)
		}
		return verify(t, raw)
	}
	other := []byte("\xa1\x64note\x65other")
	for name, tt := range map[string]struct {
		e       *Entry
		content []byte
		want    bool
	}{
		"A copies B":        {from("A", "file-1"), content, true},
		"different content": {from("A", "file-1"), other, false},
		"B repeats itself":  {from("B", "file-1"), content, false},
		"another file":      {from("A", "file-2"), content, false},
	} {
		if got := tt.e.CopyOf(tt.content, original, content); got != tt.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func second(_ []byte, err error) error { return err }

// The fixed vector: if this fails, entries already stored no longer open.
func TestVector(t *testing.T) {
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(vectorFile, []byte(hex.EncodeToString(seal(t, header()))+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	text, err := os.ReadFile(vectorFile)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := hex.DecodeString(strings.TrimSpace(string(text)))
	if err != nil {
		t.Fatal(err)
	}
	e := verify(t, raw)
	if e.Header().EntryID != "entry-1" {
		t.Errorf("header = %+v", e.Header())
	}
	got, _, err := e.Open("A", hosp["A"].seal, now)
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("content %q, error %v", got, err)
	}
}

func FuzzVerify(f *testing.F) {
	// The fixed vector: every fuzz worker must start from the same entry.
	text, err := os.ReadFile(vectorFile)
	if err != nil {
		f.Fatal(err)
	}
	raw, err := hex.DecodeString(strings.TrimSpace(string(text)))
	if err != nil {
		f.Fatal(err)
	}
	f.Add(raw)
	f.Fuzz(func(t *testing.T, in []byte) {
		if e, err := Verify(in, directory{}); err == nil && !bytes.Equal(in, raw) {
			t.Fatalf("accepted other bytes: %+v", e.header)
		}
	})
}
