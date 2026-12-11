package envelope

import (
	"bytes"
	"crypto/hpke"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const day = 24 * time.Hour

func newRing(t *testing.T, at time.Time) (*Keyring, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "keys", "sealing.keys")
	k, err := CreateKeyring(path, at)
	if err != nil {
		t.Fatal(err)
	}
	return k, path
}

// sealForRing makes an entry from B that hospital A, holding ring, can read.
func sealForRing(t *testing.T, id string, ring *Keyring) *Entry {
	t.Helper()
	h := header()
	h.EntryID = id
	raw, err := Seal(h, content, map[string]hpke.PublicKey{"A": ring.Current().PublicKey()}, hosp["B"].sign)
	if err != nil {
		t.Fatal(err)
	}
	return verify(t, raw)
}

func turn(t *testing.T, ring *Keyring, at time.Time) {
	t.Helper()
	if _, err := ring.Turn(at); err != nil {
		t.Fatal(err)
	}
}

// Done when: a destroyed key cannot open an old record.
func TestADestroyedKeyCannotOpenAnOldRecord(t *testing.T) {
	ring, path := newRing(t, now)
	week1 := ring.Current()
	secret, _ := week1.Bytes()
	old := sealForRing(t, "entry-1", ring)

	turn(t, ring, now.Add(8*day))
	if c, _, err := ring.Open(old, "A", now.Add(8*day)); err != nil || !bytes.Equal(c, content) {
		t.Fatalf("before destruction the old key still opens it: %q %v", c, err)
	}
	// The goal of #20: whoever steals this week's key cannot read last week's records.
	if _, _, err := old.Open("A", ring.Current(), now.Add(8*day)); !errors.Is(err, ErrCannotOpen) {
		t.Fatalf("the new key opened an old record: %v", err)
	}

	later := now.Add(KeyAnnounced + MaxWait)
	n, err := ring.Destroy(later)
	if err != nil || n != 1 {
		t.Fatalf("destroyed %d keys, error %v", n, err)
	}
	if _, _, err := ring.Open(old, "A", later); !errors.Is(err, ErrCannotOpen) {
		t.Fatalf("a destroyed key opened an old record: %v", err)
	}
	// Nothing of it is left in the file either: a thief who copies the file
	// afterwards gets only the keys still in use.
	again, err := LoadKeyring(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := again.Open(old, "A", later); !errors.Is(err, ErrCannotOpen) {
		t.Fatalf("the reloaded keyring opened it: %v", err)
	}
	stored, _ := os.ReadFile(path)
	if bytes.Contains(stored, secret) {
		t.Fatal("the destroyed key is still in the file")
	}
}

// Done when: a message older than the limit is sealed again, not lost.
func TestAnOldMessageIsSealedAgainNotLost(t *testing.T) {
	ring, path := newRing(t, now)
	waiting := sealForRing(t, "entry-1", ring)
	other := sealForRing(t, "entry-2", ring)
	turn(t, ring, now.Add(8*day))

	later := now.Add(KeyAnnounced + MaxWait)
	again, err := ring.Reseal(waiting, "A", later)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ring.Destroy(later); err != nil {
		t.Fatal(err)
	}
	reloaded, err := LoadKeyring(path)
	if err != nil {
		t.Fatal(err)
	}
	c, err := reloaded.OpenResealed(waiting, "A", again, later)
	if err != nil || !bytes.Equal(c, content) {
		t.Fatalf("the resealed message was lost: %q %v", c, err)
	}
	// The new lock belongs to that entry only, and to A only.
	if _, err := reloaded.OpenResealed(other, "A", again, later); !errors.Is(err, ErrCannotOpen) {
		t.Errorf("opened another entry: %v", err)
	}
	if _, err := reloaded.OpenResealed(waiting, "B", again, later); !errors.Is(err, ErrCannotOpen) {
		t.Errorf("opened under another name: %v", err)
	}
	broken := bytes.Clone(again)
	broken[len(broken)-1] ^= 1
	if _, err := reloaded.OpenResealed(waiting, "A", broken, later); !errors.Is(err, ErrCannotOpen) {
		t.Errorf("a changed lock opened: %v", err)
	}
	// An entry nobody resealed is gone with its key.
	if _, _, err := reloaded.Open(other, "A", later); !errors.Is(err, ErrCannotOpen) {
		t.Errorf("an entry not resealed still opens: %v", err)
	}
}

// Reseal needs the key, so it must happen before Destroy.
func TestResealAfterDestroyFails(t *testing.T) {
	ring, _ := newRing(t, now)
	waiting := sealForRing(t, "entry-1", ring)
	turn(t, ring, now.Add(8*day))
	later := now.Add(KeyAnnounced + MaxWait)
	ring.Destroy(later)
	if _, err := ring.Reseal(waiting, "A", later); !errors.Is(err, ErrCannotOpen) {
		t.Fatal(err)
	}
}

func TestDestroyKeepsWhatAWaitingMessageMayNeed(t *testing.T) {
	ring, _ := newRing(t, now)
	turn(t, ring, now.Add(8*day))
	// A sender may seal for the first key until it is no longer announced, and
	// the message may then wait MaxWait: until then the key stays.
	if n, _ := ring.Destroy(now.Add(KeyAnnounced + MaxWait - time.Second)); n != 0 {
		t.Fatalf("destroyed %d keys too early", n)
	}
	// The key in use is never destroyed, however old.
	alone, _ := newRing(t, now)
	if n, _ := alone.Destroy(now.Add(365 * day)); n != 0 || alone.Current() == nil {
		t.Fatalf("destroyed the current key (%d)", n)
	}
}

func TestTurnMakesANewKeyEachWeek(t *testing.T) {
	ring, path := newRing(t, now)
	first := ring.Current()
	if made, _ := ring.Turn(now.Add(KeyLifetime - time.Second)); made || !same(ring.Current().PublicKey(), first.PublicKey()) {
		t.Fatal("turned before a week")
	}
	if made, _ := ring.Turn(now.Add(KeyLifetime)); !made || same(ring.Current().PublicKey(), first.PublicKey()) {
		t.Fatal("no new key after a week")
	}
	again, err := LoadKeyring(path)
	if err != nil {
		t.Fatal(err)
	}
	if !same(again.Current().PublicKey(), ring.Current().PublicKey()) {
		t.Fatal("the new key was not saved")
	}
	// A clock set back never brings an older key back.
	if made, _ := ring.Turn(now); made || !same(ring.Current().PublicKey(), again.Current().PublicKey()) {
		t.Fatal("a clock set back changed the key")
	}
}

func TestKeyringFile(t *testing.T) {
	_, path := newRing(t, now)
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v", st.Mode())
	}
	if _, err := CreateKeyring(path, now); err == nil {
		t.Error("replaced an existing keyring")
	}
	for name, data := range map[string][]byte{
		"empty":       {},
		"not CBOR":    []byte("not cbor"),
		"no keys":     {0x80},
		"short key":   {0x81, 0xa2, 0x61, 'c', 0x01, 0x61, 's', 0x41, 0x00},
		"extra field": {0x81, 0xa3, 0x61, 'c', 0x01, 0x61, 's', 0x40, 0x61, 'z', 0x01},
	} {
		bad := filepath.Join(t.TempDir(), "bad.keys")
		os.WriteFile(bad, data, 0o600)
		if _, err := LoadKeyring(bad); err == nil {
			t.Errorf("%s: loaded", name)
		}
	}
	// Keys must stay private: a keyring others can read is refused.
	open := filepath.Join(t.TempDir(), "open.keys")
	stored, _ := os.ReadFile(path)
	os.WriteFile(open, stored, 0o644)
	if _, err := LoadKeyring(open); err == nil {
		t.Error("loaded a keyring readable by others")
	}
}

func same(a, b hpke.PublicKey) bool { return bytes.Equal(a.Bytes(), b.Bytes()) }
