package envelope

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestVerifyRefusesOddGrantNames(t *testing.T) {
	raw := seal(t, header())
	for name, grant := range map[string]string{
		"empty":     "",
		"too long":  strings.Repeat("a", 65), // one more than allowed
		"odd chars": "../x y",
	} {
		change := func(_ *Header, p *payload) { p.Grants[grant] = p.Grants["A"] }
		if _, err := Verify(rebuild(t, raw, "B", hosp["B"].sign, change), directory{}); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestVerifyRefusesNonCanonicalBytes(t *testing.T) {
	raw := seal(t, header())
	e := verify(t, raw)

	// The same header with created_at written in a longer form (0x1b, 8 bytes).
	head := append([]byte(nil), e.payload.Header...)
	i := bytes.Index(head, []byte("\x6acreated_at\x1a"))
	if i < 0 {
		t.Fatal("test vector changed shape")
	}
	longer := append([]byte(nil), head[:i]...)
	longer = append(longer, "\x6acreated_at\x1b\x00\x00\x00\x00"...)
	longer = append(longer, head[i+len("\x6acreated_at\x1a"):]...)
	p := e.payload
	p.Header = longer
	body, err := encMode.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := sign(body, "B", hosp["B"].sign)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(signed, directory{}); !errors.Is(err, ErrMalformed) {
		t.Errorf("non-shortest integer in header: %v", err)
	}
}

// The same payload with its parts in another order, and with a longer length.
func TestVerifyRefusesNonCanonicalPayload(t *testing.T) {
	raw := seal(t, header())
	p := verify(t, raw).payload
	var part [3][]byte
	for i, v := range []any{p.Content, p.Grants, p.Header} {
		b, err := encMode.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		part[i] = b
	}
	build := func(start []byte, order ...int) []byte {
		out := bytes.Clone(start)
		for _, i := range order {
			out = append(append(out, 0x61, "cgh"[i]), part[i]...)
		}
		return out
	}
	for name, tt := range map[string]struct {
		body []byte
		ok   bool
	}{
		"as Seal writes it": {build([]byte{0xa3}, 0, 1, 2), true}, // or the others prove nothing
		"another order":     {build([]byte{0xa3}, 2, 1, 0), false},
		"longer map length": {build([]byte{0xb8, 3}, 0, 1, 2), false},
	} {
		signed, err := sign(tt.body, "B", hosp["B"].sign)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Verify(signed, directory{}); (err == nil) != tt.ok || (err != nil && !errors.Is(err, ErrMalformed)) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestExpiredWithoutOpen(t *testing.T) {
	h := header()
	h.ExpiresAt = now.Unix() + 10
	e := verify(t, seal(t, h))
	if e.Expired(now) {
		t.Error("not yet expired")
	}
	if !e.Expired(now.Add(10 * time.Second)) {
		t.Error("expired entry reported as valid")
	}
	if verify(t, seal(t, header())).Expired(now.AddDate(100, 0, 0)) {
		t.Error("an entry without an expiry expired")
	}
}
