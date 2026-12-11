package envelope

import (
	"errors"
	"testing"
	"time"
)

func TestVerifyRefusesOddGrantNames(t *testing.T) {
	raw := seal(t, header())
	for name, grant := range map[string]string{
		"empty":     "",
		"too long":  string(make([]byte, 10_000)),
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
	i := indexOf(head, []byte("\x6acreated_at\x1a"))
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

func indexOf(b, sub []byte) int {
	for i := 0; i+len(sub) <= len(b); i++ {
		if string(b[i:i+len(sub)]) == string(sub) {
			return i
		}
	}
	return -1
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
}
