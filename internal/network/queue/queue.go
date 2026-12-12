// Package queue carries messages from this hospital to the others (issue #8).
// A message to a hospital that is down waits in the database, then arrives
// exactly once.
//
//   - A message is saved in the outbox in the same transaction as the change
//     that caused it: both are saved, or neither.
//   - One worker per hospital sends that hospital's messages in the order they
//     were written, and tries again after 1, 2, 4… seconds, at most MaxWait.
//     The outbox is in the database, so a restart goes on where it stopped.
//   - The receiver stores a message once, keyed by its sender and its ID, and
//     answers a receipt even for a repeat, so the sender stops.
//   - The sender's name comes from its key on the peer port, never from the
//     message: nothing a hospital says about itself is believed.
//
// Signed receipts come later. Shared record entries become final through Raft
// (#39): this queue only carries messages from one hospital to another.
package queue

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/oklog/ulid/v2"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/network/peer"
)

const (
	// Path is the peer port's route for messages.
	Path = "/peer/messages"
	// MaxBody is the largest content of one message.
	MaxBody = 64 << 10
	// maxMessage bounds a message on the wire: the content in base64, and the
	// other fields.
	maxMessage = MaxBody*4/3 + 4<<10
	maxReceipt = 4 << 10

	// KindNote is invented text, for tests and the test page (#24).
	KindNote = "note"
)

// States of an outgoing message.
const (
	Waiting   = "waiting"
	Delivered = "delivered"
	Failed    = "failed"
)

var (
	hospitalName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{0,31}$`)
	kindName     = regexp.MustCompile(`^[a-z][a-z0-9_.]{0,31}$`)

	// ErrInvalid is a message that can never be sent or received.
	ErrInvalid = errors.New("queue: invalid message")
)

// Message is what travels on the peer port.
type Message struct {
	ID   string `json:"id"`
	To   string `json:"to"`
	Kind string `json:"kind"`
	At   string `json:"at"`   // when it was written; told, not trusted
	Body []byte `json:"body"` // base64 in JSON
}

// Receipt answers a message. Stored is true for a repeat too: the message is
// stored here, once.
type Receipt struct {
	ID     string `json:"id"`
	Stored bool   `json:"stored"`
}

// Outgoing is one message of the outbox.
type Outgoing struct {
	ID        string    `json:"id"`
	To        string    `json:"to"`
	Kind      string    `json:"kind"`
	Body      []byte    `json:"body"`
	CreatedAt string    `json:"created_at"`
	State     string    `json:"state"`
	Attempts  int       `json:"attempts"`
	NextTry   time.Time `json:"next_try"`
	Error     string    `json:"error"`
	DoneAt    string    `json:"done_at"`
}

// Incoming is one message of the inbox.
type Incoming struct {
	From       string `json:"from"`
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Body       []byte `json:"body"`
	SentAt     string `json:"sent_at"`
	ReceivedAt string `json:"received_at"`
}

// Recorder is the audit log.
type Recorder interface {
	Append(ctx context.Context, r audit.Record) (audit.Line, error)
}

// checkBody checks the content of a message of a known kind.
func checkBody(kind string, body []byte) error {
	if len(body) > MaxBody {
		return fmt.Errorf("%w: content over %d bytes", ErrInvalid, MaxBody)
	}
	if kind == KindNote {
		if len(body) == 0 || !utf8.Valid(body) {
			return fmt.Errorf("%w: a note is text", ErrInvalid)
		}
		for _, r := range string(body) {
			if unicode.IsControl(r) && r != '\n' && r != '\t' {
				return fmt.Errorf("%w: a note holds no control characters", ErrInvalid)
			}
		}
	}
	return nil
}

// Enqueue saves a message from self to the hospital called to, inside tx:
// the message and the change that caused it are saved together. It returns
// the message's ID.
func Enqueue(ctx context.Context, tx *sql.Tx, self, to, kind string, body []byte, now time.Time) (string, error) {
	switch {
	case !hospitalName.MatchString(to):
		return "", fmt.Errorf("%w: %q is not a hospital name", ErrInvalid, to)
	case to == self:
		return "", fmt.Errorf("%w: a hospital does not write to itself", ErrInvalid)
	case !kindName.MatchString(kind):
		return "", fmt.Errorf("%w: kind %q", ErrInvalid, kind)
	}
	if err := checkBody(kind, body); err != nil {
		return "", err
	}
	id := ulid.Make().String()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO outbox (id, to_hospital, kind, body, created_at, state, next_try) VALUES (?, ?, ?, ?, ?, ?, 0)`,
		id, to, kind, body, now.UTC().Format(time.RFC3339), Waiting); err != nil {
		return "", err
	}
	return id, nil
}

// Queue sends this hospital's messages and receives the others'.
type Queue struct {
	DB   *sql.DB
	Self string
	// Call sends a request to a hospital's peer port: peer.Peer.Call, with
	// the hospital's address from the signed list.
	Call func(ctx context.Context, to string, body []byte) ([]byte, error)
	// Hospitals names the hospitals of the signed list, this one included.
	Hospitals func() ([]string, error)
	// Kinds are the kinds of message this hospital accepts. Receive adds
	// KindNote. A handler, if any, runs in the transaction that stores a new
	// message, so a repeat never runs it twice.
	Kinds map[string]func(ctx context.Context, tx *sql.Tx, m Incoming) error
	Audit Recorder
	// Every is how often an idle worker looks for new messages; MaxWait is
	// the longest wait between two tries. Defaults: one second, 30 seconds,
	// so a hospital that is down shows as such within 30 seconds (#9).
	Every, MaxWait time.Duration
	Logger         *slog.Logger
	Now            func() time.Time
}

func (q *Queue) now() time.Time {
	if q.Now != nil {
		return q.Now()
	}
	return time.Now()
}

func (q *Queue) every() time.Duration {
	if q.Every > 0 {
		return q.Every
	}
	return time.Second
}

func (q *Queue) maxWait() time.Duration {
	if q.MaxWait > 0 {
		return q.MaxWait
	}
	return 30 * time.Second
}

func (q *Queue) logger() *slog.Logger {
	if q.Logger != nil {
		return q.Logger
	}
	return slog.New(slog.DiscardHandler)
}

// Send writes a message in its own transaction, with its audit line.
func (q *Queue) Send(ctx context.Context, by, to, kind string, body []byte) (string, error) {
	tx, err := q.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	id, err := Enqueue(ctx, tx, q.Self, to, kind, body, q.now())
	if err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	if q.Audit != nil {
		if _, err := q.Audit.Append(ctx, audit.Record{
			Who: by, Role: "hospital", Action: "message_sent", Decision: audit.Allowed,
			Reason: kind + " " + id, Recipients: []string{to},
		}); err != nil {
			q.logger().Error("cannot record a message sent", "id", id, "err", err)
		}
	}
	return id, nil
}

// Run sends until ctx ends: one worker per hospital of the signed list. A
// hospital that leaves the list has its waiting messages failed.
func (q *Queue) Run(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	running := map[string]bool{}
	for {
		names, err := q.Hospitals()
		if err != nil {
			q.logger().Warn("cannot read the signed list: messages wait", "err", err)
		} else {
			for _, h := range names {
				if h != q.Self && !running[h] {
					running[h] = true
					wg.Go(func() { q.worker(ctx, h) })
				}
			}
			if err := q.failUnlisted(ctx, names); err != nil {
				q.logger().Error("outbox", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(q.every()):
		}
	}
}

// failUnlisted fails the waiting messages to a hospital not in the list:
// the network removed it, or it never was there.
func (q *Queue) failUnlisted(ctx context.Context, listed []string) error {
	rows, err := q.DB.QueryContext(ctx, `SELECT DISTINCT to_hospital FROM outbox WHERE state = ?`, Waiting)
	if err != nil {
		return err
	}
	var gone []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			rows.Close()
			return err
		}
		if !slices.Contains(listed, h) {
			gone = append(gone, h)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, h := range gone {
		if _, err := q.DB.ExecContext(ctx,
			`UPDATE outbox SET state = ?, last_error = ?, done_at = ? WHERE to_hospital = ? AND state = ?`,
			Failed, "not a hospital of the signed list", q.now().UTC().Format(time.RFC3339), h, Waiting); err != nil {
			return err
		}
		q.logger().Warn("messages failed: hospital not in the signed list", "to", h)
	}
	return nil
}

// errNothing means no message is due for this hospital.
var errNothing = errors.New("nothing to send")

// worker sends one hospital's messages, oldest first, until ctx ends.
func (q *Queue) worker(ctx context.Context, to string) {
	for ctx.Err() == nil {
		wait, err := q.SendNext(ctx, to)
		if err != nil && !errors.Is(err, errNothing) && ctx.Err() == nil {
			q.logger().Debug("message not delivered yet", "to", to, "err", err)
		}
		if wait <= 0 {
			continue // delivered or failed: the next one at once
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// SendNext sends the oldest waiting message to the hospital called to, if it
// is due. It returns how long to wait before the next call: zero after a
// message was delivered or failed for good.
func (q *Queue) SendNext(ctx context.Context, to string) (time.Duration, error) {
	var m Outgoing
	var next int64
	err := q.DB.QueryRowContext(ctx,
		`SELECT id, kind, body, created_at, attempts, next_try FROM outbox
		 WHERE to_hospital = ? AND state = ? ORDER BY seq LIMIT 1`, to, Waiting).
		Scan(&m.ID, &m.Kind, &m.Body, &m.CreatedAt, &m.Attempts, &next)
	if errors.Is(err, sql.ErrNoRows) {
		return q.every(), errNothing
	}
	if err != nil {
		return q.every(), err
	}
	// Strict order: a later message never passes one that waits.
	now := q.now()
	if due := time.UnixMilli(next); due.After(now) {
		return min(due.Sub(now), q.every()), errNothing
	}

	wire, err := json.Marshal(Message{ID: m.ID, To: to, Kind: m.Kind, At: m.CreatedAt, Body: m.Body})
	if err != nil {
		return q.every(), err
	}
	answer, err := q.Call(ctx, to, wire)
	if err == nil {
		err = checkReceipt(answer, m.ID)
	}
	if err == nil {
		_, err := q.DB.ExecContext(ctx,
			`UPDATE outbox SET state = ?, attempts = attempts + 1, last_error = '', done_at = ? WHERE id = ?`,
			Delivered, now.UTC().Format(time.RFC3339), m.ID)
		if err != nil {
			return q.every(), err
		}
		q.logger().Info("message delivered", "to", to, "id", m.ID, "attempts", m.Attempts+1)
		return 0, nil
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if permanent(err) {
		if _, uerr := q.DB.ExecContext(ctx,
			`UPDATE outbox SET state = ?, attempts = attempts + 1, last_error = ?, done_at = ? WHERE id = ?`,
			Failed, err.Error(), now.UTC().Format(time.RFC3339), m.ID); uerr != nil {
			return q.every(), uerr
		}
		q.logger().Warn("message refused for good", "to", to, "id", m.ID, "err", err)
		return 0, err
	}
	// Try again later: 1, 2, 4… seconds, at most MaxWait.
	wait := min(q.every()<<min(m.Attempts, 20), q.maxWait())
	if _, uerr := q.DB.ExecContext(ctx,
		`UPDATE outbox SET attempts = attempts + 1, next_try = ?, last_error = ? WHERE id = ?`,
		now.Add(wait).UnixMilli(), err.Error(), m.ID); uerr != nil {
		return q.every(), uerr
	}
	return wait, err
}

// permanent reports whether the receiver refused the message itself, so that
// trying again can never work. Anything else, including a refused key while
// the lists of the two hospitals differ, is tried again.
func permanent(err error) bool {
	var status *peer.StatusError
	if !errors.As(err, &status) {
		return errors.Is(err, errBadReceipt)
	}
	switch status.Code {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return true
	}
	return false
}

var errBadReceipt = errors.New("bad receipt")

// checkReceipt reads the receiver's answer strictly.
func checkReceipt(raw []byte, id string) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var r Receipt
	if err := dec.Decode(&r); err != nil {
		return fmt.Errorf("%w: %v", errBadReceipt, err)
	}
	if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: data after the receipt", errBadReceipt)
	}
	if r.ID != id || !r.Stored {
		return fmt.Errorf("%w: it does not confirm message %s", errBadReceipt, id)
	}
	return nil
}

// Receive is the peer port's route for messages: peer.Peer.Handle("POST
// "+Path, q.Receive). caller is the hospital that holds the key, as the peer
// port proved it.
func (q *Queue) Receive(w http.ResponseWriter, r *http.Request, caller string) {
	refuse := func(code int, reason string) {
		q.logger().Warn("message refused", "from", caller, "reason", reason)
		http.Error(w, reason, code)
	}
	// The exact bytes, within a limit, before anything is decoded.
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxMessage+1))
	if err != nil {
		refuse(http.StatusBadRequest, "unreadable")
		return
	}
	if len(raw) > maxMessage {
		refuse(http.StatusRequestEntityTooLarge, "message too large")
		return
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var m Message
	if err := dec.Decode(&m); err != nil {
		refuse(http.StatusBadRequest, "not a message")
		return
	}
	if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		refuse(http.StatusBadRequest, "data after the message")
		return
	}
	code, why, err := q.accept(r.Context(), caller, m)
	switch {
	case why != "":
		refuse(code, why)
		return
	case err != nil:
		q.logger().Error("cannot store a message", "from", caller, "id", m.ID, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError) // the sender tries again
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(Receipt{ID: m.ID, Stored: true})
}

// Accept takes in a message that came another way than the peer port: a
// courier bundle (#112). from must come from a signature checked against the
// signed list, never from the message. It runs the same checks as Receive
// and stores the message once, by sender and ID, whichever way came first.
func (q *Queue) Accept(ctx context.Context, from string, m Message) error {
	_, why, err := q.accept(ctx, from, m)
	if why != "" {
		return fmt.Errorf("%w: %s", ErrInvalid, why)
	}
	return err
}

// accept checks a decoded message from caller and stores it once. A refusal
// gives the HTTP status and the reason; err is a failure to store.
func (q *Queue) accept(ctx context.Context, caller string, m Message) (code int, why string, err error) {
	handler, known := q.Kinds[m.Kind]
	switch {
	case !hospitalName.MatchString(caller):
		return http.StatusForbidden, "unknown sender", nil
	case m.To != q.Self:
		return http.StatusBadRequest, "not for this hospital", nil
	case m.Kind != KindNote && !known:
		return http.StatusBadRequest, "unknown kind", nil
	}
	if _, err := ulid.ParseStrict(m.ID); err != nil {
		return http.StatusBadRequest, "bad id", nil
	}
	if err := checkBody(m.Kind, m.Body); err != nil {
		code := http.StatusBadRequest
		if len(m.Body) > MaxBody {
			code = http.StatusRequestEntityTooLarge
		}
		return code, err.Error(), nil
	}
	sentAt := m.At
	if _, err := time.Parse(time.RFC3339, sentAt); err != nil {
		sentAt = ""
	}

	stored, err := q.store(ctx, Incoming{From: caller, ID: m.ID, Kind: m.Kind, Body: m.Body, SentAt: sentAt}, handler)
	if err != nil {
		return http.StatusInternalServerError, "", err
	}
	if stored && q.Audit != nil {
		if _, err := q.Audit.Append(ctx, audit.Record{
			Who: caller, Role: "hospital", Action: "message_received", Decision: audit.Allowed,
			Reason: m.Kind + " " + m.ID,
		}); err != nil {
			q.logger().Error("cannot record a message received", "id", m.ID, "err", err)
		}
	}
	return http.StatusOK, "", nil
}

// store saves a message once. It reports whether it was new.
func (q *Queue) store(ctx context.Context, m Incoming, handler func(context.Context, *sql.Tx, Incoming) error) (bool, error) {
	tx, err := q.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	m.ReceivedAt = q.now().UTC().Format(time.RFC3339)
	res, err := tx.ExecContext(ctx,
		`INSERT INTO inbox (from_hospital, id, kind, body, sent_at, received_at) VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT (from_hospital, id) DO NOTHING`,
		m.From, m.ID, m.Kind, m.Body, m.SentAt, m.ReceivedAt)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 1 && handler != nil {
		if err := handler(ctx, tx, m); err != nil {
			return false, err
		}
	}
	return n == 1, tx.Commit()
}

// Outbox lists the messages to other hospitals, newest first, at most limit.
func Outbox(ctx context.Context, db *sql.DB, limit int) ([]Outgoing, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT id, to_hospital, kind, body, created_at, state, attempts, next_try, last_error, done_at
		 FROM outbox ORDER BY seq DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Outgoing
	for rows.Next() {
		var m Outgoing
		var next int64
		if err := rows.Scan(&m.ID, &m.To, &m.Kind, &m.Body, &m.CreatedAt, &m.State, &m.Attempts, &next, &m.Error, &m.DoneAt); err != nil {
			return nil, err
		}
		if m.State == Waiting && next > 0 {
			m.NextTry = time.UnixMilli(next).UTC()
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Inbox lists the messages from other hospitals, newest first, at most limit.
func Inbox(ctx context.Context, db *sql.DB, limit int) ([]Incoming, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT from_hospital, id, kind, body, sent_at, received_at FROM inbox ORDER BY rowid DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Incoming
	for rows.Next() {
		var m Incoming
		if err := rows.Scan(&m.From, &m.ID, &m.Kind, &m.Body, &m.SentAt, &m.ReceivedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// MarkDelivered marks messages to the hospital called to as delivered, inside
// tx, when that hospital confirmed them another way: a signed courier receipt
// (#112). Only messages still waiting change.
func MarkDelivered(ctx context.Context, tx *sql.Tx, to string, ids []string, at time.Time) error {
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx,
			`UPDATE outbox SET state = ?, last_error = '', done_at = ? WHERE id = ? AND to_hospital = ? AND state = ?`,
			Delivered, at.UTC().Format(time.RFC3339), id, to, Waiting); err != nil {
			return err
		}
	}
	return nil
}

// WaitingCounts counts the messages waiting for each hospital, for the
// network status (#9).
func WaitingCounts(ctx context.Context, db *sql.DB) (map[string]int, error) {
	rows, err := db.QueryContext(ctx, `SELECT to_hospital, COUNT(*) FROM outbox WHERE state = ? GROUP BY to_hospital`, Waiting)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var h string
		var n int
		if err := rows.Scan(&h, &n); err != nil {
			return nil, err
		}
		out[h] = n
	}
	return out, rows.Err()
}

// Printable returns a note's text safe to print on a terminal: quoted, so no
// escape sequence it holds can act.
func Printable(body []byte) string { return strconv.Quote(string(body)) }
