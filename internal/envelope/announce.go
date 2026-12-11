package envelope

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hpke"
	"errors"
	"fmt"
	"time"
)

const maxAnnouncement = 512

// Announcement says which key a hospital receives records with, and until
// when senders may lock for it. The hospital signs it with the key the
// signed directory lists for it, so nobody else can announce a key in its
// name.
type Announcement struct {
	Hospital string `cbor:"hospital"`
	Key      []byte `cbor:"key"`   // X25519 public key
	From     int64  `cbor:"from"`  // Unix seconds
	Until    int64  `cbor:"until"` // senders stop locking for it here
}

func (a Announcement) validate() error {
	if !identifier.MatchString(a.Hospital) {
		return errors.New("hospital is not a valid identifier")
	}
	if _, err := KEM().NewPublicKey(a.Key); err != nil {
		return errors.New("key is not an X25519 public key")
	}
	if a.From <= 0 || a.Until <= a.From {
		return errors.New("until must come after from")
	}
	if a.Until-a.From > int64(KeyAnnounced/time.Second) {
		return errors.New("announced for too long")
	}
	return nil
}

// Announce signs an announcement.
func Announce(a Announcement, signer ed25519.PrivateKey) ([]byte, error) {
	if err := a.validate(); err != nil {
		return nil, fmt.Errorf("envelope: %w", err)
	}
	if len(signer) != ed25519.PrivateKeySize {
		return nil, errors.New("envelope: invalid signing key")
	}
	body, err := encMode.Marshal(a)
	if err != nil {
		return nil, err
	}
	return signWith(labelAnnounce, body, a.Hospital, signer, maxAnnouncement)
}

// Announce signs the announcement of the current key, for KeyAnnounced from
// the day it was made.
func (k *Keyring) Announce(hospital string, signer ed25519.PrivateKey) ([]byte, error) {
	rk := k.keys[len(k.keys)-1]
	return Announce(Announcement{
		Hospital: hospital,
		Key:      k.Current().PublicKey().Bytes(),
		From:     rk.Created,
		Until:    rk.Created + int64(KeyAnnounced/time.Second),
	}, signer)
}

// VerifyAnnouncement checks who signed an announcement and that it holds at
// now. Lock for the key it returns only while it does.
func VerifyAnnouncement(raw []byte, dir Directory, now time.Time) (Announcement, hpke.PublicKey, error) {
	raw = bytes.Clone(raw)
	body, kid, err := verifySigned(labelAnnounce, raw, dir, maxAnnouncement)
	if err != nil {
		return Announcement{}, nil, err
	}
	var a Announcement
	if err := decMode.Unmarshal(body, &a); err != nil || a.validate() != nil {
		return Announcement{}, nil, ErrMalformed
	}
	if a.Hospital != kid {
		return Announcement{}, nil, ErrSignature // a hospital announces only its own keys
	}
	if again, err := encMode.Marshal(a); err != nil || !bytes.Equal(again, body) {
		return Announcement{}, nil, ErrMalformed
	}
	if now.Unix() < a.From || now.Unix() >= a.Until {
		return Announcement{}, nil, ErrExpired
	}
	key, err := KEM().NewPublicKey(a.Key)
	if err != nil {
		return Announcement{}, nil, ErrMalformed
	}
	return a, key, nil
}
