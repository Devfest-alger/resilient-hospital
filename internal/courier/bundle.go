// Package courier carries sealed entries between hospitals on a device that
// can neither read nor change them: a USB stick, a phone, a person.
//
// A bundle is a COSE_Sign1 message signed by the sending hospital with
// envelope's signing code, under its own label. Its payload is CBOR:
//
//	h  the header: bundle ID, sender, destination, created, expires, copies
//	e  the entries, each exactly as its author sealed it
//
// On arrival the checks run in this order, and the first that fails stops
// the rest: size, signature by a hospital in the signed list, the header
// (sender is the signer, destination is this hospital), expiry, Seen (replay),
// every entry through envelope.Verify, and only then the waiting area. The
// sender hears ErrRejected and nothing more; the reason goes to the local
// audit. See docs/courier.md.
package courier

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/fxamacker/cbor/v2"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/quarantine"
)

const (
	// Version is the bundle format this package writes and accepts.
	Version = 1
	// MaxBundle is the largest signed bundle, checked before anything is
	// decoded.
	MaxBundle = 16 << 20
	// MaxEntries is the most entries one bundle carries.
	MaxEntries = 128
	// MaxCopies is the most devices a sender may put one bundle on.
	MaxCopies = 8
	// MaxLifetime is the longest a bundle may travel: as long as a message
	// may wait to be read (envelope.MaxWait).
	MaxLifetime = envelope.MaxWait
	// clockSkew is how far ahead of this hospital's clock a bundle may say
	// it was made.
	clockSkew = 10 * time.Minute
)

// ErrRejected is the only answer a refused bundle gets. The reason is in the
// local audit, never sent back: a courier or a stranger learns nothing about
// which check stopped it.
var ErrRejected = errors.New("courier: rejected")

var identifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Header says who sent a bundle, to whom, and for how long it holds.
type Header struct {
	Version       int    `cbor:"version"`
	BundleID      string `cbor:"bundle_id"`
	MessageID     string `cbor:"message_id"` // unique ID for DTN deduplication
	Sender        string `cbor:"sender"`     // the hospital that signs the bundle
	Destination   string `cbor:"destination"` // the only hospital that takes it in
	Created       int64  `cbor:"created"`    // Unix seconds
	Expires       int64  `cbor:"expires"`    // Unix seconds
	Copies        int    `cbor:"copies"`     // devices the sender put it on; the first to arrive is taken
}

func (h Header) validate() error {
	if h.Version != Version {
		return fmt.Errorf("version %d is not supported", h.Version)
	}
	if !identifier.MatchString(h.BundleID) {
		return fmt.Errorf("bundle_id is not a valid identifier")
	}
	if h.MessageID != "" && !identifier.MatchString(h.MessageID) {
		return fmt.Errorf("message_id is not a valid identifier")
	}
	if !identifier.MatchString(h.Sender) {
		return fmt.Errorf("sender is not a valid identifier")
	}
	if !identifier.MatchString(h.Destination) {
		return fmt.Errorf("destination is not a valid identifier")
	}
	if h.Sender == h.Destination {
		return errors.New("a hospital does not send to itself")
	}
	if h.Created <= 0 || h.Expires <= h.Created {
		return errors.New("expires must come after created")
	}
	if h.Expires-h.Created > int64(MaxLifetime/time.Second) {
		return errors.New("lives too long")
	}
	if h.Copies < 1 || h.Copies > MaxCopies {
		return fmt.Errorf("copies must be 1 to %d", MaxCopies)
	}
	return nil
}

type wire struct {
	Header  Header   `cbor:"h"`
	Entries [][]byte `cbor:"e"`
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
		MaxArrayElements:  MaxEntries,
		MaxMapPairs:       16,
		MaxNestedLevels:   4,
	}.DecMode()
	if err != nil {
		panic(err)
	}
	return enc, dec
}

// Seal signs a bundle of entries, each the bytes envelope.Seal returned, in
// the name of h.Sender, whose signing key signer is.
func Seal(h Header, entries [][]byte, signer ed25519.PrivateKey) ([]byte, error) {
	if err := h.validate(); err != nil {
		return nil, fmt.Errorf("courier: %w", err)
	}
	if len(entries) == 0 || len(entries) > MaxEntries {
		return nil, fmt.Errorf("courier: needs 1 to %d entries", MaxEntries)
	}
	for _, e := range entries {
		if len(e) == 0 {
			return nil, errors.New("courier: empty entry")
		}
	}
	body, err := encMode.Marshal(wire{h, entries})
	if err != nil {
		return nil, err
	}
	raw, err := envelope.SignBundle(body, h.Sender, signer, MaxBundle)
	if err != nil {
		return nil, fmt.Errorf("courier: %w", err)
	}
	return raw, nil
}

// Seen remembers the bundles already taken in, by sender and bundle ID. Add
// reports true the first time only. A bundle may be forgotten once expired:
// an expired bundle is refused before Seen is asked.
type Seen interface {
	Add(sender, bundleID string, expires, now time.Time) (first bool, err error)
}

// MemorySeen keeps Seen in memory. It is lost on restart: the gateway uses
// StoreSeen instead (#112).
type MemorySeen struct {
	mu   sync.Mutex
	seen map[[2]string]int64 // expiry, Unix seconds
}

func (s *MemorySeen) Add(sender, bundleID string, expires, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, exp := range s.seen {
		if exp <= now.Unix() {
			delete(s.seen, k)
		}
	}
	k := [2]string{sender, bundleID}
	if _, ok := s.seen[k]; ok {
		return false, nil
	}
	if s.seen == nil {
		s.seen = map[[2]string]int64{}
	}
	s.seen[k] = expires.Unix()
	return true, nil
}

// Holder is the waiting area: *quarantine.Store.
type Holder interface {
	Hold(ctx context.Context, in quarantine.Incoming) error
}

// Recorder is the local audit: *audit.Log.
type Recorder interface {
	Append(ctx context.Context, r audit.Record) (audit.Line, error)
}

// Receiver takes bundles in for the hospital called Self.
type Receiver struct {
	Self       string
	Directory  envelope.Directory // the signed list of hospitals
	Seen       Seen
	Quarantine Holder
	Audit      Recorder
	Now        func() time.Time
	// Signer is Self's signing key. Accept needs it to sign the receipt;
	// Receive does not.
	Signer ed25519.PrivateKey
}

// Receive checks a bundle and puts its entries in the waiting area, where a
// person must still accept each one. It returns nil or ErrRejected, nothing
// else: any error is a refusal.
func (r *Receiver) Receive(ctx context.Context, raw []byte) error {
	_, err := r.receive(ctx, raw)
	return err
}

// Accept does what Receive does, then signs a receipt for the sender: "this
// hospital took in bundle X". The receipt goes back the way the bundle came.
// Seen must be a StoreSeen: it keeps the receipt, so a device that lost it
// and brings the same bundle again gets the same receipt, and nothing is
// taken in twice. Without the signing key the signed list gives this
// hospital, nothing is taken in.
func (r *Receiver) Accept(ctx context.Context, raw []byte) (receipt []byte, err error) {
	store, ok := r.Seen.(*StoreSeen)
	if !ok || len(r.Signer) != ed25519.PrivateKeySize || r.Directory == nil || r.Now == nil {
		return nil, ErrRejected
	}
	key, ok := r.Directory.SigningKey(r.Self)
	if !ok || !bytes.Equal(key, r.Signer.Public().(ed25519.PublicKey)) {
		return nil, ErrRejected
	}
	sum := sha256.Sum256(raw)
	// A receipt already signed is given again only for the exact bytes, still
	// signed by a hospital in the signed list as it is now, before they expire.
	if len(raw) <= MaxBundle {
		if _, _, err := envelope.VerifyBundle(raw, r.Directory, MaxBundle); err == nil {
			saved, err := store.receipt(ctx, sum[:], r.Now())
			if err != nil {
				return nil, ErrRejected
			}
			if saved != nil {
				got, why := readReceipt(saved, r.Directory)
				if why != "" || got.Destination != r.Self || !bytes.Equal(got.SHA256, sum[:]) {
					return nil, ErrRejected
				}
				return saved, nil
			}
		}
	}
	attempt := *r
	attempt.Seen = &acceptSeen{store: store, sum: sum[:]}
	h, err := attempt.receive(ctx, raw)
	if err != nil {
		return nil, err
	}
	receipt, err = signReceipt(Receipt{Version: Version, BundleID: h.BundleID, Sender: h.Sender, Destination: r.Self,
		SHA256: sum[:], Received: r.Now().Unix()}, r.Signer)
	if err == nil {
		err = store.saveReceipt(ctx, h.Sender, h.BundleID, sum[:], receipt)
	}
	if err != nil {
		r.record(ctx, h, audit.Denied, fmt.Sprintf("bundle %s: taken in, but no receipt could be kept: %v", h.BundleID, err))
		return nil, ErrRejected
	}
	return receipt, nil
}

func (r *Receiver) receive(ctx context.Context, raw []byte) (Header, error) {
	if r.Directory == nil || r.Seen == nil || r.Quarantine == nil || r.Audit == nil || r.Now == nil {
		return Header{}, ErrRejected
	}
	h, held, why := r.check(raw, r.Now())
	if why != "" {
		r.record(ctx, h, audit.Denied, why)
		return Header{}, ErrRejected
	}
	// Audit first: entries nobody can see arriving are not taken in.
	if err := r.record(ctx, h, audit.Allowed, fmt.Sprintf("bundle %s: %d entries taken in", h.BundleID, len(held))); err != nil {
		return Header{}, ErrRejected
	}
	for i, in := range held {
		if err := r.Quarantine.Hold(ctx, in); err != nil {
			r.record(ctx, h, audit.Denied, fmt.Sprintf("bundle %s: entry %d could not be held: %v", h.BundleID, i, err))
			return Header{}, ErrRejected
		}
	}
	return h, nil
}

// check runs every check in order. It returns the reason of the first that
// fails, or the entries to hold. h is set once the signature held.
func (r *Receiver) check(raw []byte, now time.Time) (h Header, held []quarantine.Incoming, why string) {
	// 1. Size, on the exact bytes received, before anything is decoded.
	if len(raw) == 0 {
		return h, nil, "empty bundle"
	}
	if len(raw) > MaxBundle {
		return h, nil, fmt.Sprintf("too large: %d bytes, the limit is %d", len(raw), MaxBundle)
	}

	// 2. Signature by a hospital in the signed list, over the exact bytes.
	body, signer, err := envelope.VerifyBundle(raw, r.Directory, MaxBundle)
	switch {
	case errors.Is(err, envelope.ErrSignature):
		return h, nil, "bad signature, or the signer is not a hospital in the list"
	case err != nil:
		return h, nil, "malformed: not a signed bundle"
	}

	// Signed. Only now decode what it says.
	var w wire
	if err := decMode.Unmarshal(body, &w); err != nil {
		return h, nil, "malformed bundle from " + signer
	}
	if err := w.Header.validate(); err != nil || len(w.Entries) == 0 {
		return h, nil, "malformed bundle header from " + signer
	}
	// One bundle, one set of bytes.
	if again, err := encMode.Marshal(w); err != nil || !bytes.Equal(again, body) {
		return h, nil, "malformed bundle from " + signer + ": not written the one allowed way"
	}
	if w.Header.Sender != signer {
		return h, nil, fmt.Sprintf("signed by %s but names %s as sender", signer, w.Header.Sender)
	}
	h = w.Header
	if h.Destination != r.Self {
		return h, nil, fmt.Sprintf("bundle %s: addressed to %s", h.BundleID, h.Destination)
	}

	// 3. Expiry.
	if now.Unix() >= h.Expires {
		return h, nil, fmt.Sprintf("bundle %s: expired at %s", h.BundleID, time.Unix(h.Expires, 0).UTC().Format(time.RFC3339))
	}
	if h.Created > now.Add(clockSkew).Unix() {
		return h, nil, fmt.Sprintf("bundle %s: created in the future", h.BundleID)
	}

	// 4. Seen: a bundle is taken in once.
	first, err := r.Seen.Add(h.Sender, h.BundleID, time.Unix(h.Expires, 0), now)
	if err != nil {
		return h, nil, fmt.Sprintf("bundle %s: replay check failed", h.BundleID)
	}
	if !first {
		return h, nil, fmt.Sprintf("bundle %s: replayed, already received (sender made %d copies)", h.BundleID, h.Copies)
	}

	// 5. Every entry, before any is held.
	var dup envelope.Seen
	for i, raw := range w.Entries {
		e, err := envelope.Verify(raw, r.Directory)
		if err != nil {
			return h, nil, fmt.Sprintf("bundle %s: entry %d refused: %v", h.BundleID, i, err)
		}
		if e.Expired(now) {
			return h, nil, fmt.Sprintf("bundle %s: entry %d refused: expired", h.BundleID, i)
		}
		if !slices.Contains(e.Receivers(), r.Self) {
			return h, nil, fmt.Sprintf("bundle %s: entry %d refused: not locked for %s", h.BundleID, i, r.Self)
		}
		if new, err := dup.Add(e); err != nil || !new {
			return h, nil, fmt.Sprintf("bundle %s: entry %d refused: repeats an earlier entry ID", h.BundleID, i)
		}
		eh := e.Header()
		held = append(held, quarantine.Incoming{From: eh.Hospital, EntryID: eh.EntryID, Type: eh.Type, Payload: raw})
	}
	return h, held, ""
}

// record writes one audit line. Reasons are cut to what the audit takes.
func (r *Receiver) record(ctx context.Context, h Header, decision, reason string) error {
	who := "courier"
	if h.Sender != "" {
		who = h.Sender
	}
	if len(reason) > 256 {
		reason = reason[:256]
	}
	_, err := r.Audit.Append(ctx, audit.Record{Who: who, Role: "courier", Action: "courier_bundle", Decision: decision, Reason: reason})
	return err
}
