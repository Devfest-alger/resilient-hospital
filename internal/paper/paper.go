package paper

import (
	"bytes"
	"compress/zlib"
	"errors"
	"io"
	"strings"
)

const (
	// Prefix marks our codes, version 1, as the European certificate does
	// with "HC1:".
	Prefix = "H1:"
	// MaxEntry is the largest entry read back. Larger content is refused while
	// it is being unpacked, so a small code cannot fill the memory.
	MaxEntry = 128 << 10
	// MaxText is the longest QR code text: a version 40 QR code holds 4,296
	// alphanumeric characters at the lowest error correction. The specs aim
	// at 1,100 bytes before base45, about 1,650 characters.
	MaxText = 4296
)

var (
	ErrNotOurs  = errors.New("paper: not a hospital code")
	ErrDamaged  = errors.New("paper: the code is damaged")
	ErrTooLarge = errors.New("paper: too large for one QR code")
)

// Text is what the QR code holds for an entry.
func Text(entry []byte) (string, error) {
	text, err := full(entry)
	if err == nil && len(text) > MaxText {
		return "", ErrTooLarge
	}
	return text, err
}

// full is the code's text, whatever its length.
func full(entry []byte) (string, error) {
	if len(entry) == 0 || len(entry) > MaxEntry {
		return "", ErrTooLarge
	}
	var packed bytes.Buffer
	w, _ := zlib.NewWriterLevel(&packed, zlib.BestCompression) // the level is valid
	w.Write(entry)                                             // writes to memory: no error
	if err := w.Close(); err != nil {
		return "", err
	}
	return Prefix + Encode(packed.Bytes()), nil
}

// Read returns the entry a scanned code holds. Who signed it, and whether it
// was changed, is checked after, on the entry.
func Read(text string) ([]byte, error) {
	if len(text) > MaxText {
		return nil, ErrTooLarge
	}
	return read(text)
}

func read(text string) ([]byte, error) {
	body, ok := strings.CutPrefix(text, Prefix)
	if !ok {
		return nil, ErrNotOurs
	}
	packed, err := Decode(body)
	if err != nil {
		return nil, ErrDamaged
	}
	// A bytes.Reader is read no further than zlib needs, so what is left
	// after the entry shows.
	src := bytes.NewReader(packed)
	r, err := zlib.NewReader(src)
	if err != nil {
		return nil, ErrDamaged
	}
	entry, err := io.ReadAll(io.LimitReader(r, MaxEntry+1))
	switch {
	case len(entry) > MaxEntry:
		return nil, ErrTooLarge
	case err != nil, len(entry) == 0:
		return nil, ErrDamaged // zlib's checksum catches most changes
	}
	// Nothing may follow the packed entry.
	if r.Close() != nil || src.Len() != 0 {
		return nil, ErrDamaged
	}
	return entry, nil
}
