// Package envelope signs, locks and opens the records hospitals share.
//
// An entry is a COSE_Sign1 message whose CBOR payload has three parts:
//
//	h  the header: who wrote it, which file, which ID. Readable by everyone
//	g  the file key, locked with HPKE (RFC 9180) once for each receiver
//	c  the content, compressed and locked with the file key
//
// The author's hospital signs all three, including the list of receivers. The
// header is also bound into both locks, so a lock moved under another header
// does not open, even if its new header is correctly signed.
//
// Store and forward the bytes Seal returned. Never encode an entry again.
package envelope
