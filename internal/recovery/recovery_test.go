package recovery

import (
	"bytes"
	"crypto/hpke"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/backup"
	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
)

var holders = [3]string{"B", "C", Envelope}

// newKey makes a synthetic backup key pair, as `hospital backup keygen` does.
func newKey(t *testing.T) (private, public string) {
	t.Helper()
	private, public, err := backup.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return private, public
}

func split(t *testing.T, hospital, private string) [3]Part {
	t.Helper()
	parts, err := Split(hospital, []byte("# a comment line\n"+private+"\n"), holders)
	if err != nil {
		t.Fatal(err)
	}
	return parts
}

func sealingKey(t *testing.T) hpke.PrivateKey {
	t.Helper()
	k, err := envelope.KEM().GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// Done when: two parts open A's records. Every pair rebuilds the key, and the
// rebuilt key is the one that encrypts A's backups.
func TestAnyTwoPartsRebuildTheKey(t *testing.T) {
	private, public := newKey(t)
	parts := split(t, "A", private)
	for _, p := range parts {
		if p.Public != public || p.Hospital != "A" || p.Format != Format {
			t.Fatalf("part %s says %s %s %d", p.Holder, p.Public, p.Hospital, p.Format)
		}
	}
	for _, pair := range [][]Part{{parts[0], parts[1]}, {parts[0], parts[2]}, {parts[1], parts[2]}, {parts[2], parts[0]}, parts[:]} {
		id, err := Rebuild("A", pair)
		if err != nil {
			t.Fatalf("%s+%s: %v", pair[0].Holder, pair[1].Holder, err)
		}
		if id.String() != private || id.Recipient().String() != public {
			t.Fatalf("%s+%s rebuilt another key", pair[0].Holder, pair[1].Holder)
		}
	}
}

// Done when: one part opens nothing. Rebuild refuses it, and the part holds
// nothing of the key: a new split of the same key gives other bytes.
func TestOnePartOpensNothing(t *testing.T) {
	private, _ := newKey(t)
	parts := split(t, "A", private)
	for _, p := range parts {
		if _, err := Rebuild("A", []Part{p}); !errors.Is(err, ErrRefused) {
			t.Fatalf("one part (%s): got %v, want it refused before Combine", p.Holder, err)
		}
	}
	if _, err := Rebuild("A", nil); err == nil {
		t.Fatal("no part rebuilt the key")
	}

	again := split(t, "A", private)
	secret := []byte(private)
	for i, p := range parts {
		if bytes.Equal(p.Share, again[i].Share) {
			t.Fatalf("two splits of one key gave %s the same share", p.Holder)
		}
		if bytes.Equal(p.Share, secret) {
			t.Fatal("a share is the key itself")
		}
		printed := string(Printed(p))
		// The key's text after its fixed prefix never appears in a part.
		body := private[len("AGE-SECRET-KEY-PQ-1"):]
		for i := 0; i+12 <= len(body); i += 12 {
			if strings.Contains(printed, body[i:i+12]) || strings.Contains(string(p.Share), body[i:i+12]) {
				t.Fatal("a part shows a piece of the key")
			}
		}
	}
}

// reseal sets the checksum of a part an attacker changed, so that only the
// key check can catch it.
func reseal(p Part) Part {
	p.Checksum = ""
	p.Checksum = checksum(p)
	return p
}

func TestWrongPartsAreRefused(t *testing.T) {
	private, _ := newKey(t)
	parts := split(t, "A", private)
	other := split(t, "A", private) // the same key, split again
	otherPrivate, _ := newKey(t)
	foreign := split(t, "D", otherPrivate)

	altered := parts[1]
	altered.Share = bytes.Clone(altered.Share)
	altered.Share[3] ^= 1
	movedX := parts[1]
	movedX.X ^= 0x40
	version := parts[1]
	version.Format = 2
	version = reseal(version)
	short := parts[1]
	short.Share = short.Share[:len(short.Share)-1]
	short = reseal(short)
	renamed := parts[1]
	renamed.Hospital = "B"
	renamed = reseal(renamed)
	sameHolder := parts[1]
	sameHolder.Holder = parts[0].Holder
	sameHolder = reseal(sameHolder)

	cases := map[string][]Part{
		"altered share":        {parts[0], altered},
		"changed x":            {parts[0], movedX},
		"unknown version":      {parts[0], version},
		"truncated share":      {parts[0], short},
		"duplicated part":      {parts[0], parts[0]},
		"one holder twice":     {parts[0], sameHolder},
		"parts of two splits":  {parts[0], other[1]},
		"another hospital":     {foreign[0], foreign[1]},
		"two hospitals":        {parts[0], foreign[1]},
		"renamed to hospital":  {parts[0], renamed},
		"four parts":           {parts[0], parts[1], parts[2], parts[2]},
		"empty share, resumed": {parts[0], reseal(Part{Format: Format, Hospital: "A", Holder: "C", Split: parts[0].Split, X: 9, Public: parts[0].Public})},
	}
	// Each is refused by its own check, before Combine: the key check is the
	// last line, not the only one.
	for name, given := range cases {
		id, err := Rebuild("A", given)
		if err == nil {
			t.Errorf("%s: rebuilt a key (%t)", name, id.String() == private)
		} else if !errors.Is(err, ErrRefused) {
			t.Errorf("%s: got %v, want the part refused", name, err)
		}
	}
}

// The library returns a wrong key, silently, for wrong parts. A part forged
// with a correct checksum and the right split and public key goes through
// every check but the last: the key check must refuse what Combine returned.
func TestCombineOnWrongPartsIsCaughtByTheKeyCheck(t *testing.T) {
	private, _ := newKey(t)
	parts := split(t, "A", private)
	other := split(t, "A", private)
	otherPrivate, _ := newKey(t)
	foreign := split(t, "A", otherPrivate)

	mixed := other[1]
	mixed.Split = parts[0].Split
	mixed = reseal(mixed)
	stranger := foreign[1]
	stranger.Split, stranger.Public = parts[0].Split, parts[0].Public
	stranger = reseal(stranger)
	flipped := parts[1]
	flipped.Share = bytes.Clone(flipped.Share)
	flipped.Share[0] ^= 0x20
	flipped = reseal(flipped)

	// Two parts of another key, relabelled as A's: Combine gives a valid key,
	// but not the one of A's backups.
	both := []Part{foreign[0], foreign[1]}
	for i := range both {
		both[i].Split, both[i].Public = parts[0].Split, parts[0].Public
		both[i] = reseal(both[i])
	}
	if id, err := Rebuild("A", both); !errors.Is(err, ErrKeyCheck) {
		t.Errorf("two parts of another key: got %v (other key: %t)", err, id != nil && id.String() == otherPrivate)
	}
	for name, p := range map[string]Part{"same key, other split": mixed, "other key": stranger, "flipped byte": flipped} {
		_, err := Rebuild("A", []Part{parts[0], p})
		if !errors.Is(err, ErrKeyCheck) {
			t.Errorf("%s: got %v, want the key check to refuse", name, err)
		}
	}
	// Three parts, one of them wrong, are refused too: no point is dropped.
	if _, err := Rebuild("A", []Part{parts[0], flipped, parts[2]}); !errors.Is(err, ErrKeyCheck) {
		t.Fatalf("three parts with a wrong one: %v", err)
	}
}

func TestSealedPartsOpenOnlyForTheirHolder(t *testing.T) {
	private, _ := newKey(t)
	parts := split(t, "A", private)
	keyB, keyC := sealingKey(t), sealingKey(t)

	file, err := Sealed(parts[0], keyB.PublicKey())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(file), base64.StdEncoding.EncodeToString(parts[0].Share)[:16]) {
		t.Fatal("a sealed part shows its share")
	}
	got, err := ReadPart(file, map[string]hpke.PrivateKey{"B": keyB})
	if err != nil || !bytes.Equal(got.Share, parts[0].Share) || got.X != parts[0].X {
		t.Fatalf("B cannot open its part: %v", err)
	}

	if _, err := ReadPart(file, map[string]hpke.PrivateKey{"B": keyC}); err == nil {
		t.Fatal("C's key opened B's part")
	}
	if _, err := ReadPart(file, map[string]hpke.PrivateKey{"C": keyC}); err == nil {
		t.Fatal("a part sealed for B was read without B's key")
	}
	if _, err := ReadPart(file, nil); err == nil {
		t.Fatal("a sealed part was read with no key")
	}
	relabelled := bytes.Replace(file, []byte("sealed A B"), []byte("sealed A C"), 1)
	if _, err := ReadPart(relabelled, map[string]hpke.PrivateKey{"C": keyC, "B": keyB}); err == nil {
		t.Fatal("a part relabelled for C was opened")
	}
	lines := strings.Split(string(file), "\n")
	body := len(lines) - 2
	lines[body] = flipChar(lines[body])
	if _, err := ReadPart([]byte(strings.Join(lines, "\n")), map[string]hpke.PrivateKey{"B": keyB}); err == nil {
		t.Fatal("an altered sealed part was opened")
	}
	if _, err := Sealed(parts[2], keyB.PublicKey()); err == nil {
		t.Fatal("the envelope part was sealed to a hospital")
	}
}

func flipChar(s string) string {
	b := []byte(s)
	if b[0] == 'A' {
		b[0] = 'B'
	} else {
		b[0] = 'A'
	}
	return string(b)
}

func TestPrintedPartIsCheckedWhenRead(t *testing.T) {
	private, _ := newKey(t)
	parts := split(t, "A", private)
	file := Printed(parts[2])
	got, err := ReadPart(file, nil)
	if err != nil || !bytes.Equal(got.Share, parts[2].Share) || got.Holder != Envelope {
		t.Fatalf("the envelope part does not read back: %v", err)
	}
	lines := strings.Split(string(file), "\n")
	last := len(lines) - 2
	typo := append([]string{}, lines...)
	typo[last] = flipChar(typo[last])
	cut := strings.Join(lines[:last], "\n") + "\n"
	cases := map[string][]byte{
		"a typing mistake":   []byte(strings.Join(typo, "\n")),
		"a line missing":     []byte(cut),
		"half a file":        file[:len(file)/2],
		"empty":              nil,
		"another format":     bytes.Replace(file, []byte("part v1"), []byte("part v2"), 1),
		"holder changed":     bytes.Replace(file, []byte("printed A envelope"), []byte("printed A B"), 1),
		"too large":          append(bytes.Clone(file), bytes.Repeat([]byte("#\n"), maxFile)...),
		"two headers":        append(bytes.Clone(file), file...),
		"not a part at all ": []byte("hello\n"),
	}
	for name, f := range cases {
		if _, err := ReadPart(f, nil); err == nil {
			t.Errorf("%s: read as a part", name)
		}
	}
}

func TestSplitRefusesBadInput(t *testing.T) {
	private, public := newKey(t)
	for name, c := range map[string]struct {
		hospital string
		key      string
		holders  [3]string
	}{
		"public key":        {"A", public, holders},
		"no key":            {"A", "", holders},
		"two keys":          {"A", private + "\n" + private, holders},
		"holder is owner":   {"A", private, [3]string{"A", "C", Envelope}},
		"same holder twice": {"A", private, [3]string{"B", "B", Envelope}},
		"path as a name":    {"../A", private, holders},
		"path as a holder":  {"A", private, [3]string{"B", "../C", Envelope}},
		"no envelope":       {"A", private, [3]string{"B", "C", "D"}},
	} {
		if _, err := Split(c.hospital, []byte(c.key), c.holders); err == nil {
			t.Errorf("%s: split", name)
		}
	}
}
