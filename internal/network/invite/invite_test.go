package invite

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Invented keys, from public labels. Never use them outside tests.
func key(label string) ed25519.PrivateKey {
	s := sha256.Sum256([]byte("test invite " + label))
	return ed25519.NewKeyFromSeed(s[:])
}

func book(t *testing.T, from string) *Book {
	t.Helper()
	b, err := Open(filepath.Join(t.TempDir(), "invitations.db"), from, key(from))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

var start = time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

// #180: an expired invitation, a reused one, or one for another name is
// refused; the right name, in time, the first time, is accepted.
func TestAnInvitationIsUsedOnceByItsNameInTime(t *testing.T) {
	b := book(t, "A")
	code, inv, err := b.Make(t.Context(), "D", start)
	if err != nil {
		t.Fatal(err)
	}
	if inv.Expires != start.Add(30*time.Minute).Unix() || len(code) > 300 {
		t.Fatalf("expires %d, code of %d characters", inv.Expires, len(code))
	}
	if _, err := b.Use(t.Context(), code, "E", start); !errors.Is(err, ErrName) {
		t.Fatalf("another name: %v", err)
	}
	if _, err := b.Use(t.Context(), code, "D", start.Add(30*time.Minute)); !errors.Is(err, ErrExpired) {
		t.Fatalf("expired: %v", err)
	}
	if _, err := b.Use(t.Context(), code, "D", start.Add(29*time.Minute)); err != nil {
		t.Fatalf("the right one: %v", err)
	}
	if _, err := b.Use(t.Context(), code, "D", start.Add(29*time.Minute)); !errors.Is(err, ErrUsed) {
		t.Fatalf("reused: %v", err)
	}
}

// Two tries at once: exactly one succeeds.
func TestTwoTriesAtOnceOneWins(t *testing.T) {
	b := book(t, "A")
	code, _, err := b.Make(t.Context(), "D", start)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 20)
	for range 20 {
		wg.Go(func() { _, err := b.Use(t.Context(), code, "D", start); results <- err })
	}
	wg.Wait()
	close(results)
	won := 0
	for err := range results {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, ErrUsed):
			t.Errorf("unexpected: %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("%d tries won", won)
	}
}

// A code from another hospital, a changed byte, a forged one, or one that was
// never stored here, is refused.
func TestForgedInvitationsAreRefused(t *testing.T) {
	a, b := book(t, "A"), book(t, "B")
	code, _, err := b.Make(t.Context(), "D", start)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Use(t.Context(), code, "D", start); !errors.Is(err, ErrSignature) {
		t.Fatalf("B's code at A: %v", err)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(code)
	for i := range raw {
		changed := append([]byte(nil), raw...)
		changed[i] ^= 1
		if _, err := b.Use(t.Context(), base64.RawURLEncoding.EncodeToString(changed), "D", start); err == nil {
			t.Fatalf("byte %d changed: accepted", i)
		}
	}
	// Signed with A's key, but A's book has no record of it: a copy of
	// A's key elsewhere, or a book that lost its file.
	other := book(t, "A")
	stray, _, err := other.Make(t.Context(), "D", start)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Use(t.Context(), stray, "D", start); !errors.Is(err, ErrUnknown) {
		t.Fatalf("never stored here: %v", err)
	}
	for _, bad := range []string{"", "!!!", string(make([]byte, 2000))} {
		if _, err := a.Use(t.Context(), bad, "D", start); !errors.Is(err, ErrMalformed) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// A code signed with A's key but naming another hospital as its author is
// refused: a key shared by mistake does not let one hospital speak for another.
func TestTheAuthorMustBeThisHospital(t *testing.T) {
	a := book(t, "A")
	shared, err := Open(filepath.Join(t.TempDir(), "x.db"), "B", key("A"))
	if err != nil {
		t.Fatal(err)
	}
	defer shared.Close()
	code, _, err := shared.Make(t.Context(), "D", start)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Use(t.Context(), code, "D", start); !errors.Is(err, ErrSignature) {
		t.Fatalf("B's name with A's key: %v", err)
	}
}
