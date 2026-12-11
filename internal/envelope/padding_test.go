package envelope

import (
	"bytes"
	"compress/zlib"
	"crypto/rand"
	"errors"
	"regexp"
	"testing"

	"github.com/fxamacker/cbor/v2"
	"golang.org/x/crypto/chacha20poly1305"
)

// noise is CBOR holding n random bytes: it does not compress, so its size
// would show through without padding.
func noise(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	rand.Read(b)
	c, err := cbor.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func sealContent(t *testing.T, c []byte) []byte {
	t.Helper()
	raw, err := Seal(header(), c, pubs("A", "B"), hosp["B"].sign)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := verify(t, raw).Open("A", hosp["A"].seal, now)
	if err != nil || !bytes.Equal(got, c) {
		t.Fatalf("padded entry did not open: %v", err)
	}
	return raw
}

// Done when: two records of different sizes look the same on the network.
func TestRecordsOfDifferentSizesLookTheSame(t *testing.T) {
	for _, group := range []struct {
		name  string
		sizes []int
	}{
		{"4 KB", []int{0, 100, 3000}},
		{"16 KB", []int{5000, 12000}},
		{"64 KB", []int{20000, MaxContent - 16}},
	} {
		var lengths []int
		for _, n := range group.sizes {
			lengths = append(lengths, len(sealContent(t, noise(t, n))))
		}
		for _, l := range lengths[1:] {
			if l != lengths[0] {
				t.Errorf("%s: entries of %v bytes have lengths %v", group.name, group.sizes, lengths)
			}
		}
	}
	// The small record from the first test looks like the others too.
	if a, b := len(sealContent(t, content)), len(sealContent(t, noise(t, 3000))); a != b {
		t.Errorf("a short note (%d) and 3000 bytes (%d) differ", a, b)
	}
	// Three sizes only: a larger bucket is a different length.
	if a, b := len(sealContent(t, noise(t, 3000))), len(sealContent(t, noise(t, 5000))); a == b {
		t.Error("4 KB and 16 KB records have the same length")
	}
}

// The padding is zeros only: anything else is refused, so the locked content
// has one way to be written.
func TestPaddingIsZerosOnly(t *testing.T) {
	key := newEntryKey()
	head := []byte("header")
	var small bytes.Buffer
	w := zlib.NewWriter(&small)
	w.Write(content)
	w.Close()
	for name, tail := range map[string][]byte{
		"none":  nil,
		"zeros": make([]byte, 100),
		"junk":  append(make([]byte, 99), 1),
		"zlib":  small.Bytes(), // a second stream hidden in the padding
	} {
		plain := append(bytes.Clone(small.Bytes()), tail...)
		aead, _ := chacha20poly1305.NewX(key[:])
		nonce := make([]byte, aead.NonceSize())
		locked := aead.Seal(nonce, nonce, plain, bind(labelContent, "", head))
		got, err := unlock(locked, key, head)
		ok := name == "none" || name == "zeros"
		if ok && (err != nil || !bytes.Equal(got, content)) {
			t.Errorf("%s: %q %v", name, got, err)
		}
		if !ok && !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: accepted (%v)", name, err)
		}
	}
}

func TestFileIDsAreRandom(t *testing.T) {
	seen := map[string]bool{}
	form := regexp.MustCompile(`^f-[0-9a-z]{26}$`)
	last := ""
	for range 1000 {
		id := NewFileID()
		if !form.MatchString(id) || !identifier.MatchString(id) || seen[id] {
			t.Fatalf("file ID %q", id)
		}
		// A counter would keep its first characters from one file to the next.
		// Random numbers share 12 of them once in 2^60 tries.
		if last != "" && id[:14] == last[:14] {
			t.Fatalf("%s follows %s: counted, not random", id, last)
		}
		seen[id], last = true, id
	}
}
