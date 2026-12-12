package paper

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// A sealed entry is padded to at least 4 KB and encrypted, so it does not
// compress: about 6,900 characters, more than one QR code that a phone reads
// at 7 cm. It is printed as several codes, each "HP:<tag>:<i>/<n>:<piece>",
// the pieces of one "H1:" text in order. The tag, the first 6 hexadecimal
// digits of the entry's SHA-256, tells which codes go together when a form's
// two entries are scanned in any order. Joined, the text is read as one code,
// and the tag checked against the entry: zlib's checksum and the tag refuse
// pieces of another entry, or in the wrong order.

const (
	PartPrefix = "HP:"
	// PartSize is the most characters of one piece: a version 27 QR code at
	// the lowest error correction, about 0.6 mm a module at 7 cm.
	PartSize = 1800
	// MaxParts is the most pieces of one entry.
	MaxParts = 9
)

// Parts gives the codes that carry an entry, in order.
func Parts(entry []byte) ([]string, error) {
	text, err := full(entry)
	if err != nil {
		return nil, err
	}
	body, tag := strings.TrimPrefix(text, Prefix), Tag(entry)
	n := (len(body) + PartSize - 1) / PartSize
	if n > MaxParts {
		return nil, ErrTooLarge
	}
	var out []string
	for i := range n {
		piece := body[i*PartSize : min(len(body), (i+1)*PartSize)]
		out = append(out, PartPrefix+tag+":"+strconv.Itoa(i+1)+"/"+strconv.Itoa(n)+":"+piece)
	}
	return out, nil
}

// TagSize is the length of a code's tag.
const TagSize = 6

// Tag is what marks the codes of one entry.
func Tag(entry []byte) string {
	sum := sha256.Sum256(entry)
	return strings.ToUpper(hex.EncodeToString(sum[:]))[:TagSize]
}

// Part reads one code's place: which entry, which piece, of how many.
func Part(code string) (tag string, i, n int, piece string, err error) {
	rest, ok := strings.CutPrefix(code, PartPrefix)
	if !ok {
		return "", 0, 0, "", ErrNotOurs
	}
	tag, rest, ok = strings.Cut(rest, ":")
	if !ok || len(tag) != TagSize || strings.Trim(tag, "0123456789ABCDEF") != "" {
		return "", 0, 0, "", ErrDamaged
	}
	place, piece, ok := strings.Cut(rest, ":")
	is, ns, ok2 := strings.Cut(place, "/")
	if !ok || !ok2 || len(is) != 1 || len(ns) != 1 || len(piece) == 0 || len(piece) > PartSize {
		return "", 0, 0, "", ErrDamaged
	}
	i, n = int(is[0]-'0'), int(ns[0]-'0')
	if n < 1 || n > MaxParts || i < 1 || i > n {
		return "", 0, 0, "", ErrDamaged
	}
	return tag, i, n, piece, nil
}

// Join reads an entry from all its codes, in any order. A single "H1:" code
// is read as it is.
func Join(codes []string) ([]byte, error) {
	if len(codes) == 1 && strings.HasPrefix(codes[0], Prefix) {
		return Read(codes[0])
	}
	if len(codes) == 0 || len(codes) > MaxParts {
		return nil, ErrDamaged
	}
	pieces := make([]string, len(codes))
	var tag string
	for _, c := range codes {
		t, i, n, piece, err := Part(c)
		if err != nil {
			return nil, err
		}
		if tag == "" {
			tag = t
		}
		if t != tag || n != len(codes) || pieces[i-1] != "" {
			return nil, ErrDamaged // missing, extra, or twice the same
		}
		pieces[i-1] = piece
	}
	entry, err := read(Prefix + strings.Join(pieces, ""))
	if err == nil && Tag(entry) != tag {
		return nil, ErrDamaged
	}
	return entry, err
}
