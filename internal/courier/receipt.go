package courier

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"fmt"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
)

// MaxReceipt is the largest signed receipt, checked before anything is
// decoded.
const MaxReceipt = 4 << 10

// Receipt says that the hospital called Destination took in the bundle
// BundleID that Sender made. Destination signs it, with envelope's signing
// code under the receipt's own label, and it travels back the way the bundle
// came.
type Receipt struct {
	Version     int    `cbor:"version"`
	BundleID    string `cbor:"bundle_id"`
	Sender      string `cbor:"sender"`      // made the bundle, and gets this receipt
	Destination string `cbor:"destination"` // took the bundle in, and signs this receipt
	SHA256      []byte `cbor:"sha256"`      // of the signed bundle, exactly as it arrived
	Received    int64  `cbor:"received"`    // Unix seconds
}

func (r Receipt) validate() error {
	if r.Version != Version {
		return fmt.Errorf("version %d is not supported", r.Version)
	}
	for name, id := range map[string]string{"bundle_id": r.BundleID, "sender": r.Sender, "destination": r.Destination} {
		if !identifier.MatchString(id) {
			return fmt.Errorf("%s is not a valid identifier", name)
		}
	}
	if r.Sender == r.Destination {
		return errors.New("a hospital does not send to itself")
	}
	if len(r.SHA256) != 32 {
		return errors.New("sha256 must be 32 bytes")
	}
	if r.Received <= 0 {
		return errors.New("received is required")
	}
	return nil
}

// signReceipt signs r in the name of r.Destination, whose signing key signer
// is.
func signReceipt(r Receipt, signer ed25519.PrivateKey) ([]byte, error) {
	if err := r.validate(); err != nil {
		return nil, fmt.Errorf("courier: %w", err)
	}
	body, err := encMode.Marshal(r)
	if err != nil {
		return nil, err
	}
	return envelope.SignReceipt(body, r.Destination, signer, MaxReceipt)
}

// readReceipt checks a receipt's signature against the signed list, then
// decodes it strictly. It returns the reason it is refused, or "".
func readReceipt(raw []byte, dir envelope.Directory) (Receipt, string) {
	var r Receipt
	if len(raw) == 0 {
		return r, "empty receipt"
	}
	if len(raw) > MaxReceipt {
		return r, fmt.Sprintf("receipt too large: %d bytes, the limit is %d", len(raw), MaxReceipt)
	}
	body, signer, err := envelope.VerifyReceipt(raw, dir, MaxReceipt)
	switch {
	case errors.Is(err, envelope.ErrSignature):
		return r, "receipt: bad signature, or the signer is not a hospital in the list"
	case err != nil:
		return r, "malformed: not a signed receipt"
	}
	if err := decMode.Unmarshal(body, &r); err != nil {
		return Receipt{}, "malformed receipt from " + signer
	}
	if err := r.validate(); err != nil {
		return Receipt{}, "malformed receipt from " + signer
	}
	if again, err := encMode.Marshal(r); err != nil || !bytes.Equal(again, body) {
		return Receipt{}, "malformed receipt from " + signer + ": not written the one allowed way"
	}
	if r.Destination != signer {
		return r, fmt.Sprintf("receipt signed by %s but names %s as destination", signer, r.Destination)
	}
	return r, ""
}
