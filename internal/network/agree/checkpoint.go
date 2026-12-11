package agree

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/fxamacker/cbor/v2"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
)

// An audit checkpoint (specification M0-06) is an ordinary entry of type
// audit_checkpoint, decided by the same rules as every other. Its content is
// how many lines this hospital's audit had, and the fingerprint of the last
// one. The hospital it belongs to is the one that signed it: Verify checks the
// signature against the signed list, so no hospital can write another's.
//
// The content is locked for the hospital itself. The other two store the
// signed bytes, so the hospital cannot change or remove a checkpoint alone.
const (
	checkpointType   = "audit_checkpoint"
	checkpointAuthor = "gateway"
	checkpointLabel  = "resilient-hospital/audit-checkpoint/v1"
)

// Checkpoint is what a hospital says of its own audit chain.
type Checkpoint struct {
	Lines       int64
	Fingerprint [sha256.Size]byte
}

type checkpointContent struct {
	Lines       int64  `cbor:"lines"`
	Fingerprint []byte `cbor:"fingerprint"`
}

var checkpointDec = func() cbor.DecMode {
	m, err := cbor.DecOptions{
		DupMapKey:         cbor.DupMapKeyEnforcedAPF,
		IndefLength:       cbor.IndefLengthForbidden,
		TagsMd:            cbor.TagsForbidden,
		ExtraReturnErrors: cbor.ExtraDecErrorUnknownField,
		FieldNameMatching: cbor.FieldNameMatchingCaseSensitive,
	}.DecMode()
	if err != nil {
		panic(err)
	}
	return m
}()

var checkpointEnc = func() cbor.EncMode {
	m, err := cbor.CoreDetEncOptions().EncMode()
	if err != nil {
		panic(err)
	}
	return m
}()

// sealCheckpoint signs a checkpoint as hospital's, locked for self. Its ID
// comes from what it says, so the same checkpoint sealed twice has one ID and
// the rules keep only the first. The ID cannot be guessed by another hospital,
// which does not know the fingerprint, so it cannot take it first.
func sealCheckpoint(hospital string, c Checkpoint, signer ed25519.PrivateKey, self hpke.PublicKey, now time.Time) ([]byte, error) {
	content, err := checkpointEnc.Marshal(checkpointContent{c.Lines, c.Fingerprint[:]})
	if err != nil {
		return nil, err
	}
	id, err := checkpointEnc.Marshal([]any{checkpointLabel, hospital, c.Lines, c.Fingerprint[:]})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(id)
	h := envelope.Header{
		Version:   envelope.Version,
		EntryID:   "audit-" + hex.EncodeToString(sum[:20]),
		FileID:    envelope.NewFileID(), // a new file each time: no other hospital can be in it first
		Type:      checkpointType,
		Hospital:  hospital,
		Author:    checkpointAuthor,
		CreatedAt: now.Unix(),
	}
	return envelope.Seal(h, content, map[string]hpke.PublicKey{hospital: self}, signer)
}

// openCheckpoint reads a checkpoint's content. Anything unexpected is an error.
func openCheckpoint(e *envelope.Entry, hospital string, key hpke.PrivateKey) (Checkpoint, error) {
	raw, _, err := e.Open(hospital, key, time.Now())
	if err != nil {
		return Checkpoint{}, err
	}
	var c checkpointContent
	if err := checkpointDec.Unmarshal(raw, &c); err != nil {
		return Checkpoint{}, err
	}
	if again, err := checkpointEnc.Marshal(c); err != nil || !bytes.Equal(again, raw) || c.Lines < 1 || len(c.Fingerprint) != sha256.Size {
		return Checkpoint{}, errors.New("not a checkpoint")
	}
	return Checkpoint{c.Lines, [sha256.Size]byte(c.Fingerprint)}, nil
}

// lastCheckpoint finds this hospital's last accepted checkpoint, reading the
// agreed list from its end. Position 0 means there is none. If the last one
// cannot be read, that is an error: an older one is never used instead.
func (a *Agreement) lastCheckpoint(ctx context.Context, key hpke.PrivateKey) (Checkpoint, uint64, error) {
	dir, err := a.list()
	if err != nil {
		return Checkpoint{}, 0, err
	}
	end, err := a.entries.last(ctx)
	if err != nil {
		return Checkpoint{}, 0, err
	}
	const page = 100
	for end > 0 {
		after := end - min(end, page)
		all, err := a.entries.list(ctx, after, int(end-after))
		if err != nil {
			return Checkpoint{}, 0, err
		}
		for i := len(all) - 1; i >= 0; i-- {
			x := all[i]
			if x.Answer != rules.Accepted {
				continue
			}
			// It was verified when it was decided. One that no longer verifies
			// belongs to a hospital since removed from the list: a listed
			// hospital's signing key never changes.
			e, err := envelope.Verify(x.Bytes, dir)
			if err != nil {
				continue
			}
			if h := e.Header(); h.Type != checkpointType || h.Hospital != a.name {
				continue
			}
			c, err := openCheckpoint(e, a.name, key)
			if err != nil {
				return Checkpoint{}, 0, fmt.Errorf("the last agreed checkpoint, position %d, cannot be read: %w", x.Position, err)
			}
			return c, x.Position, nil
		}
		end = after
	}
	return Checkpoint{}, 0, nil
}

// AuditCheck is what CheckAudit found.
type AuditCheck struct {
	Lines    int64 // in this hospital's chain
	Head     [sha256.Size]byte
	Agreed   Checkpoint // the last agreed checkpoint
	Position uint64     // its position. 0: none agreed yet
}

// CheckAudit checks this hospital's audit chain, then compares it with the
// last checkpoint of it the hospitals agreed on. key opens the checkpoint. A
// changed or missing line, or a chain written again, is an *audit.BreakError
// that names the line.
func (a *Agreement) CheckAudit(ctx context.Context, trail *audit.Log, key hpke.PrivateKey) (AuditCheck, error) {
	var c AuditCheck
	var err error
	if c.Agreed, c.Position, err = a.lastCheckpoint(ctx, key); err != nil {
		return c, err
	}
	if c.Position == 0 {
		c.Lines, c.Head, err = trail.Check(ctx)
		return c, err
	}
	c.Lines, c.Head, err = trail.Compare(ctx, c.Agreed.Lines, c.Agreed.Fingerprint)
	if err != nil {
		return c, fmt.Errorf("compared with the agreed checkpoint at position %d: %w", c.Position, err)
	}
	return c, nil
}

// CheckpointAudit proposes this hospital's latest audit fingerprint, signed
// with signer and locked with key's public half. It answers once the entry is
// agreed and saved here. A chain that does not hold, or differs from the last
// agreed checkpoint, is not proposed: a new checkpoint would hide it. If the
// last checkpoint already says the same, it gives that one.
func (a *Agreement) CheckpointAudit(ctx context.Context, trail *audit.Log, signer ed25519.PrivateKey, key hpke.PrivateKey, now time.Time) (Result, error) {
	c, err := a.CheckAudit(ctx, trail, key)
	if err != nil {
		return Result{}, fmt.Errorf("no checkpoint proposed: %w", err)
	}
	if c.Lines == 0 {
		return Result{}, errors.New("no checkpoint proposed: the audit is empty")
	}
	if c.Position != 0 && c.Agreed == (Checkpoint{c.Lines, c.Head}) {
		d, err := a.Decision(ctx, c.Position)
		return Result{c.Position, d}, err
	}
	raw, err := sealCheckpoint(a.name, Checkpoint{c.Lines, c.Head}, signer, key.PublicKey(), now)
	if err != nil {
		return Result{}, err
	}
	position, err := a.Propose(ctx, raw)
	if err != nil {
		return Result{}, err
	}
	d, err := a.Decision(ctx, position)
	return Result{position, d}, err
}
