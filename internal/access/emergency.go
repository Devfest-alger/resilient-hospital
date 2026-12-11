package access

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/cedar-policy/cedar-go"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"

	_ "modernc.org/sqlite"
)

const (
	// EmergencyLimit is how many emergency requests one hospital may make in
	// one hour. The same doctor asking again for the same patient is not
	// counted, so a lost answer costs nothing.
	EmergencyLimit = 10

	// ReviewWithin is how soon the holding hospital must review an access.
	ReviewWithin = 24 * time.Hour
)

var (
	// ErrTooMany means the hourly limit is reached. The doctor must be told to
	// telephone instead.
	ErrTooMany = errors.New("access: too many emergency requests this hour")
	// ErrUnavailable means the hospital could not read its own records.
	ErrUnavailable = errors.New("access: records cannot be read now")
	// ErrNoAlert means there is no such access waiting for a review.
	ErrNoAlert = errors.New("access: no such emergency access to review")
)

// Items is one list of the summary. Not recorded and recorded as empty are
// different: neither may ever be shown as "no allergies".
type Items struct {
	Recorded bool     `json:"recorded"`
	Items    []string `json:"items"`
}

// Summary is all that an emergency gives. It has no place for anything else.
type Summary struct {
	Allergies  Items  `json:"allergies"`
	BloodGroup string `json:"blood_group"` // empty: not recorded
	Medicines  Items  `json:"medicines"`
	Conditions Items  `json:"conditions"`
	// Disputed means two versions exist. The lists then hold both.
	Disputed bool `json:"disputed"`
}

// EmergencyAnswer is what a hospital answers. Known is false when it holds no
// file for this patient.
type EmergencyAnswer struct {
	Known   bool    `json:"known"`
	Summary Summary `json:"summary"`
}

// EmergencyRequest is what a doctor asks, for an unconscious patient.
type EmergencyRequest struct {
	Requester string // from the authenticated connection, never from the message
	FileID    string
	Who       string // staff number
	Role      string // must be "doctor"
	Doctor    string // the doctor's name
	Reason    string
}

// Summaries reads the summary of a file. ok is false if this hospital does not
// hold the file.
type Summaries interface {
	EmergencySummary(ctx context.Context, fileID string) (s Summary, ok bool, err error)
}

// Emergency answers emergency requests at the hospital holding the files.
type Emergency struct {
	checker   *Checker
	summaries Summaries
	db        *sql.DB
}

const emergencySchema = `
CREATE TABLE IF NOT EXISTS emergency_access (
	id          INTEGER PRIMARY KEY,
	at          INTEGER NOT NULL,
	hospital    TEXT NOT NULL,
	file_id     TEXT NOT NULL,
	who         TEXT NOT NULL,
	doctor      TEXT NOT NULL,
	reason      TEXT NOT NULL,
	reviewed_at INTEGER NOT NULL DEFAULT 0,
	reviewed_by TEXT NOT NULL DEFAULT '',
	verdict     TEXT NOT NULL DEFAULT '',
	note        TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS emergency_recent ON emergency_access(hospital, at);
`

// OpenEmergency keeps the accesses to review in the database at path.
func OpenEmergency(path string, c *Checker, s Summaries) (*Emergency, error) {
	if c == nil || s == nil {
		return nil, errors.New("access: a checker and summaries are required")
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=synchronous(FULL)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // counting and adding are one step
	if _, err := db.Exec(emergencySchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("access: emergency database: %w", err)
	}
	return &Emergency{c, s, db}, nil
}

// Close closes the database.
func (e *Emergency) Close() error { return e.db.Close() }

// Ask answers a request. Before anything is returned, the access is waiting
// for a review and written in the audit log.
func (e *Emergency) Ask(ctx context.Context, req EmergencyRequest) (EmergencyAnswer, error) {
	answer, refusal := e.decide(ctx, req)
	asRequest := Request{Requester: req.Requester, FileID: req.FileID, Who: req.Who, Role: req.Role, Reason: req.Reason}
	if err := e.checker.record(ctx, "emergency", asRequest, refusal); err != nil {
		return EmergencyAnswer{}, ErrDenied
	}
	switch {
	case refusal == nil:
		return answer, nil
	case errors.Is(refusal, ErrTooMany):
		return EmergencyAnswer{}, ErrTooMany
	case errors.Is(refusal, ErrUnavailable):
		return EmergencyAnswer{}, ErrUnavailable
	}
	return EmergencyAnswer{}, ErrDenied
}

func (e *Emergency) decide(ctx context.Context, req EmergencyRequest) (EmergencyAnswer, error) {
	_, entities, requester, file, err := e.checker.identify(Request{Requester: req.Requester, FileID: req.FileID, Who: req.Who, Role: req.Role, Reason: req.Reason})
	if err != nil {
		return EmergencyAnswer{}, err
	}
	err = e.checker.rules.allows(entities, cedar.Request{
		Principal: requester,
		Action:    cedar.NewEntityUID("Action", "emergency"),
		Resource:  file,
		Context: cedar.NewRecord(cedar.RecordMap{
			"doctor": cedar.String(strings.TrimSpace(req.Doctor)),
			"role":   cedar.String(strings.TrimSpace(req.Role)),
			"reason": cedar.String(strings.TrimSpace(req.Reason)),
		}),
	})
	if err != nil {
		return EmergencyAnswer{}, err
	}
	// Before looking: asking about unknown files counts too, or a hospital
	// could find out who is a patient here.
	if err := e.alert(ctx, req); err != nil {
		return EmergencyAnswer{}, err
	}
	s, known, err := e.summaries.EmergencySummary(ctx, req.FileID)
	if err != nil {
		return EmergencyAnswer{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if !known {
		return EmergencyAnswer{}, nil
	}
	return EmergencyAnswer{Known: true, Summary: s}, nil
}

// alert adds an access to review, unless the hourly limit is reached.
func (e *Emergency) alert(ctx context.Context, req EmergencyRequest) error {
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("cannot alert: %w", err)
	}
	defer tx.Rollback()
	now := e.checker.now()
	since := now.Add(-time.Hour).Unix()

	var again bool
	err = tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM emergency_access WHERE hospital = ? AND file_id = ? AND who = ? AND at > ? AND reviewed_at = 0)`,
		req.Requester, req.FileID, field(req.Who), since).Scan(&again)
	if err != nil {
		return fmt.Errorf("cannot alert: %w", err)
	}
	if again {
		return nil
	}
	var recent int
	err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM emergency_access WHERE hospital = ? AND at > ?`, req.Requester, since).Scan(&recent)
	if err != nil {
		return fmt.Errorf("cannot alert: %w", err)
	}
	if recent >= EmergencyLimit {
		return ErrTooMany
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO emergency_access(at, hospital, file_id, who, doctor, reason) VALUES (?,?,?,?,?,?)`,
		now.Unix(), req.Requester, req.FileID, field(req.Who), field(req.Doctor), field(req.Reason))
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		return fmt.Errorf("cannot alert: %w", err)
	}
	slog.Warn("emergency access: review it within 24 hours", "from", req.Requester)
	return nil
}

// Alert is an emergency access waiting for a review.
type Alert struct {
	ID       int64
	At       time.Time
	Due      time.Time
	Overdue  bool
	Hospital string
	FileID   string
	Who      string
	Doctor   string
	Reason   string
}

// Alerts lists the accesses not reviewed yet, oldest first.
func (e *Emergency) Alerts(ctx context.Context) ([]Alert, error) {
	rows, err := e.db.QueryContext(ctx,
		`SELECT id, at, hospital, file_id, who, doctor, reason FROM emergency_access WHERE reviewed_at = 0 ORDER BY at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Alert
	for rows.Next() {
		var a Alert
		var at int64
		if err := rows.Scan(&a.ID, &at, &a.Hospital, &a.FileID, &a.Who, &a.Doctor, &a.Reason); err != nil {
			return nil, err
		}
		a.At = time.Unix(at, 0)
		a.Due = a.At.Add(ReviewWithin)
		a.Overdue = e.checker.now().After(a.Due)
		out = append(out, a)
	}
	return out, rows.Err()
}

// Review records what a person of this hospital thinks of an access.
func (e *Emergency) Review(ctx context.Context, id int64, by, role string, justified bool, note string) error {
	if strings.TrimSpace(by) == "" || strings.TrimSpace(role) == "" {
		return errors.New("access: the person reviewing must be named")
	}
	if !justified && strings.TrimSpace(note) == "" {
		return errors.New("access: say why the access was not justified")
	}
	verdict := "justified"
	if !justified {
		verdict = "not justified"
	}
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var file, hospital string
	err = tx.QueryRowContext(ctx, `SELECT file_id, hospital FROM emergency_access WHERE id = ? AND reviewed_at = 0`, id).Scan(&file, &hospital)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoAlert
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE emergency_access SET reviewed_at = ?, reviewed_by = ?, verdict = ?, note = ? WHERE id = ?`,
		e.checker.now().Unix(), by, verdict, note, id); err != nil {
		return err
	}
	// Recorded before it counts: a review nobody can see is not one.
	if _, err := e.checker.audit.Append(ctx, audit.Record{
		Who: field(by), Role: field(role), Patient: file, Action: "emergency_review", Decision: audit.Allowed,
		Reason: field(verdict + ", asked by " + hospital + ": " + note),
	}); err != nil {
		return err
	}
	return tx.Commit()
}
