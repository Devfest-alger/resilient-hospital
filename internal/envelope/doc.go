// Package envelope signs, locks and opens the records hospitals share.
//
// An entry is a COSE_Sign1 message whose CBOR payload has three parts:
//
//	h  the header: who wrote it, which file, which ID. Readable by everyone
//	g  the entry's key, locked with HPKE (RFC 9180) once for each receiver
//	c  the content, compressed, filled with zeros to 4, 16 or 64 KB, and
//	   locked with the entry's key
//
// The author's hospital signs all three, including the list of receivers. The
// header is also bound into both locks, so a lock moved under another header
// does not open, even if its new header is correctly signed.
//
// Every entry has a new key. To end a hospital's access, stop listing it as a
// receiver: the keys it holds open nothing written afterwards.
//
// Each hospital's sealing key changes every week (Keyring) and is announced
// with the hospital's signature (Announce). Old keys are destroyed once no
// waiting message can need them, so one stolen key opens a few weeks of
// records at most. See docs/key-rotation.md.
//
// Store and forward the bytes Seal returned. Never encode an entry again.
package envelope
