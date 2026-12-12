// Package quarantine holds records from other hospitals until a person
// decides. Nothing held reaches a patient's file. A one-digit mistake in a
// national number would otherwise merge two people.
//
// Everything fails closed: an error leaves the record held and the file
// unchanged.
package quarantine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Identity is what the sending hospital claims about the patient.
type Identity struct {
	NIN       string // national number
	Name      string
	BirthDate string // YYYY-MM-DD
	Sex       string
}

// Incoming is a record that arrived from another hospital.
type Incoming struct {
	From    string // sending hospital, from the signed entry
	EntryID string
	Type    string // for example "summary", "lab", "transfer"
	Claimed Identity
	OrderID string // a lab result names the order it answers
	Payload []byte
}

// Patient is a patient already in this hospital.
type Patient struct {
	ID string
	Identity
}

// Patients is the local patient index. The hospital core provides it.
type Patients interface {
	FindByNIN(ctx context.Context, nin string) (Patient, bool, error)
	Get(ctx context.Context, id string) (Patient, bool, error)
	Create(ctx context.Context, id Identity) (Patient, error)
}

// Orders knows which laboratory orders are open.
type Orders interface {
	IsOpen(ctx context.Context, patientID, orderID string) (bool, error)
}

// Recorder writes to the audit log, as `hospital audit` checks it.
type Recorder interface {
	Record(ctx context.Context, who, role, patient, action, decision, reason string) error
}

// Action a person takes on a held record.
type Action string

const (
	Link   Action = "link"   // add it to an existing local patient
	Create Action = "create" // make a new local patient from it
	Refuse Action = "refuse"
)

// Decision is what a person chose.
type Decision struct {
	Action     Action
	PatientID  string // for Link
	By, Role   string // staff number and role of the person
	Note       string
	AcceptDiff bool // Link although birth date or sex differ: the person checked
}

var (
	ErrNotFound        = errors.New("quarantine: no such held record")
	ErrAlreadyDecided  = errors.New("quarantine: already decided")
	ErrMismatch        = errors.New("quarantine: identity does not match the patient")
	ErrNoOpenOrder     = errors.New("quarantine: no open order for this laboratory result")
	ErrNoPatient       = errors.New("quarantine: no such local patient")
	ErrInvalid         = errors.New("quarantine: invalid input")
	ErrRecorderFailed  = errors.New("quarantine: could not record the decision")
	errIDChangedOnSend = errors.New("quarantine: same entry ID with different content")
)

// Store is the waiting area.
type Store struct {
	db       *sql.DB
	patients Patients
	orders   Orders
	audit    Recorder
	Now      func() time.Time
}

const schema = `
CREATE TABLE IF NOT EXISTS held (
	from_hospital TEXT NOT NULL, entry_id TEXT NOT NULL, type TEXT NOT NULL,
	nin TEXT NOT NULL, name TEXT NOT NULL, birth TEXT NOT NULL, sex TEXT NOT NULL,
	order_id TEXT NOT NULL, payload BLOB NOT NULL, received_at INTEGER NOT NULL,
	status TEXT NOT NULL DEFAULT 'held',   -- held, accepted, refused
	patient_id TEXT NOT NULL DEFAULT '',   -- set only once accepted
	decided_by TEXT NOT NULL DEFAULT '', decided_role TEXT NOT NULL DEFAULT '',
	decided_at INTEGER NOT NULL DEFAULT 0, note TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (from_hospital, entry_id)
);`

// Open opens the waiting area at path.
func Open(path string, p Patients, o Orders, a Recorder) (*Store, error) {
	if p == nil || o == nil || a == nil {
		return nil, fmt.Errorf("%w: patients, orders and audit are required", ErrInvalid)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, q := range []string{"PRAGMA busy_timeout = 5000", schema} {
		if _, err := db.Exec(q); err != nil {
			db.Close()
			return nil, err
		}
	}
	return &Store{db: db, patients: p, orders: o, audit: a, Now: time.Now}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Hold puts an incoming record in the waiting area. Receiving the same record
// again changes nothing. The same ID with other content is refused.
func (s *Store) Hold(ctx context.Context, in Incoming) error {
	if in.From == "" || in.EntryID == "" || in.Type == "" || len(in.Payload) == 0 {
		return fmt.Errorf("%w: sender, entry ID, type and payload are required", ErrInvalid)
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO held(from_hospital, entry_id, type, nin, name, birth, sex, order_id, payload, received_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?)`,
		in.From, in.EntryID, in.Type, in.Claimed.NIN, in.Claimed.Name, in.Claimed.BirthDate, in.Claimed.Sex, in.OrderID, in.Payload, s.Now().Unix())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	var same bool
	err = s.db.QueryRowContext(ctx,
		`SELECT type=? AND nin=? AND name=? AND birth=? AND sex=? AND order_id=? AND payload=? FROM held WHERE from_hospital=? AND entry_id=?`,
		in.Type, in.Claimed.NIN, in.Claimed.Name, in.Claimed.BirthDate, in.Claimed.Sex, in.OrderID, in.Payload, in.From, in.EntryID).Scan(&same)
	if err != nil {
		return err
	}
	if !same {
		return errIDChangedOnSend
	}
	return nil
}

// Held is a record waiting for a person.
type Held struct {
	Incoming
	ReceivedAt int64
}

// Pending lists what is waiting, oldest first.
func (s *Store) Pending(ctx context.Context) ([]Held, error) { return s.pending(ctx, -1, 0) }

// PendingPage bounds a staff HTTP response. Pending retains its library
// contract for callers that need all held entries.
func (s *Store) PendingPage(ctx context.Context, limit, offset int) ([]Held, error) {
	if limit < 1 || limit > 100 || offset < 0 || offset > 10000 {
		return nil, ErrInvalid
	}
	return s.pending(ctx, limit, offset)
}

func (s *Store) pending(ctx context.Context, limit, offset int) ([]Held, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT from_hospital, entry_id, type, nin, name, birth, sex, order_id, payload, received_at
		 FROM held WHERE status='held' ORDER BY received_at, from_hospital, entry_id LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Held
	for rows.Next() {
		var h Held
		if err := rows.Scan(&h.From, &h.EntryID, &h.Type, &h.Claimed.NIN, &h.Claimed.Name, &h.Claimed.BirthDate, &h.Claimed.Sex, &h.OrderID, &h.Payload, &h.ReceivedAt); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// Comparison shows the claimed identity beside the local patient with the same
// national number, so a person can see a mistake.
type Comparison struct {
	Claimed Identity
	Local   *Patient // nil when no local patient has that number
	// Differences names the fields that differ: "name", "birth_date", "sex".
	Differences []string
}

func (s *Store) get(ctx context.Context, from, id string) (Held, string, error) {
	var h Held
	var status string
	err := s.db.QueryRowContext(ctx,
		`SELECT from_hospital, entry_id, type, nin, name, birth, sex, order_id, payload, received_at, status
		 FROM held WHERE from_hospital=? AND entry_id=?`, from, id).
		Scan(&h.From, &h.EntryID, &h.Type, &h.Claimed.NIN, &h.Claimed.Name, &h.Claimed.BirthDate, &h.Claimed.Sex, &h.OrderID, &h.Payload, &h.ReceivedAt, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return h, "", ErrNotFound
	}
	return h, status, err
}

// Compare looks up the local patient for a held record.
func (s *Store) Compare(ctx context.Context, from, id string) (Comparison, error) {
	h, _, err := s.get(ctx, from, id)
	if err != nil {
		return Comparison{}, err
	}
	c := Comparison{Claimed: h.Claimed}
	p, ok, err := s.patients.FindByNIN(ctx, h.Claimed.NIN)
	if err != nil || !ok {
		return c, err
	}
	c.Local = &p
	c.Differences = differences(h.Claimed, p.Identity)
	return c, nil
}

func differences(a, b Identity) []string {
	var d []string
	if !strings.EqualFold(strings.TrimSpace(a.Name), strings.TrimSpace(b.Name)) {
		d = append(d, "name")
	}
	if a.BirthDate != b.BirthDate {
		d = append(d, "birth_date")
	}
	if !strings.EqualFold(a.Sex, b.Sex) {
		d = append(d, "sex")
	}
	return d
}

// Decide applies a person's decision. The decision and its author are saved
// and audited. Only Link and Create put the record in a patient's file.
func (s *Store) Decide(ctx context.Context, from, id string, d Decision) error {
	if d.By == "" || d.Role == "" {
		return fmt.Errorf("%w: the person deciding must be named", ErrInvalid)
	}
	h, status, err := s.get(ctx, from, id)
	if err != nil {
		return err
	}
	if status != "held" {
		return ErrAlreadyDecided
	}

	patientID, newStatus := "", "accepted"
	switch d.Action {
	case Refuse:
		newStatus = "refused"
	case Link:
		p, ok, err := s.patients.Get(ctx, d.PatientID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNoPatient
		}
		if diff := differences(h.Claimed, p.Identity); (contains(diff, "birth_date") || contains(diff, "sex")) && !d.AcceptDiff {
			return fmt.Errorf("%w: %s differ", ErrMismatch, strings.Join(diff, ", "))
		}
		if p.NIN != h.Claimed.NIN && !d.AcceptDiff {
			return fmt.Errorf("%w: national number differs", ErrMismatch)
		}
		patientID = p.ID
	case Create:
		// A new patient is made only from a claimed identity that no local
		// patient already has, or two files would exist for one person.
		if _, ok, err := s.patients.FindByNIN(ctx, h.Claimed.NIN); err != nil {
			return err
		} else if ok {
			return fmt.Errorf("%w: a local patient already has this national number", ErrMismatch)
		}
	default:
		return fmt.Errorf("%w: unknown action %q", ErrInvalid, d.Action)
	}

	// A laboratory result must answer an order that is still open.
	if newStatus == "accepted" && h.Type == "lab" {
		target := patientID
		if d.Action == Create {
			target = ""
		}
		open := false
		if target != "" && h.OrderID != "" {
			if open, err = s.orders.IsOpen(ctx, target, h.OrderID); err != nil {
				return err
			}
		}
		if !open {
			return ErrNoOpenOrder
		}
	}

	// Audit first: a decision nobody can see is not allowed to happen.
	if err := s.audit.Record(ctx, d.By, d.Role, patientID, "quarantine_"+string(d.Action), "allowed", d.Note); err != nil {
		return fmt.Errorf("%w: %v", ErrRecorderFailed, err)
	}
	if d.Action == Create {
		p, err := s.patients.Create(ctx, h.Claimed)
		if err != nil {
			return err
		}
		patientID = p.ID
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE held SET status=?, patient_id=?, decided_by=?, decided_role=?, decided_at=?, note=?
		 WHERE from_hospital=? AND entry_id=? AND status='held'`,
		newStatus, patientID, d.By, d.Role, s.Now().Unix(), d.Note, from, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrAlreadyDecided
	}
	return nil
}

func contains(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

// FileEntries returns what was accepted into a patient's file. Held and
// refused records never appear here.
func (s *Store) FileEntries(ctx context.Context, patientID string) ([]Incoming, error) {
	if patientID == "" {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT from_hospital, entry_id, type, nin, name, birth, sex, order_id, payload
		 FROM held WHERE status='accepted' AND patient_id=? ORDER BY decided_at, from_hospital, entry_id`, patientID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Incoming
	for rows.Next() {
		var in Incoming
		if err := rows.Scan(&in.From, &in.EntryID, &in.Type, &in.Claimed.NIN, &in.Claimed.Name, &in.Claimed.BirthDate, &in.Claimed.Sex, &in.OrderID, &in.Payload); err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

// Decided returns who decided a record and what they chose.
func (s *Store) Decided(ctx context.Context, from, id string) (by, role, status string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT decided_by, decided_role, status FROM held WHERE from_hospital=? AND entry_id=?`, from, id).Scan(&by, &role, &status)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return
}
