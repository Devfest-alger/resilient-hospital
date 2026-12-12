package envelope

import (
	"bytes"
	"crypto/ed25519"
	"errors"
)

// labelBundle keeps a courier bundle's signature from passing for an entry or
// an announcement, and the reverse.
const labelBundle = "resilient-hospital/courier-bundle/v1/sign"

// labelReceipt keeps a courier receipt's signature from passing for a bundle,
// an entry or an announcement, and the reverse.
const labelReceipt = "resilient-hospital/courier-receipt/v1/sign"

// SignBundle signs the body of a courier bundle in the name of hospital, with
// the same code that signs entries. internal/courier owns the body's format.
// A signed bundle over limit bytes is refused.
func SignBundle(body []byte, hospital string, key ed25519.PrivateKey, limit int) ([]byte, error) {
	if !identifier.MatchString(hospital) || len(key) != ed25519.PrivateKeySize {
		return nil, errors.New("envelope: invalid bundle signer")
	}
	return signWith(labelBundle, body, hospital, key, limit)
}

// VerifyBundle checks a bundle made by SignBundle against the signing key the
// directory lists for its signer. It returns the signed body, not yet decoded,
// and who signed it. The caller must check the body names the same hospital.
func VerifyBundle(raw []byte, dir Directory, limit int) (body []byte, signer string, err error) {
	return verifySigned(labelBundle, bytes.Clone(raw), dir, limit)
}

// SignReceipt signs the body of a courier receipt in the name of hospital,
// the one that received the bundle. internal/courier owns the body's format.
func SignReceipt(body []byte, hospital string, key ed25519.PrivateKey, limit int) ([]byte, error) {
	if !identifier.MatchString(hospital) || len(key) != ed25519.PrivateKeySize {
		return nil, errors.New("envelope: invalid receipt signer")
	}
	return signWith(labelReceipt, body, hospital, key, limit)
}

// VerifyReceipt checks a receipt made by SignReceipt against the signing key
// the directory lists for its signer. It returns the signed body, not yet
// decoded, and who signed it.
func VerifyReceipt(raw []byte, dir Directory, limit int) (body []byte, signer string, err error) {
	return verifySigned(labelReceipt, bytes.Clone(raw), dir, limit)
}
