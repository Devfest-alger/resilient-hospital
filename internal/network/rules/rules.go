// Package rules decides on each agreed entry: accepted, disputed, or rejected
// with a reason. Every hospital runs Decide on the same entries in the same
// order, so every hospital reaches the same answers.
//
// An entry is either a sealed record (package envelope) or a new signed list
// of hospitals (ListPrefix, then the list file, #179). A list is accepted only
// if it correctly follows the last agreed list: signed by the majority that
// list's rule asks for, and newer.
//
// Decide reads no clock and no random number. What it knows of the past is in
// its own tables, which only Decide writes, inside the transaction that stores
// the entry. Its one outside input is the signed list of hospitals, for their
// signing keys: until changes to the list are agreed too, hospitals must hold
// the same version of it.
package rules

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
)

// ListPrefix starts an entry that carries a signed list of hospitals: no
// sealed record starts with it.
const ListPrefix = "resilient-hospital/list/v1\n"

// Answers.
const (
	Accepted = "accepted"
	Disputed = "disputed"
	Rejected = "rejected"
)

// Reasons for a rejection.
const (
	BadSignature = "bad_signature" // or a hospital that is not listed
	Malformed    = "malformed"
	TooLarge     = "too_large"
	IDReused     = "id_reused"     // the same entry ID, with other bytes
	UnknownFile  = "unknown_file"  // an access_request for a file nobody opened
	NoAccess     = "no_access"     // the hospital, or a receiver, has no access
	NotOwner     = "not_owner"     // it replaces another hospital's entry
	Outdated     = "outdated"      // it replaces something that is not current
	NotSupported = "not_supported" // access_revoke: not designed yet
	NotHospital  = "not_hospital"  // locked for a partner, or for no listed hospital
)

// Decision is the answer for one entry.
type Decision struct {
	Answer string `json:"answer"`
	Reason string `json:"reason,omitempty"`
}

func rejected(reason string) Decision { return Decision{Rejected, reason} }

// Schema creates the tables Decide keeps. Run it in the database that stores
// the entries.
const Schema = `
CREATE TABLE IF NOT EXISTS rule_files (
	file_id TEXT PRIMARY KEY,
	creator TEXT NOT NULL
) STRICT;
CREATE TABLE IF NOT EXISTS rule_access (
	file_id  TEXT NOT NULL,
	hospital TEXT NOT NULL,
	PRIMARY KEY (file_id, hospital)
) STRICT;
-- Every entry that was decided, by its ID. state is current, replaced,
-- disputed or rejected.
CREATE TABLE IF NOT EXISTS rule_entries (
	entry_id TEXT PRIMARY KEY,
	hash     BLOB NOT NULL,
	file_id  TEXT NOT NULL,
	hospital TEXT NOT NULL,
	type     TEXT NOT NULL,
	state    TEXT NOT NULL,
	answer   TEXT NOT NULL,
	reason   TEXT NOT NULL
) STRICT;
CREATE INDEX IF NOT EXISTS rule_entries_file ON rule_entries (file_id, type, state);
-- The agreed lists of hospitals, by version (#179).
CREATE TABLE IF NOT EXISTS rule_lists (
	version INTEGER PRIMARY KEY,
	file    BLOB NOT NULL
) STRICT;
-- The list this hospital trusted when the first list entry was decided: what
-- the first agreed list must follow. Kept by Reset, so deciding again from the
-- first entry gives the same answers.
CREATE TABLE IF NOT EXISTS rule_list_base (
	one  INTEGER PRIMARY KEY CHECK (one = 1),
	file BLOB NOT NULL
) STRICT;`

// Reset forgets every decision, before the entries are decided again from the
// first one.
func Reset(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM rule_files; DELETE FROM rule_access; DELETE FROM rule_entries; DELETE FROM rule_lists;`)
	return err
}

// Decide decides on the next agreed entry, and remembers what it changes. An
// error means the database failed: nothing was decided, try again.
//
// hash identifies the exact bytes. The same bytes twice are kept once by the
// caller; Decide still gives the same answer again.
func Decide(ctx context.Context, tx *sql.Tx, raw []byte, hash []byte, dir envelope.Directory) (Decision, error) {
	if file, ok := bytes.CutPrefix(raw, []byte(ListPrefix)); ok {
		return decideList(ctx, tx, file, dir)
	}
	e, err := envelope.Verify(raw, dir)
	switch {
	case errors.Is(err, envelope.ErrTooLarge):
		return rejected(TooLarge), nil
	case errors.Is(err, envelope.ErrSignature):
		return rejected(BadSignature), nil
	case err != nil:
		return rejected(Malformed), nil
	}
	h := e.Header()
	d := &decider{ctx: ctx, tx: tx, h: h}

	// Decided before: the same answer. Other bytes under the same ID are refused.
	var oldHash []byte
	var old Decision
	err = tx.QueryRowContext(ctx, `SELECT hash, answer, reason FROM rule_entries WHERE entry_id = ?`, h.EntryID).
		Scan(&oldHash, &old.Answer, &old.Reason)
	if err == nil {
		if slices.Equal(oldHash, hash) {
			return old, nil
		}
		return rejected(IDReused), nil // not remembered: the first one keeps the ID
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Decision{}, err
	}

	// Only hospitals of the signed list hold an entry's key (issue #51). The
	// directory answers SigningKey for hospitals only, so a receiver it does
	// not know is a partner or a stranger. Without this, an access_grant would
	// put a partner in rule_access and later entries would be locked for it.
	// A refused grant gives nobody access.
	for _, r := range e.Receivers() {
		if _, ok := dir.SigningKey(r); !ok {
			refused := rejected(NotHospital)
			if err := d.remember(hash, refused); err != nil {
				return Decision{}, err
			}
			return refused, nil
		}
	}

	decision, err := d.decide(e)
	if err == nil {
		err = d.remember(hash, decision)
	}
	if err == nil && decision.Answer == Accepted && h.Type == "access_grant" {
		err = d.grant(e.Receivers())
	}
	if err != nil {
		return Decision{}, err
	}
	return decision, nil
}

type decider struct {
	ctx      context.Context
	tx       *sql.Tx
	h        envelope.Header
	replaces []old // what the entry replaces, once checked
	opens    bool  // it opens its file
}

type old struct{ id, hospital, typ, state string }

func (d *decider) decide(e *envelope.Entry) (Decision, error) {
	h := d.h
	var creator string
	err := d.tx.QueryRowContext(d.ctx, `SELECT creator FROM rule_files WHERE file_id = ?`, h.FileID).Scan(&creator)
	switch {
	case errors.Is(err, sql.ErrNoRows) && h.Type == "access_request":
		return rejected(UnknownFile), nil
	case errors.Is(err, sql.ErrNoRows):
		d.opens = true // the author's hospital has access
	case err != nil:
		return Decision{}, err
	}
	if h.Type == "access_revoke" {
		return rejected(NotSupported), nil
	}

	has := func(hospital string) (bool, error) {
		if d.opens {
			return hospital == h.Hospital, nil
		}
		var n int
		err := d.tx.QueryRowContext(d.ctx, `SELECT COUNT(*) FROM rule_access WHERE file_id = ? AND hospital = ?`, h.FileID, hospital).Scan(&n)
		return n > 0, err
	}
	ok, err := has(h.Hospital)
	if err != nil {
		return Decision{}, err
	}
	if !ok && h.Type != "access_request" {
		return rejected(NoAccess), nil
	}
	// Locked only for hospitals that already have access, or a careless sender
	// could leak a file. Giving access is what access_grant is for. A request
	// is also locked for the hospital that asks.
	if h.Type != "access_grant" {
		for _, r := range e.Receivers() {
			ok, err := has(r)
			if err != nil {
				return Decision{}, err
			}
			if !ok && !(h.Type == "access_request" && r == h.Hospital) {
				return rejected(NoAccess), nil
			}
		}
	}

	for _, id := range h.Replaces {
		var o old
		var file string
		err := d.tx.QueryRowContext(d.ctx, `SELECT entry_id, file_id, hospital, type, state FROM rule_entries WHERE entry_id = ?`, id).
			Scan(&o.id, &file, &o.hospital, &o.typ, &o.state)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && (file != h.FileID || o.state == "rejected")) {
			return rejected(Outdated), nil
		}
		if err != nil {
			return Decision{}, err
		}
		d.replaces = append(d.replaces, o)
	}
	// Only the hospital that wrote an entry corrects it. A summary is shared.
	if h.Type != "summary" {
		for _, o := range d.replaces {
			if o.hospital != h.Hospital {
				return rejected(NotOwner), nil
			}
		}
	}

	if h.Type == "summary" {
		for _, o := range d.replaces {
			if o.typ != "summary" {
				return rejected(Outdated), nil
			}
		}
		// Written from an old version: kept, to be checked by people. A later
		// summary that lists the current one and the disputed ones ends it.
		var current string
		err := d.tx.QueryRowContext(d.ctx, `SELECT entry_id FROM rule_entries WHERE file_id = ? AND type = 'summary' AND state = 'current'`, h.FileID).Scan(&current)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Decision{}, err
		}
		if current != "" && !slices.ContainsFunc(d.replaces, func(o old) bool { return o.id == current }) {
			return Decision{Answer: Disputed, Reason: "replaces " + current + " is missing"}, nil
		}
		return Decision{Answer: Accepted}, nil
	}
	for _, o := range d.replaces {
		if o.state != "current" || o.typ != h.Type {
			return rejected(Outdated), nil
		}
	}
	return Decision{Answer: Accepted}, nil
}

// remember writes what a decision changes.
func (d *decider) remember(hash []byte, decision Decision) error {
	h := d.h
	exec := func(q string, args ...any) error {
		_, err := d.tx.ExecContext(d.ctx, q, args...)
		return err
	}
	state := map[string]string{Accepted: "current", Disputed: "disputed", Rejected: "rejected"}[decision.Answer]
	if err := exec(`INSERT INTO rule_entries (entry_id, hash, file_id, hospital, type, state, answer, reason) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		h.EntryID, hash, h.FileID, h.Hospital, h.Type, state, decision.Answer, decision.Reason); err != nil {
		return err
	}
	if decision.Answer != Accepted {
		return nil
	}
	if d.opens {
		if err := exec(`INSERT INTO rule_files (file_id, creator) VALUES (?, ?)`, h.FileID, h.Hospital); err != nil {
			return err
		}
		if err := exec(`INSERT INTO rule_access (file_id, hospital) VALUES (?, ?)`, h.FileID, h.Hospital); err != nil {
			return err
		}
	}
	for _, o := range d.replaces {
		if err := exec(`UPDATE rule_entries SET state = 'replaced' WHERE entry_id = ?`, o.id); err != nil {
			return err
		}
	}
	return nil
}

// grant gives access to an accepted access_grant's receivers.
func (d *decider) grant(receivers []string) error {
	for _, r := range receivers {
		if _, err := d.tx.ExecContext(d.ctx, `INSERT OR IGNORE INTO rule_access (file_id, hospital) VALUES (?, ?)`, d.h.FileID, r); err != nil {
			return fmt.Errorf("grant: %w", err)
		}
	}
	return nil
}

// decideList accepts a signed list that follows the last agreed one.
func decideList(ctx context.Context, tx *sql.Tx, file []byte, dir envelope.Directory) (Decision, error) {
	last, err := AgreedList(ctx, tx)
	if err != nil {
		return Decision{}, err
	}
	if last == nil {
		// The first list entry: it follows the list this hospital trusts,
		// remembered once, for good.
		held, ok := dir.(interface{ File() []byte })
		if !ok {
			return Decision{}, errors.New("rules: no list of hospitals to follow")
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO rule_list_base (one, file) VALUES (1, ?)`, held.File()); err != nil {
			return Decision{}, err
		}
		if err := tx.QueryRowContext(ctx, `SELECT file FROM rule_list_base`).Scan(&last); err != nil {
			return Decision{}, err
		}
	}
	current, err := directory.Load(last)
	if err != nil {
		return Decision{}, fmt.Errorf("rules: the last agreed list: %w", err)
	}
	next, err := current.Update(file)
	switch {
	case errors.Is(err, directory.ErrSignatures):
		return rejected(BadSignature), nil
	case errors.Is(err, directory.ErrVersion), err == nil && next == current:
		return rejected(Outdated), nil
	case err != nil:
		return rejected(Malformed), nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO rule_lists (version, file) VALUES (?, ?)`, next.Version(), next.File()); err != nil {
		return Decision{}, err
	}
	return Decision{Answer: Accepted}, nil
}

// AgreedList is the last agreed list of hospitals, or nil before any.
func AgreedList(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) ([]byte, error) {
	var file []byte
	err := q.QueryRowContext(ctx, `SELECT file FROM rule_lists ORDER BY version DESC LIMIT 1`).Scan(&file)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return file, err
}
