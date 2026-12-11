package envelope

import (
	"crypto/rand"
	"encoding/base32"
)

var lowerBase32 = base32.NewEncoding("0123456789abcdefghijklmnopqrstuv").WithPadding(base32.NoPadding)

// NewFileID gives a shared file a random number. Headers are readable by
// every hospital and by a watcher on the network, so a counter would tell
// how many files a hospital opens and in which order.
func NewFileID() string {
	var b [16]byte
	rand.Read(b[:]) // never fails: crypto/rand stops the program instead
	return "f-" + lowerBase32.EncodeToString(b[:])
}
