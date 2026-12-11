package feed

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
)

// Log is a node's own feed.
type Log struct {
	db     *sql.DB
	source string
	now    func() time.Time
}

// maxLife bounds the random life number, so it stays exact in JavaScript.
const maxLife = 1 << 31

// OpenLog opens the feed of node in hospital. The first time, it gives the
// database a life number. A random number needs neither the clock nor
// another machine, and two lives of one node practically never collide.
// It refuses a database that belongs to another node. A new database on a
// department node is marked to be rebuilt from the gateway's copy.
func OpenLog(ctx context.Context, db *sql.DB, hospital, node string, now func() time.Time) (*Log, error) {
	if now == nil {
		now = time.Now
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	meta := map[string]string{}
	rows, err := tx.QueryContext(ctx, `SELECT key, value FROM meta WHERE key IN ('hospital', 'node', 'life')`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			rows.Close()
			return nil, err
		}
		meta[k] = v
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	fresh := len(meta) == 0
	if fresh {
		n, err := rand.Int(rand.Reader, big.NewInt(maxLife-1))
		if err != nil {
			return nil, err
		}
		meta = map[string]string{"hospital": hospital, "node": node, "life": strconv.FormatInt(n.Int64()+1, 10)}
		for _, k := range []string{"hospital", "node", "life"} {
			if _, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?)`, k, meta[k]); err != nil {
				return nil, err
			}
		}
		if node != config.Gateway {
			if _, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, '0')`, restoreKey); err != nil {
				return nil, err
			}
		}
	}
	if meta["hospital"] != hospital || meta["node"] != node {
		return nil, fmt.Errorf("this database belongs to %s %s, not %s %s", meta["hospital"], meta["node"], hospital, node)
	}
	life, err := strconv.ParseInt(meta["life"], 10, 64)
	if err != nil || life <= 0 {
		return nil, fmt.Errorf("damaged life number %q", meta["life"])
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &Log{db: db, source: Source(hospital, node, life), now: now}, nil
}

// Source is this feed's name, such as "A.maternity.7".
func (l *Log) Source() string { return l.source }

// Append adds an event to the feed inside tx: the event and the change it
// causes are saved together, or not at all.
func (l *Log) Append(ctx context.Context, tx *sql.Tx, d Draft) (Event, error) {
	if err := d.check(); err != nil {
		return Event{}, err
	}
	data, err := compactObject(d.Data)
	if err != nil {
		return Event{}, err
	}
	var last int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM events`).Scan(&last); err != nil {
		return Event{}, err
	}
	e := Event{
		Source:  l.source,
		Seq:     last + 1,
		ID:      ulid.Make().String(),
		Type:    d.Type,
		At:      l.now().Format(time.RFC3339),
		By:      d.By,
		To:      recipients(d.To),
		Subject: d.Subject,
		Data:    data,
	}
	to, err := json.Marshal(e.To)
	if err != nil {
		return Event{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO events (seq, id, type, at, by, "to", subject, data) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		e.Seq, e.ID, e.Type, e.At, e.By, string(to), e.Subject, string(e.Data)); err != nil {
		return Event{}, err
	}
	return e, nil
}

// Write appends one event in its own transaction.
func (l *Log) Write(ctx context.Context, d Draft) (Event, error) {
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return Event{}, err
	}
	defer tx.Rollback()
	e, err := l.Append(ctx, tx, d)
	if err != nil {
		return Event{}, err
	}
	return e, tx.Commit()
}

// Events returns this node's own events after seq, in order, up to limit.
func (l *Log) Events(ctx context.Context, after int64, limit int) ([]Event, error) {
	rows, err := l.db.QueryContext(ctx,
		`SELECT seq, id, type, at, by, "to", subject, data FROM events WHERE seq > ? ORDER BY seq LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		e.Source = l.source
		out = append(out, e)
	}
	return out, rows.Err()
}

// errBeyond means the reader asked for events this feed has not written.
var errBeyond = errors.New("after is beyond the end of this feed")

// Page returns the events after `after` that are addressed to reader, at
// most limit. Next is the last number looked at, so it can jump over events
// meant for others. Asking also records that the reader saved `after`.
func (l *Log) Page(ctx context.Context, reader string, after int64, limit int) (Page, error) {
	page := Page{Source: l.source, Events: []Event{}, Next: after}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return page, err
	}
	defer tx.Rollback()

	var last int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM events`).Scan(&last); err != nil {
		return page, err
	}
	if after > last {
		return page, errBeyond
	}
	// Look at a bounded number of rows, so a reader that is sent nothing
	// still moves forward a block at a time.
	rows, err := tx.QueryContext(ctx,
		`SELECT seq, id, type, at, by, "to", subject, data FROM events WHERE seq > ? ORDER BY seq LIMIT ?`,
		after, limit*4)
	if err != nil {
		return page, err
	}
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			rows.Close()
			return page, err
		}
		page.Next = e.Seq
		if slices.Contains(e.To, reader) {
			e.Source = l.source
			page.Events = append(page.Events, e)
			if len(page.Events) == limit {
				break
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return page, err
	}

	// The reader saved everything up to after. It never goes back, unless
	// the reader was rebuilt, and then the old receipt stays true.
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO acks (reader, source, after, at) VALUES (?, ?, ?, ?)
		 ON CONFLICT (reader, source) DO UPDATE SET after = MAX(after, excluded.after), at = excluded.at`,
		reader, l.source, after, l.now().Format(time.RFC3339)); err != nil {
		return page, err
	}
	return page, tx.Commit()
}

// Acked returns the highest seq that reader has confirmed saving.
func (l *Log) Acked(ctx context.Context, reader string) (int64, error) {
	var after int64
	err := l.db.QueryRowContext(ctx, `SELECT after FROM acks WHERE reader = ? AND source = ?`, reader, l.source).Scan(&after)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return after, err
}

type scanner interface{ Scan(...any) error }

func scanEvent(row scanner) (Event, error) {
	var e Event
	var to, data string
	if err := row.Scan(&e.Seq, &e.ID, &e.Type, &e.At, &e.By, &to, &e.Subject, &data); err != nil {
		return e, err
	}
	if err := json.Unmarshal([]byte(to), &e.To); err != nil {
		return e, err
	}
	e.Data = json.RawMessage(data)
	return e, nil
}
