// Package paper turns an entry into the text of the QR code printed on the
// transfer form, and back. The chain is the European health certificate's:
//
//	text = "H1:" + base45(zlib(entry))
//
// It only carries bytes. The entry inside is signed and locked (envelope), and
// is checked like any other once it is read back.
package paper

import (
	"errors"
	"strings"
)

// alphabet is the 45 characters of RFC 9039. A QR code stores them in its
// compact "alphanumeric" mode, and every scanner reads them.
const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ $%*+-./:"

var ErrBase45 = errors.New("paper: not valid base45")

var values = func() (v [256]int8) {
	for i := range v {
		v[i] = -1
	}
	for i := range len(alphabet) {
		v[alphabet[i]] = int8(i)
	}
	return v
}()

// Encode writes bytes as base45 (RFC 9039): each 2 bytes become 3 characters,
// a last single byte becomes 2. The least significant character comes first.
func Encode(b []byte) string {
	var s strings.Builder
	s.Grow((len(b)/2)*3 + 2)
	for i := 0; i+1 < len(b); i += 2 {
		n := int(b[i])<<8 | int(b[i+1])
		s.WriteByte(alphabet[n%45])
		s.WriteByte(alphabet[n/45%45])
		s.WriteByte(alphabet[n/(45*45)])
	}
	if len(b)%2 == 1 {
		n := int(b[len(b)-1])
		s.WriteByte(alphabet[n%45])
		s.WriteByte(alphabet[n/45])
	}
	return s.String()
}

// Decode reads base45. Anything that Encode could not have written is refused:
// a character outside the alphabet, a lone last character, or a group too large
// for its bytes.
func Decode(s string) ([]byte, error) {
	if len(s)%3 == 1 {
		return nil, ErrBase45
	}
	out := make([]byte, 0, len(s)/3*2+1)
	for i := 0; i < len(s); i += 3 {
		group := s[i:min(i+3, len(s))]
		n := 0
		for j := len(group) - 1; j >= 0; j-- {
			v := values[group[j]]
			if v < 0 {
				return nil, ErrBase45
			}
			n = n*45 + int(v)
		}
		if len(group) == 3 {
			if n > 0xffff {
				return nil, ErrBase45
			}
			out = append(out, byte(n>>8), byte(n))
		} else {
			if n > 0xff {
				return nil, ErrBase45
			}
			out = append(out, byte(n))
		}
	}
	return out, nil
}
