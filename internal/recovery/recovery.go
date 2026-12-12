// Package recovery splits a hospital's backup private key in three parts, any
// two of which rebuild it (issue #19). No single hospital holds the whole key
// of another any more. See docs/key-recovery.md.
//
// The splitting itself is Shamir's secret sharing, from
// github.com/corvus-ch/shamir. That library checks nothing: Combine returns a
// wrong key, silently, for wrong parts. So every part carries its x value,
// a version, the hospital's name, the split it belongs to and a checksum, and
// a rebuilt key is used only once the public key it gives is the one written
// in every part: the key that encrypts the hospital's backups.
//
// A part for a hospital is sealed with HPKE (RFC 9180, crypto/hpke) to that
// hospital's sealing key from the signed directory, as records are. The third
// part is printed and kept in a sealed envelope.
package recovery

import (
	"bytes"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"filippo.io/age"
	"github.com/corvus-ch/shamir"

	"github.com/Devfest-alger/resilient-hospital/internal/backup"
	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
)

// Format is the version of a part.
const Format = 1

// Envelope is the holder of the printed part.
const Envelope = "envelope"

const (
	parts     = 3
	threshold = 2
	// marker starts the line that says what a part file holds.
	marker    = "resilient-hospital recovery part v1"
	labelSeal = "resilient-hospital/recovery-part/v1/seal"
	// maxFile bounds a part file: a part is a few hundred bytes.
	maxFile  = 16 << 10
	maxShare = 256
)

var (
	// ErrRefused is returned for a part that is damaged, wrong, or does not
	// belong with the others. Its content is never repeated.
	ErrRefused = errors.New("recovery: part refused")
	// ErrKeyCheck is returned when the parts passed every check but do not
	// rebuild the key of the hospital's backups. The rebuilt bytes are
	// destroyed, never used.
	ErrKeyCheck = errors.New("recovery: the parts do not rebuild the backup key")
)

// name is a hospital's name or a holder's: it ends up in file names, so no
// path, no dot in front.
var name = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// Part is one of the three parts of a hospital's backup private key.
type Part struct {
	Format   int    `json:"format"`
	Hospital string `json:"hospital"` // whose backup key
	Holder   string `json:"holder"`   // a hospital, or Envelope
	Split    string `json:"split"`    // the same random value in the three parts of one split
	X        byte   `json:"x"`        // the part's x value, for Combine
	Share    []byte `json:"share"`
	Public   string `json:"public"`   // the backup public key: the key check
	Checksum string `json:"checksum"` // SHA-256 of the part with this field empty
}

// Clear overwrites the share. Call it once a part is no longer needed.
func (p *Part) Clear() { clear(p.Share) }

func checksum(p Part) string {
	p.Checksum = ""
	raw, err := json.Marshal(p)
	if err != nil {
		panic(err) // a struct of strings, numbers and bytes always encodes
	}
	defer clear(raw)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// check refuses a part that is damaged or does not follow the format.
func check(p Part) error {
	if p.Format != Format || !name.MatchString(p.Hospital) || !name.MatchString(p.Holder) || p.Holder == p.Hospital ||
		len(p.Split) != 32 || p.X == 0 || len(p.Share) == 0 || len(p.Share) > maxShare {
		return ErrRefused
	}
	if _, err := hex.DecodeString(p.Split); err != nil {
		return ErrRefused
	}
	if _, err := backup.ParseRecipient(p.Public); err != nil {
		return ErrRefused
	}
	if subtle.ConstantTimeCompare([]byte(checksum(p)), []byte(p.Checksum)) != 1 {
		return ErrRefused
	}
	return nil
}

// Split cuts the backup private key in identityText (the content of the file
// `hospital backup keygen` wrote) in three parts, one for each holder, any two
// of which rebuild it. The last holder must be Envelope. Every pair is
// rebuilt and checked before the parts are returned.
func Split(hospital string, identityText []byte, holders [3]string) (out [3]Part, err error) {
	if !name.MatchString(hospital) || holders[2] != Envelope {
		return out, errors.New("recovery: a hospital name and two holders, then the envelope")
	}
	for i, h := range holders {
		if !name.MatchString(h) || h == hospital || slices.Contains(holders[:i], h) {
			return out, fmt.Errorf("recovery: %q cannot hold a part", h)
		}
	}
	id, err := backup.ParseIdentity(string(identityText))
	if err != nil {
		return out, err
	}
	hybrid, ok := id.(*age.HybridIdentity)
	if !ok {
		return out, errors.New("recovery: not a backup private key")
	}
	secret := []byte(hybrid.String())
	defer clear(secret)
	shares, err := shamir.Split(secret, parts, threshold)
	if err != nil {
		return out, err
	}
	defer func() {
		for _, s := range shares {
			clear(s)
		}
	}()
	xs := make([]byte, 0, len(shares))
	for x := range shares {
		xs = append(xs, x)
	}
	slices.Sort(xs)
	if len(xs) != parts {
		return out, errors.New("recovery: the split gave a wrong number of parts")
	}
	splitID := make([]byte, 16)
	rand.Read(splitID) // never fails: crypto/rand stops the program instead
	public := hybrid.Recipient().String()
	for i, x := range xs {
		out[i] = Part{Format: Format, Hospital: hospital, Holder: holders[i], Split: hex.EncodeToString(splitID),
			X: x, Share: bytes.Clone(shares[x]), Public: public}
		out[i].Checksum = checksum(out[i])
	}
	for _, pair := range [][2]int{{0, 1}, {0, 2}, {1, 2}} {
		got, err := Rebuild(hospital, []Part{out[pair[0]], out[pair[1]]})
		if err != nil || got.String() != hybrid.String() {
			for i := range out {
				out[i].Clear()
			}
			return [3]Part{}, errors.New("recovery: the parts did not rebuild the key")
		}
	}
	return out, nil
}

// Rebuild rebuilds the backup private key of hospital from two or three
// parts, and returns it only if it is the key of the public key written in
// the parts. The shares and the rebuilt bytes are overwritten afterwards; the
// returned age identity keeps its own copy, as long as the caller holds it.
func Rebuild(hospital string, given []Part) (*age.HybridIdentity, error) {
	if len(given) < threshold || len(given) > parts {
		return nil, fmt.Errorf("%w: %d to %d parts are needed, %d given", ErrRefused, threshold, parts, len(given))
	}
	first := given[0]
	seenX, seenHolder := map[byte]bool{}, map[string]bool{}
	for _, p := range given {
		if err := check(p); err != nil {
			return nil, err
		}
		if p.Hospital != hospital {
			return nil, fmt.Errorf("%w: a part of %s's key, not of %s's", ErrRefused, p.Hospital, hospital)
		}
		if p.Split != first.Split || p.Public != first.Public || len(p.Share) != len(first.Share) {
			return nil, fmt.Errorf("%w: parts of different splits", ErrRefused)
		}
		if seenX[p.X] || seenHolder[p.Holder] {
			return nil, fmt.Errorf("%w: the same part twice", ErrRefused)
		}
		seenX[p.X], seenHolder[p.Holder] = true, true
	}
	points := make(map[byte][]byte, len(given))
	for _, p := range given {
		points[p.X] = bytes.Clone(p.Share)
	}
	defer func() {
		for _, s := range points {
			clear(s)
		}
	}()
	secret, err := shamir.Combine(points)
	if err != nil {
		return nil, ErrKeyCheck
	}
	defer clear(secret)
	// The key check. Combine gives bytes for any parts: only the public key
	// they rebuild says whether they are the right ones.
	id, err := age.ParseHybridIdentity(string(secret))
	if err != nil || id.Recipient().String() != first.Public {
		return nil, ErrKeyCheck
	}
	return id, nil
}

// encode writes a part file: comment lines, the line saying what it holds,
// then the body in base64.
func encode(comment []string, form, hospital, holder string, body []byte) []byte {
	var b strings.Builder
	for _, c := range comment {
		b.WriteString("# " + c + "\n")
	}
	fmt.Fprintf(&b, "%s %s %s %s\n", marker, form, hospital, holder)
	text := base64.StdEncoding.EncodeToString(body)
	for len(text) > 64 {
		b.WriteString(text[:64] + "\n")
		text = text[64:]
	}
	b.WriteString(text + "\n")
	return []byte(b.String())
}

// Printed is a part as plain text: the envelope part, to print, or a
// hospital's part once its holder opened it for a restore. Anyone who reads
// it holds one part, which alone opens nothing.
func Printed(p Part) []byte {
	raw, err := json.Marshal(p)
	if err != nil {
		panic(err)
	}
	defer clear(raw)
	keep := "Keep it in a sealed envelope, in a safe."
	if p.Holder != Envelope {
		keep = "Opened by " + p.Holder + " for a restore: carry it by hand, then destroy it."
	}
	return encode([]string{
		fmt.Sprintf("Recovery part of hospital %s's backup key, held by: %s.", p.Hospital, p.Holder),
		"Any two of the three parts rebuild the key. This part alone opens nothing.",
		keep + " Procedure: docs/key-recovery.md.",
		"Checksum, to compare when typed again: " + p.Checksum[:16],
	}, "printed", p.Hospital, p.Holder, raw)
}

// info binds a sealed part to its hospital and holder: a part relabelled for
// another holder does not open.
func info(hospital, holder string) []byte {
	b, err := json.Marshal([]string{labelSeal, hospital, holder})
	if err != nil {
		panic(err)
	}
	return b
}

// Sealed locks a part with HPKE to its holder's sealing key, from the signed
// directory. Only the holder's private sealing key opens it.
func Sealed(p Part, to hpke.PublicKey) ([]byte, error) {
	if err := check(p); err != nil {
		return nil, err
	}
	if p.Holder == Envelope {
		return nil, errors.New("recovery: the envelope part is printed, not sealed")
	}
	if to == nil || to.KEM().ID() != envelope.KEM().ID() {
		return nil, errors.New("recovery: not a sealing key")
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	sealed, err := hpke.Seal(to, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), info(p.Hospital, p.Holder), raw)
	if err != nil {
		return nil, err
	}
	return encode([]string{
		fmt.Sprintf("Recovery part of hospital %s's backup key, sealed for %s.", p.Hospital, p.Holder),
		fmt.Sprintf("Only %s's private sealing key opens it. Alone it opens nothing.", p.Holder),
		"Procedure: docs/key-recovery.md.",
	}, "sealed", p.Hospital, p.Holder, sealed), nil
}

// ReadPart reads a part file, printed or sealed. A sealed part needs its
// holder's private sealing key in keys, by holder name. The part is checked
// before it is returned.
func ReadPart(file []byte, keys map[string]hpke.PrivateKey) (Part, error) {
	if len(file) == 0 || len(file) > maxFile {
		return Part{}, ErrRefused
	}
	var head []string
	var body strings.Builder
	for _, line := range strings.Split(string(file), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case head == nil:
			head = strings.Fields(line)
			if len(head) != 7 || strings.Join(head[:4], " ") != marker {
				return Part{}, ErrRefused
			}
		default:
			body.WriteString(line)
		}
	}
	if head == nil {
		return Part{}, ErrRefused
	}
	form, hospital, holder := head[4], head[5], head[6]
	raw, err := base64.StdEncoding.DecodeString(body.String())
	if err != nil {
		return Part{}, ErrRefused
	}
	switch {
	case form == "printed":
	case form == "sealed" && holder != Envelope:
		key, ok := keys[holder]
		if !ok || key == nil || key.KEM().ID() != envelope.KEM().ID() {
			return Part{}, fmt.Errorf("%w: sealed for %s, and %s's key file was not given", ErrRefused, holder, holder)
		}
		raw, err = hpke.Open(key, hpke.HKDFSHA256(), hpke.ChaCha20Poly1305(), info(hospital, holder), raw)
		if err != nil {
			return Part{}, fmt.Errorf("%w: %s's key does not open it", ErrRefused, holder)
		}
	default:
		return Part{}, ErrRefused
	}
	defer clear(raw)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var p Part
	if err := dec.Decode(&p); err != nil || dec.More() {
		return Part{}, ErrRefused
	}
	if err := check(p); err != nil || p.Hospital != hospital || p.Holder != holder {
		p.Clear()
		return Part{}, ErrRefused
	}
	return p, nil
}
