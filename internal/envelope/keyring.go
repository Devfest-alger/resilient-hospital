package envelope

import (
	"crypto/hpke"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	// KeyLifetime is how long a sealing key is the one in use: a new key
	// each week, so one stolen key opens one week of records, not all of them.
	KeyLifetime = 7 * 24 * time.Hour
	// KeyAnnounced is how long senders may lock for a key once it is made. It
	// is longer than KeyLifetime, so a hospital cut off for a week can still
	// seal for the receiver's last key it heard of.
	KeyAnnounced = 2 * KeyLifetime
	// MaxWait is the longest a message may wait to be read. A key is kept
	// for it after its last announced day, then destroyed. A waiting message
	// that needs a key due for destruction is sealed again with Reseal first.
	MaxWait = 30 * 24 * time.Hour

	maxKeys = 16 // KeyAnnounced+MaxWait holds 7 weekly keys: room to spare
)

// Keyring holds a hospital's private sealing keys, newest last. It lives in
// its own file, apart from the database, and is backed up apart from it: a
// stolen database backup then opens nothing.
type Keyring struct {
	path string
	keys []ringKey
}

type ringKey struct {
	Created int64  `cbor:"c"` // Unix seconds
	Secret  []byte `cbor:"s"` // X25519 private key
}

// CreateKeyring makes a keyring with its first key. It never replaces an
// existing file: losing every key by running setup twice must be impossible.
func CreateKeyring(path string, now time.Time) (*Keyring, error) {
	k := &Keyring{path: path}
	if err := k.add(now); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	data, err := encMode.Marshal(k.keys)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	_, err = f.Write(data)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return nil, err
	}
	return k, nil
}

// LoadKeyring reads a keyring. A file others can read is refused: the keys
// in it open every record of the last weeks.
func LoadKeyring(path string) (*Keyring, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("envelope: %s is readable by others", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	k := &Keyring{path: path}
	if err := decMode.Unmarshal(data, &k.keys); err != nil || len(k.keys) == 0 || len(k.keys) > maxKeys {
		return nil, fmt.Errorf("envelope: %s is not a keyring", path)
	}
	for _, rk := range k.keys {
		if _, err := KEM().NewPrivateKey(rk.Secret); err != nil || rk.Created <= 0 {
			return nil, fmt.Errorf("envelope: %s holds an invalid key", path)
		}
	}
	return k, nil
}

func (k *Keyring) add(now time.Time) error {
	if len(k.keys) >= maxKeys {
		return errors.New("envelope: too many sealing keys: destroy old ones first")
	}
	key, err := KEM().GenerateKey()
	if err != nil {
		return err
	}
	secret, err := key.Bytes()
	if err != nil {
		return err
	}
	k.keys = append(k.keys, ringKey{Created: now.Unix(), Secret: secret})
	return nil
}

func (k *Keyring) private(i int) hpke.PrivateKey {
	key, err := KEM().NewPrivateKey(k.keys[i].Secret)
	if err != nil {
		panic(err) // checked when loaded or made
	}
	return key
}

// Current is the key to announce and to reseal for.
func (k *Keyring) Current() hpke.PrivateKey { return k.private(len(k.keys) - 1) }

// Turn makes a new key once the current one is a week old, and saves it.
// It reports whether it made one.
func (k *Keyring) Turn(now time.Time) (bool, error) {
	if now.Unix() < k.keys[len(k.keys)-1].Created+int64(KeyLifetime/time.Second) {
		return false, nil
	}
	if err := k.add(now); err != nil {
		return false, err
	}
	if err := k.save(); err != nil {
		k.keys = k.keys[:len(k.keys)-1]
		return false, err
	}
	return true, nil
}

// Destroy removes every key past its last announced day and MaxWait, and
// rewrites the file without them. The current key is never destroyed. Reseal
// the messages still waiting for a key before this removes it.
func (k *Keyring) Destroy(now time.Time) (int, error) {
	keep := make([]ringKey, 0, len(k.keys))
	limit := int64((KeyAnnounced + MaxWait) / time.Second)
	for i, rk := range k.keys {
		if i == len(k.keys)-1 || now.Unix() < rk.Created+limit {
			keep = append(keep, rk)
		}
	}
	gone := len(k.keys) - len(keep)
	if gone == 0 {
		return 0, nil
	}
	old := k.keys
	k.keys = keep
	if err := k.save(); err != nil {
		k.keys = old
		return 0, err
	}
	for _, rk := range old[:gone] { // the oldest come first
		clear(rk.Secret)
	}
	return gone, nil
}

// save replaces the file in one step, so a crash leaves the old keyring or
// the new one, never half of one.
func (k *Keyring) save() error {
	data, err := encMode.Marshal(k.keys)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(k.path), ".keyring-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // fails harmlessly once renamed
	_, err = tmp.Write(data)
	if err := errors.Join(err, tmp.Chmod(0o600), tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), k.path)
}

// Open reads an entry locked for name with any key still in the keyring.
func (k *Keyring) Open(e *Entry, name string, now time.Time) ([]byte, EntryKey, error) {
	for i := len(k.keys) - 1; i >= 0; i-- {
		content, key, err := e.Open(name, k.private(i), now)
		if !errors.Is(err, ErrCannotOpen) {
			return content, key, err
		}
	}
	return nil, EntryKey{}, ErrCannotOpen
}

// Reseal locks the key of an entry still waiting to be read under the
// current key, so it survives the destruction of the key it was sealed for.
// The entry itself, signed by its author, is not changed: keep the result
// next to it and read both with OpenResealed.
func (k *Keyring) Reseal(e *Entry, name string, now time.Time) ([]byte, error) {
	_, key, err := k.Open(e, name, now)
	if err != nil {
		return nil, err
	}
	return hpke.Seal(k.Current().PublicKey(), hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), bind(labelResealed, name, e.payload.Header), key[:])
}

// OpenResealed reads an entry through the lock Reseal made for it.
func (k *Keyring) OpenResealed(e *Entry, name string, resealed []byte, now time.Time) ([]byte, error) {
	for i := len(k.keys) - 1; i >= 0; i-- {
		key, err := hpke.Open(k.private(i), hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), bind(labelResealed, name, e.payload.Header), resealed)
		if err == nil && len(key) == len(EntryKey{}) {
			return e.OpenWithKey(EntryKey(key), now)
		}
	}
	return nil, ErrCannotOpen
}
