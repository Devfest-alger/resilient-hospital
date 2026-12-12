package shared

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/agree"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
	"github.com/fxamacker/cbor/v2"
)

// Paper (#46): when the network is dead, a transfer's two entries travel
// printed with the patient, as QR codes: first the access given to the
// receiving hospital, then the transfer entry. Both are the exact sealed,
// signed bytes, so the receiver checks who signed them against the signed
// list, opens what is locked for it, and submits them for agreement later.
// Agreement keeps an entry once, by its bytes: printed and sent, it exists
// once; its author destroyed, it is still signed by its author.

var (
	ErrNoPaper  = errors.New("shared: no entries to print for this transfer")
	ErrNotEntry = errors.New("shared: not a signed entry of a listed hospital")
)

// PaperEntries returns, for a transfer to peer, the latest access this
// hospital gave peer to file, then the latest transfer entry it wrote in it:
// agreed or still waiting.
func (f *Files) PaperEntries(ctx context.Context, file, peer string) ([][]byte, error) {
	m, err := f.members()
	if err != nil {
		return nil, err
	}
	var all [][]byte
	err = f.scan(ctx, func(a agree.Entry, h envelope.Header) {
		if h.FileID == file {
			all = append(all, a.Bytes)
		}
	})
	if err != nil {
		return nil, err
	}
	queued, err := f.waiting(ctx, file)
	if err != nil {
		return nil, err
	}
	for _, q := range queued {
		all = append(all, q.Bytes)
	}
	var grant, transfer []byte
	for _, raw := range all {
		v, err := envelope.Verify(raw, m)
		if err != nil || v.Header().Hospital != f.keys.Hospital {
			continue
		}
		switch h := v.Header(); {
		case h.Type == "access_grant" && slices.Contains(v.Receivers(), peer):
			grant = raw
		case h.Type == "transfer":
			transfer = raw
		}
	}
	if grant == nil || transfer == nil {
		return nil, ErrNoPaper
	}
	return [][]byte{grant, transfer}, nil
}

// PaperView is what a scanned entry shows, before it is submitted.
type PaperView struct {
	EntryID   string   `json:"entry_id"`
	FileID    string   `json:"file_id"`
	Type      string   `json:"type"`
	SignedBy  string   `json:"signed_by"` // the hospital whose key signed it, from our signed list
	Author    string   `json:"author"`
	CreatedAt int64    `json:"created_at"`
	Receivers []string `json:"receivers"`
	Readable  bool     `json:"readable"` // locked for this hospital
	Text      string   `json:"text,omitempty"`
	Patient   *Patient `json:"patient,omitempty"`
	Keys      int      `json:"keys,omitempty"` // an access: how many earlier entries it opens
	Here      string   `json:"here"`           // agreed, waiting, or new to this hospital
}

// ReadPaper checks a scanned entry: the exact bytes, signed by a hospital of
// our signed list. It opens it only if it is locked for this hospital:
// another hospital learns who wrote it and when, nothing of its content.
func (f *Files) ReadPaper(ctx context.Context, raw []byte) (PaperView, error) {
	m, err := f.members()
	if err != nil {
		return PaperView{}, err
	}
	v, err := envelope.Verify(raw, m)
	if err != nil {
		return PaperView{}, fmt.Errorf("%w: %v", ErrNotEntry, err)
	}
	h := v.Header()
	p := PaperView{EntryID: h.EntryID, FileID: h.FileID, Type: h.Type, SignedBy: h.Hospital, Author: h.Author,
		CreatedAt: h.CreatedAt, Receivers: v.Receivers()}
	if body, _, err := v.Open(f.keys.Hospital, f.keys.Sealing, f.now()); err == nil {
		var c content
		if cbor.Unmarshal(body, &c) == nil {
			p.Readable, p.Text, p.Patient, p.Keys = true, c.Text, c.Patient, len(c.Keys)
		}
	}
	p.Here, err = f.where(ctx, h.EntryID)
	return p, err
}

// where says whether this hospital already has an entry: agreed, waiting in
// its queue, or new.
func (f *Files) where(ctx context.Context, entryID string) (string, error) {
	var answer sql.NullString
	err := f.db.QueryRowContext(ctx, `SELECT answer FROM shared_queue WHERE entry_id = ?`, entryID).Scan(&answer)
	switch {
	case err == nil && answer.Valid:
		return "agreed", nil
	case err == nil:
		return Waiting, nil
	case !errors.Is(err, sql.ErrNoRows):
		return "", err
	}
	found := false
	err = f.scan(ctx, func(_ agree.Entry, h envelope.Header) {
		found = found || h.EntryID == entryID
	})
	if found {
		return "agreed", err
	}
	return "new", err
}

// SubmitPaper puts scanned entries in this hospital's queue, in the order
// given (the access first), to be agreed when the others answer. One it
// already has is left as it is.
func (f *Files) SubmitPaper(ctx context.Context, entries [][]byte) ([]Result, error) {
	m, err := f.members()
	if err != nil {
		return nil, err
	}
	var out []Result
	for _, raw := range entries {
		v, err := envelope.Verify(raw, m)
		if err != nil {
			return out, fmt.Errorf("%w: %v", ErrNotEntry, err)
		}
		h := v.Header()
		here, err := f.where(ctx, h.EntryID)
		if err != nil {
			return out, err
		}
		if here != "new" {
			out = append(out, Result{EntryID: h.EntryID, Decision: decisionOf(here)})
			continue
		}
		r, err := f.queue(ctx, h.EntryID, h.FileID, raw)
		if err != nil {
			return out, err
		}
		out = append(out, r)
	}
	return out, nil
}

// decisionOf is the answer for an entry this hospital already had: it is not
// sent again, and says where it is.
func decisionOf(here string) rules.Decision {
	return rules.Decision{Answer: "already_here", Reason: here}
}
