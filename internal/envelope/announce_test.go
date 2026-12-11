package envelope

import (
	"bytes"
	"errors"
	"testing"
	"time"
)

// The weekly key is signed by the hospital: a sender locks only for a key
// the receiving hospital itself announced, and only while it is announced.
func TestAnnouncedKey(t *testing.T) {
	ring, _ := newRing(t, now)
	raw, err := ring.Announce("A", hosp["A"].sign)
	if err != nil {
		t.Fatal(err)
	}
	a, key, err := VerifyAnnouncement(raw, directory{}, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if a.Hospital != "A" || !same(key, ring.Current().PublicKey()) {
		t.Fatalf("announcement %+v", a)
	}
	if a.Until-a.From != int64(KeyAnnounced/time.Second) {
		t.Errorf("announced for %d s", a.Until-a.From)
	}
	for name, at := range map[string]time.Time{
		"not yet valid": now.Add(-2 * time.Minute),
		"no longer":     now.Add(KeyAnnounced),
	} {
		if _, _, err := VerifyAnnouncement(raw, directory{}, at); !errors.Is(err, ErrExpired) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestForgedAnnouncementsAreRefused(t *testing.T) {
	ring, _ := newRing(t, now)
	pub := ring.Current().PublicKey().Bytes()
	at := now.Add(time.Hour)
	good := Announcement{Hospital: "A", Key: pub, From: now.Unix(), Until: now.Add(KeyAnnounced).Unix()}

	// B announces a key in A's name: the directory says B's key is not A's.
	forged, err := Announce(good, hosp["B"].sign)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := VerifyAnnouncement(forged, directory{}, at); !errors.Is(err, ErrSignature) {
		t.Errorf("signed by another hospital: %v", err)
	}
	unknown := good
	unknown.Hospital = "Z"
	raw, _ := Announce(unknown, hosp["B"].sign)
	if _, _, err := VerifyAnnouncement(raw, directory{}, at); !errors.Is(err, ErrSignature) {
		t.Errorf("unknown hospital: %v", err)
	}

	raw, _ = Announce(good, hosp["A"].sign)
	for i := range raw {
		changed := append([]byte(nil), raw...)
		changed[i] ^= 1
		if _, _, err := VerifyAnnouncement(changed, directory{}, at); err == nil {
			t.Fatalf("byte %d changed and still accepted", i)
		}
	}
	// An entry signature cannot pass for an announcement: each has its label.
	entry := seal(t, header())
	if _, _, err := VerifyAnnouncement(entry, directory{}, at); err == nil {
		t.Error("an entry was taken for an announcement")
	}

	for name, change := range map[string]func(*Announcement){
		"short key":    func(a *Announcement) { a.Key = a.Key[:31] },
		"too long":     func(a *Announcement) { a.Until = a.From + int64(KeyAnnounced/time.Second) + 1 },
		"ends first":   func(a *Announcement) { a.Until = a.From },
		"no hospital":  func(a *Announcement) { a.Hospital = "" },
		"odd hospital": func(a *Announcement) { a.Hospital = "../A" },
		"no start":     func(a *Announcement) { a.From, a.Until = 0, 1 },
	} {
		a := good
		a.Key = append([]byte(nil), pub...)
		change(&a)
		if _, err := Announce(a, hosp["A"].sign); err == nil {
			t.Errorf("%s: announced", name)
		}
		body, _ := encMode.Marshal(a)
		raw, err := signWith(labelAnnounce, body, a.Hospital, hosp["A"].sign, maxAnnouncement)
		if err != nil {
			continue // not even signable: nothing to send
		}
		if _, _, err := VerifyAnnouncement(raw, directory{}, at); !errors.Is(err, ErrMalformed) && !errors.Is(err, ErrSignature) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The same announcement signed under the entry label, or written the long
// way, is refused: one announcement, one set of bytes, one purpose.
func TestAnnouncementBytesAreExact(t *testing.T) {
	ring, _ := newRing(t, now)
	a := Announcement{Hospital: "A", Key: ring.Current().PublicKey().Bytes(), From: now.Unix(), Until: now.Add(KeyAnnounced).Unix()}
	at := now.Add(time.Hour)
	body, err := encMode.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	asEntry, err := signWith(labelSign, body, "A", hosp["A"].sign, maxAnnouncement)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := VerifyAnnouncement(asEntry, directory{}, at); !errors.Is(err, ErrSignature) {
		t.Errorf("signed with the entry label: %v", err)
	}
	i := bytes.Index(body, []byte("\x64from\x1a"))
	if i < 0 {
		t.Fatal("announcement changed shape")
	}
	longer := append(append(append([]byte(nil), body[:i]...), "\x64from\x1b\x00\x00\x00\x00"...), body[i+len("\x64from\x1a"):]...)
	raw, err := signWith(labelAnnounce, longer, "A", hosp["A"].sign, maxAnnouncement)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := VerifyAnnouncement(raw, directory{}, at); !errors.Is(err, ErrMalformed) {
		t.Errorf("written the long way: %v", err)
	}
	// B signs, as itself, a body that names A: B announces only its own keys.
	asB, err := signWith(labelAnnounce, body, "B", hosp["B"].sign, maxAnnouncement)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := VerifyAnnouncement(asB, directory{}, at); !errors.Is(err, ErrSignature) {
		t.Errorf("B announced a key for A: %v", err)
	}
	// Control: the exact bytes pass.
	good, _ := signWith(labelAnnounce, body, "A", hosp["A"].sign, maxAnnouncement)
	if _, _, err := VerifyAnnouncement(good, directory{}, at); err != nil {
		t.Fatal(err)
	}
}
