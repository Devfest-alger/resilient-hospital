package envelope

import (
	"bytes"
	"crypto/ed25519"
	"errors"
)

// labelPartner keeps a partner's signature from passing for an entry, a
// bundle or an announcement, and the reverse.
const labelPartner = "resilient-hospital/partner-result/v1/sign"

// SignPartner signs the body of a partner's message (issue #51) in the name
// of partner, with the same code that signs entries. internal/network/partner
// owns the body's format.
func SignPartner(body []byte, partner string, key ed25519.PrivateKey, limit int) ([]byte, error) {
	if !identifier.MatchString(partner) || len(key) != ed25519.PrivateKeySize {
		return nil, errors.New("envelope: invalid partner signer")
	}
	return signWith(labelPartner, body, partner, key, limit)
}

// VerifyPartner checks a message made by SignPartner against the key dir
// gives its signer. dir must list partners only, from the signed list. It
// returns the signed body, not yet decoded, and who signed it.
func VerifyPartner(raw []byte, dir Directory, limit int) (body []byte, signer string, err error) {
	return verifySigned(labelPartner, bytes.Clone(raw), dir, limit)
}
