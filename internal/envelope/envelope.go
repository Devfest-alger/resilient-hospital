package envelope

import (
	"bytes"
	"compress/zlib"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"time"

	"github.com/fxamacker/cbor/v2"
	"github.com/veraison/go-cose"
	"golang.org/x/crypto/chacha20poly1305"
)

const (
	// MaxContent is the largest content, before compression.
	MaxContent = 64 << 10
	// maxEntry leaves room for the header and the locked keys.
	maxEntry     = MaxContent + 32<<10
	maxReceivers = 16

	// Each use has its own label, so bytes made for one never work in another.
	labelSign     = "resilient-hospital/entry/v1/sign"
	labelKey      = "resilient-hospital/entry/v1/entry-key"
	labelContent  = "resilient-hospital/entry/v1/content"
	labelAnnounce = "resilient-hospital/sealing-key/v1/sign"
	labelResealed = "resilient-hospital/entry/v1/resealed-key"
)

var (
	ErrMalformed   = errors.New("envelope: malformed entry")
	ErrSignature   = errors.New("envelope: bad signature")
	ErrTooLarge    = errors.New("envelope: entry too large")
	ErrNotReceiver = errors.New("envelope: not locked for this hospital")
	ErrCannotOpen  = errors.New("envelope: cannot open")
	ErrExpired     = errors.New("envelope: entry expired")
)

// EntryKey locks the content of one entry. It is new for each entry.
type EntryKey [chacha20poly1305.KeySize]byte

func newEntryKey() EntryKey {
	var k EntryKey
	rand.Read(k[:]) // never fails: crypto/rand stops the program instead
	return k
}

// Directory gives the signing key of an enrolled hospital. It must come from
// the signed list of hospitals, never from the message itself.
type Directory interface {
	SigningKey(hospital string) (ed25519.PublicKey, bool)
}

// KEM is the key type hospitals use to receive records: X25519.
func KEM() hpke.KEM { return hpke.DHKEM(ecdh.X25519()) }

type payload struct {
	Header  cbor.RawMessage   `cbor:"h"` // kept as received: the locks are bound to these bytes
	Grants  map[string][]byte `cbor:"g"`
	Content []byte            `cbor:"c"`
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
		MaxArrayElements:  maxReplaces,
		MaxMapPairs:       32,
		MaxNestedLevels:   4,
	}.DecMode()
	if err != nil {
		panic(err)
	}
	return enc, dec
}

// Seal signs an entry and locks content (CBOR) so only receivers can read it.
// The author's hospital must be among them to read its own entry later.
func Seal(h Header, content []byte, receivers map[string]hpke.PublicKey, signer ed25519.PrivateKey) ([]byte, error) {
	if err := h.validate(); err != nil {
		return nil, fmt.Errorf("envelope: %w", err)
	}
	if len(content) > MaxContent {
		return nil, ErrTooLarge
	}
	if err := cbor.Wellformed(content); err != nil {
		return nil, errors.New("envelope: content is not CBOR")
	}
	if len(receivers) == 0 || len(receivers) > maxReceivers {
		return nil, fmt.Errorf("envelope: needs 1 to %d receivers", maxReceivers)
	}
	if len(signer) != ed25519.PrivateKeySize {
		return nil, errors.New("envelope: invalid signing key")
	}

	key := newEntryKey()
	header, err := encMode.Marshal(h)
	if err != nil {
		return nil, err
	}
	grants := make(map[string][]byte, len(receivers))
	for name, pub := range receivers {
		if !identifier.MatchString(name) || pub == nil || pub.KEM().ID() != KEM().ID() {
			return nil, fmt.Errorf("envelope: invalid receiver %q", name)
		}
		grants[name], err = hpke.Seal(pub, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), bind(labelKey, name, header), key[:])
		if err != nil {
			return nil, err
		}
	}
	locked, err := lock(content, key, header)
	if err != nil {
		return nil, err
	}
	body, err := encMode.Marshal(payload{header, grants, locked})
	if err != nil {
		return nil, err
	}
	return sign(body, h.Hospital, signer)
}

func sign(body []byte, hospital string, key ed25519.PrivateKey) ([]byte, error) {
	return signWith(labelSign, body, hospital, key, maxEntry)
}

// signWith makes a COSE_Sign1 message. The label keeps one kind of signed
// message from passing for another.
func signWith(label string, body []byte, hospital string, key ed25519.PrivateKey, limit int) ([]byte, error) {
	s, err := cose.NewSigner(cose.AlgorithmEdDSA, key)
	if err != nil {
		return nil, err
	}
	m := cose.NewSign1Message()
	m.Headers.Protected.SetAlgorithm(cose.AlgorithmEdDSA)
	m.Headers.Protected[cose.HeaderLabelKeyID] = []byte(hospital)
	m.Payload = body
	if err := m.Sign(rand.Reader, []byte(label), s); err != nil {
		return nil, err
	}
	raw, err := m.MarshalCBOR()
	if err == nil && len(raw) > limit {
		return nil, ErrTooLarge
	}
	return raw, err
}

// Entry is an entry whose signature was checked. Only Verify makes one.
type Entry struct {
	header  Header
	raw     []byte
	payload payload
}

// Header returns the readable part.
func (e *Entry) Header() Header { return e.header }

// Receivers returns the hospitals the entry is locked for, sorted.
func (e *Entry) Receivers() []string { return slices.Sorted(maps.Keys(e.payload.Grants)) }

// Verify checks who signed an entry and that nothing in it changed. It needs
// no secret and reads no clock, so every hospital gets the same answer.
func Verify(raw []byte, dir Directory) (*Entry, error) {
	raw = bytes.Clone(raw) // the caller may reuse its buffer
	body, kid, err := verifySigned(labelSign, raw, dir, maxEntry)
	if err != nil {
		return nil, err
	}

	// Signed by kid. Only now decode what it says.
	e := &Entry{raw: raw}
	if err := decMode.Unmarshal(body, &e.payload); err != nil {
		return nil, ErrMalformed
	}
	if err := decMode.Unmarshal(e.payload.Header, &e.header); err != nil {
		return nil, ErrMalformed
	}
	if e.header.Hospital != kid {
		return nil, ErrSignature // a hospital signs only its own entries
	}
	if e.header.validate() != nil || len(e.payload.Grants) == 0 || len(e.payload.Grants) > maxReceivers {
		return nil, ErrMalformed
	}
	// Seal writes only valid receiver names. Accept nothing looser, or hospitals
	// would store and forward odd entries. The author need not be a receiver: an
	// access_grant is locked only for the hospital it opens a file to.
	for name := range e.payload.Grants {
		if !identifier.MatchString(name) {
			return nil, ErrMalformed
		}
	}
	// One entry, one set of bytes: the same data written another way (longer
	// integers, unsorted keys) would give a second hash for the same entry.
	if again, err := encMode.Marshal(e.header); err != nil || !bytes.Equal(again, e.payload.Header) {
		return nil, ErrMalformed
	}
	if again, err := encMode.Marshal(e.payload); err != nil || !bytes.Equal(again, body) {
		return nil, ErrMalformed
	}
	return e, nil
}

// verifySigned checks a COSE_Sign1 message made by signWith with the same
// label, against the signing key the directory lists for its key ID. It
// returns the signed body, not yet decoded, and who signed it.
func verifySigned(label string, raw []byte, dir Directory, limit int) ([]byte, string, error) {
	if len(raw) > limit {
		return nil, "", ErrTooLarge
	}
	m := cose.NewSign1Message()
	if err := m.UnmarshalCBOR(raw); err != nil {
		return nil, "", ErrMalformed
	}
	// The unprotected header is not signed, so it must be empty. Any other way
	// to write the same message is refused too.
	if again, err := m.MarshalCBOR(); err != nil || len(m.Headers.Unprotected) != 0 || !bytes.Equal(again, raw) {
		return nil, "", ErrMalformed
	}
	alg, err := m.Headers.Protected.Algorithm()
	kid, ok := m.Headers.Protected[cose.HeaderLabelKeyID].([]byte)
	if err != nil || alg != cose.AlgorithmEdDSA || !ok || len(m.Headers.Protected) != 2 {
		return nil, "", ErrMalformed
	}

	pub, ok := dir.SigningKey(string(kid))
	if !ok || len(pub) != ed25519.PublicKeySize {
		return nil, "", ErrSignature
	}
	v, err := cose.NewVerifier(cose.AlgorithmEdDSA, pub)
	if err != nil {
		return nil, "", ErrSignature
	}
	if err := m.Verify([]byte(label), v); err != nil {
		return nil, "", ErrSignature
	}
	return m.Payload, string(kid), nil
}

// Expired reports whether the entry is past its expiry. Verify reads no clock,
// so a store or relay must call this itself at ingest and at read. Open and
// OpenWithKey check it too.
func (e *Entry) Expired(now time.Time) bool { return e.header.expired(now) }

// Open reads the content as the hospital called name, which holds key. It
// also returns the entry's key, which lets a hospital given access later read
// it with OpenWithKey.
func (e *Entry) Open(name string, key hpke.PrivateKey, now time.Time) ([]byte, EntryKey, error) {
	if e.header.expired(now) {
		return nil, EntryKey{}, ErrExpired
	}
	grant, ok := e.payload.Grants[name]
	if !ok {
		return nil, EntryKey{}, ErrNotReceiver
	}
	if key == nil || key.KEM().ID() != KEM().ID() {
		return nil, EntryKey{}, ErrCannotOpen
	}
	k, err := hpke.Open(key, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), bind(labelKey, name, e.payload.Header), grant)
	if err != nil || len(k) != len(EntryKey{}) {
		return nil, EntryKey{}, ErrCannotOpen
	}
	entryKey := EntryKey(k)
	content, err := e.OpenWithKey(entryKey, now)
	if err != nil {
		return nil, EntryKey{}, err
	}
	return content, entryKey, nil
}

// OpenWithKey reads an entry written before this hospital was given access.
// Its key comes from inside an access_grant entry.
func (e *Entry) OpenWithKey(key EntryKey, now time.Time) ([]byte, error) {
	if e.header.expired(now) {
		return nil, ErrExpired
	}
	return unlock(e.payload.Content, key, e.payload.Header)
}

// CopyOf reports whether e, already opened, repeats the exact content that
// another hospital wrote earlier in the same file. A reworded copy is not
// found. The caller knows which came first, from the agreed order.
func (e *Entry) CopyOf(content []byte, earlier *Entry, earlierContent []byte) bool {
	return e.header.FileID == earlier.header.FileID &&
		e.header.Hospital != earlier.header.Hospital &&
		bytes.Equal(content, earlierContent)
}

// bind builds the bytes a lock is tied to. CBOR keeps the parts apart.
func bind(label, receiver string, header []byte) []byte {
	b, err := encMode.Marshal([]any{label, receiver, header})
	if err != nil {
		panic(err) // two strings and bytes always encode
	}
	return b
}

func lock(content []byte, key EntryKey, header []byte) ([]byte, error) {
	var small bytes.Buffer
	w := zlib.NewWriter(&small)
	if _, err := w.Write(content); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	// Zeros fill the compressed content to the next size, so a watcher sees
	// three sizes of record, not the size of what each one says.
	plain := small.Bytes()
	for _, size := range paddedSizes {
		if len(plain) <= size {
			plain = append(plain, make([]byte, size-len(plain))...)
			break
		}
	}
	aead, err := chacha20poly1305.NewX(key[:])
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize(), aead.NonceSize()+len(plain)+aead.Overhead())
	rand.Read(nonce)
	return aead.Seal(nonce, nonce, plain, bind(labelContent, "", header)), nil
}

// paddedSizes are the sizes locked content is filled to: 4, 16 and 64 KB.
// The last has room for zlib's few bytes of overhead on MaxContent bytes that
// do not compress.
var paddedSizes = [...]int{4 << 10, 16 << 10, MaxContent + 64}

func unlock(locked []byte, key EntryKey, header []byte) ([]byte, error) {
	aead, err := chacha20poly1305.NewX(key[:])
	if err != nil || len(locked) < aead.NonceSize() {
		return nil, ErrCannotOpen
	}
	n := aead.NonceSize()
	small, err := aead.Open(nil, locked[:n], locked[n:], bind(labelContent, "", header))
	if err != nil {
		return nil, ErrCannotOpen
	}
	// zlib marks its own end: what follows is the padding. A bytes.Reader is
	// read byte by byte, so after the stream it holds exactly the padding.
	// Entries written before padding have none.
	in := bytes.NewReader(small)
	r, err := zlib.NewReader(in)
	if err != nil {
		return nil, ErrMalformed
	}
	// Stop early: a small message can unpack to a huge one.
	content, err := io.ReadAll(io.LimitReader(r, MaxContent+1))
	if err != nil {
		return nil, ErrMalformed
	}
	if len(content) > MaxContent {
		return nil, ErrTooLarge
	}
	// Zeros only, so the locked content has one way to be written.
	padding := small[len(small)-in.Len():]
	if len(padding) > 0 && (padding[0] != 0 || !bytes.Equal(padding[1:], padding[:len(padding)-1])) {
		return nil, ErrMalformed
	}
	if cbor.Wellformed(content) != nil {
		return nil, ErrMalformed
	}
	return content, nil
}
