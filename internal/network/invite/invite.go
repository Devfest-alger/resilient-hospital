// Package invite makes and checks invitations to join the network (#180).
//
// An administrator of hospital A invites a new hospital by name. The
// invitation carries that name, an expiry 30 minutes ahead and a random
// secret, and is signed with A's key from the signed list. A's gateway keeps
// only a hash of the secret, and marks it used the first time it is redeemed,
// in one statement, so two tries at once cannot both succeed.
//
// An invitation gives nothing by itself: it lets a newcomer ask to be added
// to the list (#181), which still needs a majority of the hospitals (#178).
package invite

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/fxamacker/cbor/v2"
	_ "modernc.org/sqlite"
)

// Life is how long an invitation can be used.
const Life = 30 * time.Minute

const signContext = "resilient-hospital/invite/v1"

// maxCode bounds a code before it is decoded.
const maxCode = 1024

var (
	ErrMalformed = errors.New("invite: not an invitation")
	ErrSignature = errors.New("invite: not signed by this hospital")
	ErrExpired   = errors.New("invite: expired")
	ErrName      = errors.New("invite: made for another name")
	ErrUsed      = errors.New("invite: already used")
	ErrUnknown   = errors.New("invite: not made here")
)

// Invitation is what a code says.
type Invitation struct {
	From    string `cbor:"1,keyasint"` // the inviting hospital
	Name    string `cbor:"2,keyasint"` // the only name it admits
	Expires int64  `cbor:"3,keyasint"` // Unix seconds
	Secret  []byte `cbor:"4,keyasint"` // 32 random bytes
}

type wire struct {
	Body []byte `cbor:"1,keyasint"` // the CBOR Invitation, signed as is
	Sig  []byte `cbor:"2,keyasint"`
}

var (
	enc = func() cbor.EncMode {
		m, err := cbor.CoreDetEncOptions().EncMode()
		if err != nil {
			panic(err)
		}
		return m
	}()
	dec = func() cbor.DecMode {
		m, err := cbor.DecOptions{DupMapKey: cbor.DupMapKeyEnforcedAPF, ExtraReturnErrors: cbor.ExtraDecErrorUnknownField, MaxArrayElements: 16, MaxMapPairs: 16}.DecMode()
		if err != nil {
			panic(err)
		}
		return m
	}()
)

// Book is one gateway's invitations.
type Book struct {
	db   *sql.DB
	from string
	key  ed25519.PrivateKey
}

const schema = `
CREATE TABLE IF NOT EXISTS invitations (
	secret_hash BLOB PRIMARY KEY,
	name        TEXT NOT NULL,
	expires     INTEGER NOT NULL,
	used        INTEGER NOT NULL DEFAULT 0
) STRICT;`

// Open opens (or creates) the book of hospital from, which signs with key.
func Open(path, from string, key ed25519.PrivateKey) (*Book, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, q := range []string{"PRAGMA busy_timeout = 5000", schema} {
		if _, err := db.Exec(q); err != nil {
			db.Close()
			return nil, fmt.Errorf("invite: %w", err)
		}
	}
	return &Book{db: db, from: from, key: key}, nil
}

func (b *Book) Close() error { return b.db.Close() }

// Make writes a new invitation for name and returns its code.
func (b *Book) Make(ctx context.Context, name string, now time.Time) (string, Invitation, error) {
	if name == "" || len(name) > 64 {
		return "", Invitation{}, errors.New("invite: a name of 1 to 64 bytes")
	}
	inv := Invitation{From: b.from, Name: name, Expires: now.Add(Life).Unix(), Secret: make([]byte, 32)}
	rand.Read(inv.Secret) // never fails (crypto/rand)
	body, err := enc.Marshal(inv)
	if err != nil {
		return "", Invitation{}, err
	}
	sig, err := b.key.Sign(nil, body, &ed25519.Options{Context: signContext})
	if err != nil {
		return "", Invitation{}, err
	}
	raw, err := enc.Marshal(wire{body, sig})
	if err != nil {
		return "", Invitation{}, err
	}
	h := sha256.Sum256(inv.Secret)
	if _, err := b.db.ExecContext(ctx, `INSERT INTO invitations (secret_hash, name, expires) VALUES (?, ?, ?)`, h[:], name, inv.Expires); err != nil {
		return "", Invitation{}, err
	}
	return base64.RawURLEncoding.EncodeToString(raw), inv, nil
}

// Read checks a code's signature with this hospital's own key, and returns
// what it says. It decides nothing: Use does.
func (b *Book) Read(code string) (Invitation, error) {
	var inv Invitation
	if len(code) > maxCode {
		return inv, ErrMalformed
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(code)
	if err != nil {
		return inv, ErrMalformed
	}
	var w wire
	if err := dec.Unmarshal(raw, &w); err != nil {
		return inv, ErrMalformed
	}
	// The exact signed bytes, before reading them.
	public := b.key.Public().(ed25519.PublicKey)
	if ed25519.VerifyWithOptions(public, w.Body, w.Sig, &ed25519.Options{Context: signContext}) != nil {
		return inv, ErrSignature
	}
	if err := dec.Unmarshal(w.Body, &inv); err != nil || len(inv.Secret) != 32 {
		return Invitation{}, ErrMalformed
	}
	if inv.From != b.from {
		return Invitation{}, ErrSignature
	}
	return inv, nil
}

// Use redeems a code for name, once. Every refusal says why.
func (b *Book) Use(ctx context.Context, code, name string, now time.Time) (Invitation, error) {
	inv, err := b.Read(code)
	if err != nil {
		return inv, err
	}
	if inv.Name != name {
		return inv, ErrName
	}
	if now.Unix() >= inv.Expires {
		return inv, ErrExpired
	}
	h := sha256.Sum256(inv.Secret)
	res, err := b.db.ExecContext(ctx, `UPDATE invitations SET used = 1
		WHERE secret_hash = ? AND name = ? AND expires = ? AND used = 0`, h[:], inv.Name, inv.Expires)
	if err != nil {
		return inv, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 1 {
		return inv, err
	}
	var used int
	switch err := b.db.QueryRowContext(ctx, `SELECT used FROM invitations WHERE secret_hash = ?`, h[:]).Scan(&used); {
	case errors.Is(err, sql.ErrNoRows):
		return inv, ErrUnknown
	case err != nil:
		return inv, err
	}
	return inv, ErrUsed
}
