package shared

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/agree"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
)

// Waiting is the answer of an entry not agreed yet: it is in the queue.
const Waiting = "waiting"

// How long one try waits for the other hospitals: in the background, and
// while a person waits for the answer to share.
var send, sendNow = 15 * time.Second, 3 * time.Second

// queue saves a sealed entry, then sends what waits, in order. A hospital cut
// off keeps working: the entry waits, signed, and is sent on return.
func (f *Files) queue(ctx context.Context, entryID, file string, sealed []byte) (Result, error) {
	// One that can never be agreed would block every entry behind it.
	if len(sealed) == 0 || len(sealed) > agree.MaxEntry {
		return Result{}, fmt.Errorf("%w: the entry is too large to share", ErrInvalid)
	}
	if _, err := f.db.ExecContext(ctx, `INSERT INTO shared_queue (entry_id, file_id, sealed, queued_at) VALUES (?, ?, ?, ?)`,
		entryID, file, sealed, f.now().Unix()); err != nil {
		return Result{}, err
	}
	// The person does not wait long, and not at all once the others are
	// known to be away: the entry waits, and that is the answer.
	f.sending.Lock()
	away := f.behind
	f.sending.Unlock()
	if !away {
		f.flush(ctx, sendNow)
	}
	r := Result{EntryID: entryID}
	var position sql.NullInt64
	var answer, reason sql.NullString
	err := f.db.QueryRowContext(ctx, `SELECT position, answer, reason FROM shared_queue WHERE entry_id = ?`, entryID).
		Scan(&position, &answer, &reason)
	if !answer.Valid {
		r.Answer = Waiting
		return r, err
	}
	r.Position, r.Answer, r.Reason = uint64(position.Int64), answer.String, reason.String
	return r, err
}

// Flush sends the waiting entries, oldest first, and stops at the first that
// cannot be sent, so the order holds. Sending one again is safe: the same
// bytes are agreed once, at the same position (#39). Each agreed entry is
// saved here before Propose returns, after everything agreed before it: what
// was missed is received first.
func (f *Files) Flush(ctx context.Context) error { return f.flush(ctx, send) }

func (f *Files) flush(ctx context.Context, wait time.Duration) error {
	f.sending.Lock()
	defer f.sending.Unlock()
	sent := 0
	for {
		var seq int64
		var sealed []byte
		err := f.db.QueryRowContext(ctx, `SELECT seq, sealed FROM shared_queue WHERE sent_at IS NULL ORDER BY seq LIMIT 1`).Scan(&seq, &sealed)
		if errors.Is(err, sql.ErrNoRows) {
			if sent > 0 && f.behind {
				f.round.Finished = f.now()
				f.behind = false
			}
			return nil
		}
		if err != nil {
			return err
		}
		try, cancel := context.WithTimeout(ctx, wait)
		position, err := f.ledger.Propose(try, sealed)
		var d rules.Decision
		if err == nil {
			d, err = f.ledger.Decision(try, position)
		}
		cancel()
		if errors.Is(err, agree.ErrEntry) {
			// Never agreed, however often it is sent: refused here, and the
			// next one goes.
			position, d, err = 0, rules.Decision{Answer: rules.Rejected, Reason: rules.TooLarge}, nil
		}
		if err != nil {
			if !f.behind {
				f.behind, f.round = true, Round{Started: f.now()}
			}
			if _, uerr := f.db.ExecContext(ctx, `UPDATE shared_queue SET tries = tries + 1, last_error = ? WHERE seq = ?`, err.Error(), seq); uerr != nil {
				return errors.Join(err, uerr)
			}
			return err
		}
		if _, err := f.db.ExecContext(ctx, `UPDATE shared_queue SET tries = tries + 1, last_error = '', sent_at = ?, position = ?, answer = ?, reason = ? WHERE seq = ?`,
			f.now().Unix(), position, d.Answer, d.Reason, seq); err != nil {
			return err
		}
		f.confirmed.Store(f.now().Unix())
		sent++
		if f.behind {
			switch d.Answer {
			case rules.Accepted:
				f.round.Agreed++
			case rules.Disputed:
				f.round.ToCheck++
			default:
				f.round.Rejected++
			}
		}
	}
}

// Run sends what waits until ctx ends, and notes when the other hospitals
// were last heard.
func (f *Files) Run(ctx context.Context, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		if s, ok := f.ledger.(interface {
			Status(context.Context) (agree.Status, error)
		}); ok {
			if st, err := s.Status(ctx); err == nil && st.Leader != "" && !st.CatchingUp {
				f.confirmed.Store(f.now().Unix())
			}
		}
		f.Flush(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// Round is the last return after a cut: how many entries were agreed, need a
// person or were refused, and how long it took.
type Round struct {
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitzero"` // zero while still sending
	Agreed   int       `json:"agreed"`
	ToCheck  int       `json:"to_check"`
	Rejected int       `json:"rejected"`
}

// Queued is one entry of the queue.
type Queued struct {
	EntryID  string `json:"entry_id"`
	FileID   string `json:"file_id"`
	Type     string `json:"type"`
	QueuedAt int64  `json:"queued_at"`
	Tries    int    `json:"tries"`
	Error    string `json:"last_error,omitempty"`
	SentAt   int64  `json:"sent_at,omitempty"`
	Position uint64 `json:"position,omitempty"`
	Answer   string `json:"answer"`
	Reason   string `json:"reason,omitempty"`
}

// QueueView is what the network screen shows.
type QueueView struct {
	Waiting       int      `json:"waiting"`
	LastConfirmed int64    `json:"last_confirmed_at,omitempty"` // Unix seconds; 0: never
	LastRound     *Round   `json:"last_round,omitempty"`
	Entries       []Queued `json:"entries"` // the last 100, newest first
}

// Queue lists what waits and what was sent last.
func (f *Files) Queue(ctx context.Context) (QueueView, error) {
	f.sending.Lock()
	v := QueueView{LastConfirmed: f.confirmed.Load()}
	if !f.round.Started.IsZero() {
		r := f.round
		v.LastRound = &r
	}
	f.sending.Unlock()
	if err := f.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM shared_queue WHERE sent_at IS NULL`).Scan(&v.Waiting); err != nil {
		return v, err
	}
	rows, err := f.db.QueryContext(ctx, `SELECT entry_id, file_id, sealed, queued_at, tries, last_error,
		COALESCE(sent_at, 0), COALESCE(position, 0), COALESCE(answer, ?), COALESCE(reason, '')
		FROM shared_queue ORDER BY seq DESC LIMIT 100`, Waiting)
	if err != nil {
		return v, err
	}
	defer rows.Close()
	m, merr := f.members() // once, not once per row
	v.Entries = []Queued{}
	for rows.Next() {
		var q Queued
		var sealed []byte
		if err := rows.Scan(&q.EntryID, &q.FileID, &sealed, &q.QueuedAt, &q.Tries, &q.Error, &q.SentAt, &q.Position, &q.Answer, &q.Reason); err != nil {
			return v, err
		}
		if merr == nil {
			if e, err := envelope.Verify(sealed, m); err == nil {
				q.Type = e.Header().Type
			}
		}
		v.Entries = append(v.Entries, q)
	}
	return v, rows.Err()
}

// waiting gives the entries of a file still in the queue.
func (f *Files) waiting(ctx context.Context, file string) ([]agree.Entry, error) {
	rows, err := f.db.QueryContext(ctx, `SELECT sealed FROM shared_queue WHERE sent_at IS NULL AND file_id = ? ORDER BY seq`, file)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []agree.Entry
	for rows.Next() {
		var e agree.Entry
		if err := rows.Scan(&e.Bytes); err != nil {
			return nil, err
		}
		e.Answer = Waiting
		out = append(out, e)
	}
	return out, rows.Err()
}
