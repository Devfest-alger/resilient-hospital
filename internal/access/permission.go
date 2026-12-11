package access

import (
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/fxamacker/cbor/v2"
)

const (
	// MaxPermission is the longest a permission may last.
	MaxPermission = 30 * 24 * time.Hour

	maxPermissionBytes = 2 << 10

	// Signatures made for a permission never work for anything else.
	signContext = "resilient-hospital/permission/v1"
)

// The form of a file ID, as in an entry's header.
var fileID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Permission lets one hospital read one patient file until it expires.
type Permission struct {
	ID        string `cbor:"id"`
	Issuer    string `cbor:"issuer"` // the hospital holding the file
	Receiver  string `cbor:"receiver"`
	FileID    string `cbor:"file_id"`
	IssuedAt  int64  `cbor:"issued_at"` // Unix seconds
	ExpiresAt int64  `cbor:"expires_at"`
}

type wirePermission struct {
	Body      []byte `cbor:"p"`
	Signature []byte `cbor:"s"`
}

var encMode, decMode = modes()

func modes() (cbor.EncMode, cbor.DecMode) {
	enc, err := cbor.CoreDetEncOptions().EncMode()
	if err != nil {
		panic(err)
	}
	dec, err := cbor.DecOptions{
		DupMapKey:         cbor.DupMapKeyEnforcedAPF,
		IndefLength:       cbor.IndefLengthForbidden,
		TagsMd:            cbor.TagsForbidden,
		ExtraReturnErrors: cbor.ExtraDecErrorUnknownField,
		FieldNameMatching: cbor.FieldNameMatchingCaseSensitive,
		MaxMapPairs:       16,
		MaxNestedLevels:   4,
	}.DecMode()
	if err != nil {
		panic(err)
	}
	return enc, dec
}

// Issue makes a permission for receiver to read a file this hospital holds.
func (c *Checker) Issue(key ed25519.PrivateKey, receiver, file string, expires time.Time) ([]byte, error) {
	now := c.now()
	list := c.members()
	if list == nil || len(key) != ed25519.PrivateKeySize {
		return nil, errors.New("access: no list of members or no signing key")
	}
	if pub, ok := list.SigningKey(c.self); !ok || !pub.Equal(key.Public()) {
		return nil, errors.New("access: the signing key is not this hospital's in the list of members")
	}
	if m, ok := list.Member(receiver); !ok || m.Type != "hospital" || receiver == c.self {
		return nil, fmt.Errorf("access: %q is not another listed hospital", receiver)
	}
	if !fileID.MatchString(file) {
		return nil, errors.New("access: invalid file ID")
	}
	if !expires.After(now) || expires.Sub(now) > MaxPermission {
		return nil, fmt.Errorf("access: a permission ends in the future, within %d days", int(MaxPermission.Hours()/24))
	}
	body, err := encMode.Marshal(Permission{rand.Text(), c.self, receiver, file, now.Unix(), expires.Unix()})
	if err != nil {
		return nil, err
	}
	return signPermission(body, key)
}

func signPermission(body []byte, key ed25519.PrivateKey) ([]byte, error) {
	sig, err := key.Sign(nil, body, &ed25519.Options{Hash: crypto.Hash(0), Context: signContext})
	if err != nil {
		return nil, err
	}
	return encMode.Marshal(wirePermission{body, sig})
}

// openPermission checks the signature on the exact bytes, then reads them.
func openPermission(raw []byte, pub ed25519.PublicKey) (Permission, error) {
	var w wirePermission
	if len(raw) > maxPermissionBytes || decMode.Unmarshal(raw, &w) != nil {
		return Permission{}, errors.New("the permission is malformed")
	}
	if len(pub) != ed25519.PublicKeySize ||
		ed25519.VerifyWithOptions(pub, w.Body, w.Signature, &ed25519.Options{Context: signContext}) != nil {
		return Permission{}, errors.New("this hospital did not sign the permission")
	}
	var p Permission
	if decMode.Unmarshal(w.Body, &p) != nil {
		return Permission{}, errors.New("the permission is malformed")
	}
	return p, nil
}
