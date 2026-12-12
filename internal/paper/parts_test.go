package paper

import (
	"bytes"
	"crypto/rand"
	"errors"
	"slices"
	"testing"
)

// A sealed entry does not compress: random bytes stand for one.
func sealedLike(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

func TestPartsRoundTripInAnyOrder(t *testing.T) {
	entry := sealedLike(4615)
	parts, err := Parts(entry)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) != 4 {
		t.Fatalf("%d codes for 4,615 bytes, want 4", len(parts))
	}
	for _, p := range parts {
		if len(p) > PartSize+len("HP:ABCDEF:1/4:") {
			t.Fatalf("a code of %d characters", len(p))
		}
	}
	got, err := Join(parts)
	if err != nil || !bytes.Equal(got, entry) {
		t.Fatalf("in order: %v", err)
	}
	slices.Reverse(parts)
	if got, err := Join(parts); err != nil || !bytes.Equal(got, entry) {
		t.Fatalf("reversed: %v", err)
	}
	// A small entry is one code, read alone too.
	one, _ := Parts([]byte("small"))
	if got, err := Join(one); err != nil || string(got) != "small" {
		t.Fatalf("one: %v %v", one, err)
	}
	text, _ := Text([]byte("small"))
	if got, err := Join([]string{text}); err != nil || string(got) != "small" {
		t.Fatal(err)
	}
}

func TestJoinRefuses(t *testing.T) {
	a, _ := Parts(sealedLike(4615))
	b, _ := Parts(sealedLike(4615))
	changed := slices.Clone(a)
	c := []byte(changed[2])
	c[100] ^= 1
	changed[2] = string(c)
	cases := map[string][]string{
		"missing":       a[:3],
		"twice":         {a[0], a[1], a[1], a[3]},
		"mixed entries": {a[0], b[1], a[2], a[3]},
		"swapped place": {a[0], a[1][:10] + "3/4:" + a[1][14:], a[2][:10] + "2/4:" + a[2][14:], a[3]},
		"other tag":     {a[0], b[1][:3] + a[1][3:9] + b[1][9:], a[2], a[3]},
		"tag lies":      retag(a, "000000"),
		"changed":       changed,
		"none":          nil,
		"bad place":     {a[0][:10] + "0/4:" + a[0][14:], a[1], a[2], a[3]},
		"not ours":      {"XX:ABCDEF:1/1:AAA"},
		"empty piece":   {"HP:ABCDEF:1/1:"},
		"bad tag":       {"HP:abcdef:1/1:AAA"},
	}
	for name, codes := range cases {
		if _, err := Join(codes); err == nil {
			t.Errorf("%s: read", name)
		} else if !errors.Is(err, ErrDamaged) && !errors.Is(err, ErrNotOurs) && !errors.Is(err, ErrTooLarge) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Parts(sealedLike(MaxParts * PartSize)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("too large: %v", err)
	}
}

func FuzzJoin(f *testing.F) {
	p, _ := Parts(sealedLike(3000))
	f.Add(p[0], p[1])
	f.Fuzz(func(t *testing.T, x, y string) {
		Join([]string{x, y}) // never panics
	})
}

func retag(codes []string, tag string) []string {
	var out []string
	for _, c := range codes {
		out = append(out, c[:3]+tag+c[9:])
	}
	return out
}

func TestTheTagGroupsAnEntry(t *testing.T) {
	entry := sealedLike(4000)
	parts, _ := Parts(entry)
	for _, p := range parts {
		tag, _, n, _, err := Part(p)
		if err != nil || tag != Tag(entry) || n != len(parts) {
			t.Fatalf("%q: %s %d %v", p[:20], tag, n, err)
		}
	}
}
