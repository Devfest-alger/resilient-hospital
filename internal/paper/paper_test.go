package paper

import (
	"bytes"
	"compress/zlib"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
)

// The examples of RFC 9039, section 4.
var rfc = []struct{ raw, text string }{
	{"AB", "BB8"},
	{"Hello!!", "%69 VD92EX0"},
	{"base-45", "UJCLQE7W581"},
	{"ietf!", "QED8WEX0"},
	{"", ""},
}

func TestRFCExamples(t *testing.T) {
	for _, tt := range rfc {
		if got := Encode([]byte(tt.raw)); got != tt.text {
			t.Errorf("Encode(%q) = %q, want %q", tt.raw, got, tt.text)
		}
		if got, err := Decode(tt.text); err != nil || string(got) != tt.raw {
			t.Errorf("Decode(%q) = %q, %v", tt.text, got, err)
		}
	}
}

// Every byte value, and every length, goes and comes back.
func TestEveryByte(t *testing.T) {
	all := make([]byte, 0, 512)
	for i := range 512 {
		all = append(all, byte(i), byte(255-i))
	}
	for n := range len(all) {
		text := Encode(all[:n])
		if len(text) != n/2*3+n%2*2 {
			t.Fatalf("%d bytes gave %d characters", n, len(text))
		}
		if strings.Trim(text, alphabet) != "" {
			t.Fatalf("outside the alphabet: %q", text)
		}
		if got, err := Decode(text); err != nil || !bytes.Equal(got, all[:n]) {
			t.Fatalf("%d bytes: %v", n, err)
		}
	}
}

func TestDecodeRefuses(t *testing.T) {
	for _, bad := range []string{
		"A",            // a lone last character
		"BB8A",         // the same, after a group
		"bb8",          // small letters are not in the alphabet
		"BB#",          // nor is #
		"GGW",          // 65,536: more than two bytes hold
		":::",          // 91,124
		"::",           // 2,024: more than one byte holds
		"U6",           // 256
		"BB8\x00",      // a hidden character
		"%69 VD92EX0Ã", // not ASCII
	} {
		if got, err := Decode(bad); !errors.Is(err, ErrBase45) {
			t.Errorf("Decode(%q) = %q, %v", bad, got, err)
		}
	}
	for _, edge := range []string{"FGW", "U5"} { // 65,535 and 255: the largest allowed
		if _, err := Decode(edge); err != nil {
			t.Errorf("Decode(%q): %v", edge, err)
		}
	}
}

func FuzzRoundTrip(f *testing.F) {
	for _, tt := range rfc {
		f.Add([]byte(tt.raw))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		if got, err := Decode(Encode(b)); err != nil || !bytes.Equal(got, b) {
			t.Fatalf("%x: %v", b, err)
		}
	})
}

// Decode never crashes, and what it accepts is written back the same way.
func FuzzDecode(f *testing.F) {
	for _, tt := range rfc {
		f.Add(tt.text)
	}
	f.Add("GGW")
	f.Fuzz(func(t *testing.T, s string) {
		b, err := Decode(s)
		if err == nil && Encode(b) != s {
			t.Fatalf("%q read as %x, written as %q", s, b, Encode(b))
		}
	})
}

// --- the code's text

// invented stands for a sealed entry: random bytes, which do not compress.
func invented(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	rand.Read(b)
	return b
}

func TestTextRoundTrip(t *testing.T) {
	for _, entry := range [][]byte{
		[]byte("x"),
		[]byte("Invented patient. Transfer from A to B."),
		invented(t, 1100), // the specs' target for a sealed entry
	} {
		text, err := Text(entry)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(text, "H1:") || strings.Trim(text[3:], alphabet) != "" {
			t.Fatalf("not QR alphanumeric: %.40q", text)
		}
		got, err := Read(text)
		if err != nil || !bytes.Equal(got, entry) {
			t.Fatalf("%d bytes: %v", len(entry), err)
		}
	}
}

// The specs' 1,100 bytes fit one code with room to spare.
func TestTargetSize(t *testing.T) {
	text, err := Text(invented(t, 1100))
	if err != nil {
		t.Fatal(err)
	}
	if len(text) > 1700 {
		t.Errorf("%d characters for 1,100 bytes", len(text))
	}
	t.Logf("1,100 sealed bytes: %d characters", len(text))
	if _, err := Text(invented(t, 3000)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("3,000 random bytes: %v", err)
	}
	if _, err := Text(nil); !errors.Is(err, ErrTooLarge) {
		t.Errorf("nothing: %v", err)
	}
}

func TestReadRefuses(t *testing.T) {
	good, err := Text([]byte("Invented patient. Transfer from A to B."))
	if err != nil {
		t.Fatal(err)
	}
	pack := func(b []byte) string {
		var buf bytes.Buffer
		w := zlib.NewWriter(&buf)
		w.Write(b)
		w.Close()
		return Prefix + Encode(buf.Bytes())
	}
	// A change that is still valid base45: the third character from the end.
	i := len(good) - 3
	changed := good[:i] + string(alphabet[(strings.IndexByte(alphabet, good[i])+1)%45]) + good[i+1:]
	for name, tt := range map[string]struct {
		text string
		want error
	}{
		"no prefix":           {good[3:], ErrNotOurs},
		"the certificate's":   {"HC1:" + good[3:], ErrNotOurs},
		"small letters":       {strings.ToLower(good), ErrNotOurs},
		"a changed character": {changed, ErrDamaged},
		"cut short":           {good[:len(good)-3], ErrDamaged},
		"not base45":          {good + "#", ErrDamaged},
		"not zlib":            {Prefix + Encode([]byte("plain text")), ErrDamaged},
		"something after":     {Prefix + mustDecodeEncode(t, good[3:]) + Encode([]byte("xx")), ErrDamaged},
		"empty inside":        {pack(nil), ErrDamaged},
		"a zip bomb":          {pack(make([]byte, MaxEntry+1)), ErrTooLarge},
		"far too long":        {Prefix + strings.Repeat("0", MaxText), ErrTooLarge},
		"nothing":             {"", ErrNotOurs},
	} {
		if got, err := Read(tt.text); !errors.Is(err, tt.want) {
			t.Errorf("%s: %q, %v (want %v)", name, got, err, tt.want)
		}
	}
	// A small code that unpacks to the most allowed is still read.
	if got, err := Read(pack(make([]byte, MaxEntry))); err != nil || len(got) != MaxEntry {
		t.Errorf("largest entry: %d bytes, %v", len(got), err)
	}
}

func mustDecodeEncode(t *testing.T, s string) string {
	t.Helper()
	b, err := Decode(s)
	if err != nil {
		t.Fatal(err)
	}
	return Encode(b)
}

func FuzzRead(f *testing.F) {
	good, _ := Text([]byte("Invented patient."))
	f.Add(good)
	f.Add("H1:")
	f.Fuzz(func(t *testing.T, s string) {
		if entry, err := Read(s); err == nil && (len(entry) == 0 || len(entry) > MaxEntry) {
			t.Fatalf("read %d bytes", len(entry))
		}
	})
}
