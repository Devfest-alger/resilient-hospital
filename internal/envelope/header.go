package envelope

import (
	"errors"
	"fmt"
	"regexp"
	"time"
)

// Version is the entry format this package writes and accepts.
const Version = 1

const maxReplaces = 64

// entryTypes holds every kind of entry about a patient file, and "message":
// a message between hospitals (#8) sealed to travel in a courier bundle
// (#112), which never goes into a patient file.
var entryTypes = map[string]bool{
	"summary": true, "lab": true, "imaging": true, "care_event": true,
	"transfer": true, "remark": true, "access_request": true,
	"access_grant": true, "access_revoke": true, "file_link": true, "file_unlink": true,
	"audit_checkpoint": true, "message": true,
}

var identifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Header is the part every hospital can read. It never holds medical content
// or a name.
type Header struct {
	Version   int      `cbor:"version"`
	EntryID   string   `cbor:"entry_id"`
	FileID    string   `cbor:"file_id"`
	Type      string   `cbor:"type"`
	Hospital  string   `cbor:"hospital"` // the sender: it signs the entry
	Author    string   `cbor:"author"`   // a staff number, never a name
	CreatedAt int64    `cbor:"created_at"`
	ExpiresAt int64    `cbor:"expires_at,omitempty"` // Unix seconds. 0: never, as for medical records
	Replaces  []string `cbor:"replaces,omitempty"`
	NINCode   []byte   `cbor:"nin_code,omitempty"`
}

func (h Header) validate() error {
	if h.Version != Version {
		return fmt.Errorf("version %d is not supported", h.Version)
	}
	for name, id := range map[string]string{"entry_id": h.EntryID, "file_id": h.FileID, "hospital": h.Hospital, "author": h.Author} {
		if !identifier.MatchString(id) {
			return fmt.Errorf("%s is not a valid identifier", name)
		}
	}
	if !entryTypes[h.Type] {
		return errors.New("unknown entry type")
	}
	if h.CreatedAt <= 0 {
		return errors.New("created_at is required")
	}
	if h.ExpiresAt != 0 && h.ExpiresAt <= h.CreatedAt {
		return errors.New("expires_at must come after created_at")
	}
	if len(h.Replaces) > maxReplaces {
		return errors.New("replaces is too long")
	}
	for _, id := range h.Replaces {
		if !identifier.MatchString(id) {
			return errors.New("replaces holds an invalid identifier")
		}
	}
	if len(h.NINCode) > 64 {
		return errors.New("nin_code is too long")
	}
	return nil
}

func (h Header) expired(now time.Time) bool {
	return h.ExpiresAt != 0 && now.Unix() >= h.ExpiresAt
}
