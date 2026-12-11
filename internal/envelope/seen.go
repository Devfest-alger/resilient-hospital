package envelope

import (
	"crypto/sha256"
	"errors"
	"sync"
)

// ErrIDReused means a hospital signed two different entries with one ID.
var ErrIDReused = errors.New("envelope: entry ID already used for another entry")

// Seen remembers the entries already received. It lives in memory only: the
// agreed log keeps them across a restart.
type Seen struct {
	mu   sync.Mutex
	seen map[[2]string][sha256.Size]byte
}

// Add returns true the first time, and false for an exact repeat, which the
// caller ignores. IDs are counted per hospital, so one hospital cannot block
// another's entry by using its ID first.
func (s *Seen) Add(e *Entry) (bool, error) {
	id, sum := [2]string{e.header.Hospital, e.header.EntryID}, sha256.Sum256(e.raw)
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.seen[id]; ok {
		if old != sum {
			return false, ErrIDReused
		}
		return false, nil
	}
	if s.seen == nil {
		s.seen = map[[2]string][sha256.Size]byte{}
	}
	s.seen[id] = sum
	return true, nil
}
