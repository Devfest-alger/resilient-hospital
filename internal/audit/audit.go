// Package audit keeps the record of every access to patient data. Each line
// holds the fingerprint of the line before it, so a changed, removed or
// reordered line breaks the chain and Check names where.
//
// Two layers keep lines from being changed: the program has no way to update
// or delete one, and the database refuses UPDATE and DELETE with triggers. The
// triggers do not stop someone who owns the database file, which is why the
// chain exists.
//
// Lines removed from the very end, or a whole chain written again with new
// fingerprints, leave a valid chain. Compare finds them against a checkpoint
// the other hospitals agreed on (specification M0-06), up to that checkpoint.
package audit

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/fxamacker/cbor/v2"
	_ "modernc.org/sqlite" // pure Go driver, as the specification chooses
)

const (
	label    = "resilient-hospital/audit/v1"
	maxField = 256
	// A reason holds what was read and up to 200 typed characters, in any
	// script: four bytes each at most, and the part saying what was read.
	maxReason = 1024
	maxRecips = 16
)

// Decisions a line can record.
const (
	Allowed = "allowed"
	Denied  = "denied"
)

var (
	// ErrReasonRequired means a view was asked for without a reason. The
	// attempt is recorded as denied before this error is returned.
	ErrReasonRequired = errors.New("audit: a reason for access is required")
	ErrInvalid        = errors.New("audit: invalid audit record")
)

// reasonActions are the actions that need a stated reason: Law 25-11,
// article 41 bis 3, asks the log for the motive of each access.
var reasonActions = map[string]bool{"view": true, "read": true, "export": true, "emergency": true}

// Record is what the caller says happened.
type Record struct {
	Who        string // staff number, never a name
	Role       string
	Patient    string // patient file ID, may be empty for a non-patient action
	Action     string
	Decision   string   // Allowed or Denied
	Reason     string   // why the access was made
	Recipients []string // hospitals or people who received data, if any
}

// Line is a stored Record with its place in the chain.
type Line struct {
	Record
	Seq  int64
	At   int64 // Unix seconds
	Prev [sha256.Size]byte
	Hash [sha256.Size]byte
}

// Log is an append-only audit log in a SQLite database.
type Log struct {
	mu  sync.Mutex
	db  *sql.DB
	Now func() time.Time // for tests; defaults to time.Now
}

const schema = `
CREATE TABLE IF NOT EXISTS audit_log (
	seq        INTEGER PRIMARY KEY,
	at         INTEGER NOT NULL,
	who        TEXT NOT NULL,
	role       TEXT NOT NULL,
	patient    TEXT NOT NULL,
	action     TEXT NOT NULL,
	decision   TEXT NOT NULL,
	reason     TEXT NOT NULL,
	recipients TEXT NOT NULL,
	prev       BLOB NOT NULL,
	hash       BLOB NOT NULL
);
CREATE TRIGGER IF NOT EXISTS audit_no_update BEFORE UPDATE ON audit_log
BEGIN SELECT RAISE(ABORT, 'audit log is append only'); END;
CREATE TRIGGER IF NOT EXISTS audit_no_delete BEFORE DELETE ON audit_log
BEGIN SELECT RAISE(ABORT, 'audit log is append only'); END;
`

// Open opens the log at path and makes it if it does not exist.
func Open(path string) (*Log, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // one writer: the chain is a single sequence
	for _, q := range []string{"PRAGMA busy_timeout = 5000", schema} {
		if _, err := db.Exec(q); err != nil {
			db.Close()
			return nil, fmt.Errorf("audit: %w", err)
		}
	}
	return &Log{db: db, Now: time.Now}, nil
}

// Close closes the database.
func (l *Log) Close() error { return l.db.Close() }

func (r Record) validate() error {
	for name, v := range map[string]string{"who": r.Who, "role": r.Role, "action": r.Action} {
		if strings.TrimSpace(v) == "" {
			return fmt.Errorf("%w: %s is required", ErrInvalid, name)
		}
	}
	if r.Decision != Allowed && r.Decision != Denied {
		return fmt.Errorf("%w: decision must be %q or %q", ErrInvalid, Allowed, Denied)
	}
	if len(r.Recipients) > maxRecips {
		return fmt.Errorf("%w: too many recipients", ErrInvalid)
	}
	for _, v := range append([]string{r.Who, r.Role, r.Patient, r.Action}, r.Recipients...) {
		if len(v) > maxField {
			return fmt.Errorf("%w: a field is too long", ErrInvalid)
		}
	}
	if len(r.Reason) > maxReason {
		return fmt.Errorf("%w: the reason is too long", ErrInvalid)
	}
	return nil
}

// Append adds a line. A view-type action without a reason is refused, and the
// refusal is recorded as a denied line first.
func (l *Log) Append(ctx context.Context, r Record) (Line, error) {
	if err := r.validate(); err != nil {
		return Line{}, err
	}
	refused := false
	if reasonActions[r.Action] && strings.TrimSpace(r.Reason) == "" {
		refused = true
		r.Decision, r.Reason = Denied, "refused: no reason for access given"
	}
	line, err := l.append(ctx, r)
	if err != nil {
		return Line{}, err
	}
	if refused {
		return line, ErrReasonRequired
	}
	return line, nil
}

func (l *Log) append(ctx context.Context, r Record) (Line, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r.Recipients == nil {
		r.Recipients = []string{}
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return Line{}, err
	}
	defer tx.Rollback()

	var prevSeq int64
	prev := make([]byte, sha256.Size)
	switch err := tx.QueryRowContext(ctx, `SELECT seq, hash FROM audit_log ORDER BY seq DESC LIMIT 1`).Scan(&prevSeq, &prev); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return Line{}, err
	}
	line := Line{Record: r, Seq: prevSeq + 1, At: l.Now().Unix()}
	copy(line.Prev[:], prev)
	line.Hash = line.fingerprint()

	recips, _ := json.Marshal(r.Recipients)
	_, err = tx.ExecContext(ctx,
		`INSERT INTO audit_log(seq, at, who, role, patient, action, decision, reason, recipients, prev, hash)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		line.Seq, line.At, r.Who, r.Role, r.Patient, r.Action, r.Decision, r.Reason, string(recips), line.Prev[:], line.Hash[:])
	if err != nil {
		return Line{}, err
	}
	return line, tx.Commit()
}

var enc = func() cbor.EncMode {
	m, err := cbor.CoreDetEncOptions().EncMode()
	if err != nil {
		panic(err)
	}
	return m
}()

// fingerprint is SHA-256 over every field of the line, including the previous
// fingerprint. CBOR keeps the fields apart, so moving text from one field to
// another changes the result.
func (l Line) fingerprint() [sha256.Size]byte {
	recips := l.Recipients
	if recips == nil {
		recips = []string{}
	}
	b, err := enc.Marshal([]any{label, l.Seq, l.At, l.Who, l.Role, l.Patient, l.Action, l.Decision, l.Reason, recips, l.Prev[:]})
	if err != nil {
		panic(err) // strings, integers and bytes always encode
	}
	return sha256.Sum256(b)
}

// BreakError names the first line where the chain does not hold.
type BreakError struct {
	Seq    int64
	Reason string
}

func (e *BreakError) Error() string { return fmt.Sprintf("audit: line %d: %s", e.Seq, e.Reason) }

// Check walks the whole chain. It returns how many lines it checked and the
// fingerprint of the last one, or a *BreakError naming the first bad line.
func (l *Log) Check(ctx context.Context) (n int64, head [sha256.Size]byte, err error) {
	n, head, _, err = l.walk(ctx, 0)
	return n, head, err
}

// Compare checks the chain, then that its line number lines still has the
// fingerprint a checkpoint recorded. A *BreakError names the first bad line,
// the first missing one, or the checkpoint's line when the lines up to it were
// all written again. Lines after the checkpoint are only checked as a chain.
func (l *Log) Compare(ctx context.Context, lines int64, fingerprint [sha256.Size]byte) (n int64, head [sha256.Size]byte, err error) {
	if lines < 1 {
		return 0, head, fmt.Errorf("%w: a checkpoint covers at least one line", ErrInvalid)
	}
	n, head, at, err := l.walk(ctx, lines)
	switch {
	case err != nil:
		return n, head, err
	case n < lines:
		return n, head, &BreakError{n + 1, fmt.Sprintf("missing: the agreed checkpoint covers %d lines, only %d are here", lines, n)}
	case at != fingerprint:
		return n, head, &BreakError{lines, fmt.Sprintf("lines 1 to %d differ from the agreed checkpoint: the audit was written again", lines)}
	}
	return n, head, nil
}

// walk checks the whole chain, and also returns the fingerprint of line at.
func (l *Log) walk(ctx context.Context, at int64) (n int64, head, atHash [sha256.Size]byte, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	rows, err := l.db.QueryContext(ctx,
		`SELECT seq, at, who, role, patient, action, decision, reason, recipients, prev, hash FROM audit_log ORDER BY rowid`)
	if err != nil {
		return 0, head, atHash, err
	}
	defer rows.Close()

	var want int64 = 1
	var prev [sha256.Size]byte
	for rows.Next() {
		var line Line
		var recips string
		var prevB, hashB []byte
		if err := rows.Scan(&line.Seq, &line.At, &line.Who, &line.Role, &line.Patient, &line.Action,
			&line.Decision, &line.Reason, &recips, &prevB, &hashB); err != nil {
			return n, head, atHash, &BreakError{want, "cannot be read"}
		}
		if line.Seq != want {
			return n, head, atHash, &BreakError{want, fmt.Sprintf("expected line %d but found %d: a line was removed or moved", want, line.Seq)}
		}
		if json.Unmarshal([]byte(recips), &line.Recipients) != nil || len(prevB) != sha256.Size || len(hashB) != sha256.Size {
			return n, head, atHash, &BreakError{line.Seq, "stored fields are damaged"}
		}
		copy(line.Prev[:], prevB)
		copy(line.Hash[:], hashB)
		if line.Prev != prev {
			return n, head, atHash, &BreakError{line.Seq, "does not follow the line before it"}
		}
		if line.fingerprint() != line.Hash {
			return n, head, atHash, &BreakError{line.Seq, "content does not match its fingerprint: the line was changed"}
		}
		prev, head = line.Hash, line.Hash
		if line.Seq == at {
			atHash = line.Hash
		}
		want++
		n++
	}
	return n, head, atHash, rows.Err()
}
