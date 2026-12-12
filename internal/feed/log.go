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
	// first is the first seq of this life. A restored database keeps the
	// events of the life it was saved in, below first: they are never served
	// again under the new source.
	first int64
	now   func() time.Time
}

// firstKey in meta holds the first seq of the current life, once a node has
// had more than one life on the same database.
const firstKey = "first_seq"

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
	rows, err := tx.QueryContext(ctx, `SELECT key, value FROM meta WHERE key IN ('hospital', 'node', 'life', ?)`, firstKey)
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
		life, err := randomLife(0)
		if err != nil {
			return nil, err
		}
		meta = map[string]string{"hospital": hospital, "node": node, "life": strconv.FormatInt(life, 10)}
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
	first := int64(1)
	if v, ok := meta[firstKey]; ok {
		if first, err = strconv.ParseInt(v, 10, 64); err != nil || first <= 0 {
			return nil, fmt.Errorf("damaged first number %q", v)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &Log{db: db, source: Source(hospital, node, life), first: first, now: now}, nil
}

// randomLife returns a life number from 1 to maxLife-1, other than old.
func randomLife(old int64) (int64, error) {
	for {
		n, err := rand.Int(rand.Reader, big.NewInt(maxLife-1))
		if err != nil {
			return 0, err
		}
		if life := n.Int64() + 1; life != old {
			return life, nil
		}
	}
}

// NewLife gives a database that was restored from a backup a new life
// number, before any node opens it. The siblings have already received
// numbers after the backup from the old life: reusing them would make the
// new events invisible. The events the database holds stay where they are,
// and are not served again. A department node is also marked to recover,
// from the gateway's copy, what it wrote after the backup.
func NewLife(ctx context.Context, db *sql.DB) (source string, err error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var hospital, node, old string
	for k, v := range map[string]*string{"hospital": &hospital, "node": &node, "life": &old} {
		if err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, k).Scan(v); err != nil {
			return "", fmt.Errorf("this database has no %s: %w", k, err)
		}
	}
	oldLife, err := strconv.ParseInt(old, 10, 64)
	if err != nil {
		return "", fmt.Errorf("damaged life number %q", old)
	}
	life, err := randomLife(oldLife)
	if err != nil {
		return "", err
	}
	var last int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM events`).Scan(&last); err != nil {
		return "", err
	}
	set := map[string]string{"life": strconv.FormatInt(life, 10), firstKey: strconv.FormatInt(last+1, 10)}
	if node != config.Gateway {
		set[restoreKey] = "0"
	}
	for k, v := range set {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, k, v); err != nil {
			return "", err
		}
	}
	return Source(hospital, node, life), tx.Commit()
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

// Events returns this life's events after seq, in order, up to limit.
func (l *Log) Events(ctx context.Context, after int64, limit int) ([]Event, error) {
	rows, err := l.db.QueryContext(ctx,
		`SELECT seq, id, type, at, by, "to", subject, data FROM events WHERE seq > ? ORDER BY seq LIMIT ?`,
		max(after, l.first-1), limit)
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
		max(after, l.first-1), limit*4)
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
