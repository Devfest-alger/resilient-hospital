package agree

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/hashicorp/raft"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
	_ "modernc.org/sqlite"
)

// Entry is one agreed entry. Position counts from 1, and Position and Decision
// are the same in every hospital.
type Entry struct {
	Position uint64
	Bytes    []byte
	rules.Decision
}

var errClosed = errors.New("agree: stopped")

// entries is this hospital's copy of the agreed list, in its own database. It
// is what Raft calls the state machine.
type entries struct {
	db  *sql.DB
	log *slog.Logger
	dir func() (envelope.Directory, error) // whose signature is whose
	// hold, in tests, keeps entries from being saved until it is closed.
	hold chan struct{}

	mu      sync.Mutex
	changed chan struct{} // closed, then replaced, when an entry is added
	closing chan struct{}
	once    sync.Once
}

func openEntries(dir string, signers func() (envelope.Directory, error), log *slog.Logger) (*entries, error) {
	db, err := sql.Open("sqlite", filepath.Join(dir, "entries.db")+
		"?_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=busy_timeout(10000)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	// log_index is the last place in Raft's log whose entry is saved here. Raft
	// replays its log at each start: the hash shows what is already here.
	if _, err := db.Exec(`
CREATE TABLE IF NOT EXISTS entries (
	position INTEGER PRIMARY KEY CHECK (position > 0),
	hash     BLOB NOT NULL UNIQUE,
	entry    BLOB NOT NULL
) STRICT;
CREATE TABLE IF NOT EXISTS applied (
	one       INTEGER PRIMARY KEY CHECK (one = 1),
	log_index INTEGER NOT NULL
) STRICT;
INSERT OR IGNORE INTO applied (one, log_index) VALUES (1, 0);`); err != nil {
		db.Close()
		return nil, err
	}
	e := &entries{db: db, log: log, dir: signers, changed: make(chan struct{}), closing: make(chan struct{})}
	if err := e.upgrade(); err != nil {
		db.Close()
		return nil, err
	}
	return e, nil
}

// upgrade adds the decisions (#40) to a list made before them, and decides on
// the entries it already holds.
func (e *entries) upgrade() error {
	var version int
	if err := e.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version >= 1 {
		// Tables the rules gained later (#179): IF NOT EXISTS, at every start.
		_, err := e.db.Exec(rules.Schema)
		return err
	}
	tx, err := e.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`ALTER TABLE entries ADD COLUMN answer TEXT NOT NULL DEFAULT '';
		ALTER TABLE entries ADD COLUMN reason TEXT NOT NULL DEFAULT '';` + rules.Schema); err != nil {
		return err
	}
	if err := e.redecide(tx); err != nil {
		return err
	}
	if _, err := tx.Exec(`PRAGMA user_version = 1`); err != nil {
		return err
	}
	return tx.Commit()
}

// redecide decides on every entry again, from the first. The answers depend on
// the entries alone, so they come out the same.
func (e *entries) redecide(tx *sql.Tx) error {
	ctx := context.Background()
	dir, err := e.dir()
	if err != nil {
		return err
	}
	if err := rules.Reset(ctx, tx); err != nil {
		return err
	}
	for after := uint64(0); ; {
		rows, err := tx.Query(`SELECT position, hash, entry FROM entries WHERE position > ? ORDER BY position LIMIT 100`, after)
		if err != nil {
			return err
		}
		type row struct {
			position    uint64
			hash, entry []byte
		}
		var page []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.position, &r.hash, &r.entry); err != nil {
				rows.Close()
				return err
			}
			page = append(page, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(page) == 0 {
			return nil
		}
		for _, r := range page {
			d, err := rules.Decide(ctx, tx, r.entry, r.hash, dir)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE entries SET answer = ?, reason = ? WHERE position = ?`, d.Answer, d.Reason, r.position); err != nil {
				return err
			}
			after = r.position
		}
	}
}

// stop ends a waiting Apply. Call it before Raft stops.
func (e *entries) stop() { e.once.Do(func() { close(e.closing) }) }

// Apply is called by Raft for each agreed entry, in order.
//
// If the disk refuses, it tries again for ever: skipping one entry would make
// this hospital's list different from the others'. Only agreement waits.
func (e *entries) Apply(l *raft.Log) any {
	if e.hold != nil { // tests only
		select {
		case <-e.hold:
		case <-e.closing:
			return errClosed
		}
	}
	for {
		select {
		case <-e.closing:
			return errClosed // read again from Raft's log at the next start
		default:
		}
		position, err := e.add(l.Index, l.Data)
		if err == nil {
			return position
		}
		if errors.Is(err, ErrEntry) {
			return err
		}
		e.log.Error("cannot save an agreed entry, trying again", "error", err)
		select {
		case <-e.closing:
		case <-time.After(time.Second):
		}
	}
}

func (e *entries) add(index uint64, entry []byte) (position uint64, err error) {
	tx, err := e.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var done uint64
	if err := tx.QueryRow(`SELECT log_index FROM applied`).Scan(&done); err != nil {
		return 0, err
	}
	bad := checkEntry(entry) // the same answer in every hospital
	hash := sha256.Sum256(entry)
	if bad == nil {
		// The same entry proposed twice exists once.
		err = tx.QueryRow(`SELECT position FROM entries WHERE hash = ?`, hash[:]).Scan(&position)
		if errors.Is(err, sql.ErrNoRows) {
			var dir envelope.Directory
			var d rules.Decision
			if dir, err = e.dir(); err == nil {
				d, err = rules.Decide(context.Background(), tx, entry, hash[:], dir)
			}
			if err == nil {
				err = tx.QueryRow(`INSERT INTO entries (position, hash, entry, answer, reason)
					SELECT COALESCE(MAX(position), 0) + 1, ?, ?, ?, ? FROM entries RETURNING position`,
					hash[:], entry, d.Answer, d.Reason).Scan(&position)
			}
		}
		if err != nil {
			return 0, err
		}
	}
	if index > done {
		if _, err := tx.Exec(`UPDATE applied SET log_index = ?`, index); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	e.announce()
	return position, bad
}

func (e *entries) announce() {
	e.mu.Lock()
	defer e.mu.Unlock()
	close(e.changed)
	e.changed = make(chan struct{})
}

// wait returns an entry's position once this hospital has it.
func (e *entries) wait(ctx context.Context, entry []byte) (uint64, error) {
	hash := sha256.Sum256(entry)
	for {
		e.mu.Lock()
		changed := e.changed
		e.mu.Unlock()
		var position uint64
		err := e.db.QueryRowContext(ctx, `SELECT position FROM entries WHERE hash = ?`, hash[:]).Scan(&position)
		if !errors.Is(err, sql.ErrNoRows) {
			return position, err
		}
		select {
		case <-changed:
		case <-e.closing:
			return 0, errClosed
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
}

func (e *entries) decision(ctx context.Context, position uint64) (d rules.Decision, err error) {
	err = e.db.QueryRowContext(ctx, `SELECT answer, reason FROM entries WHERE position = ?`, position).Scan(&d.Answer, &d.Reason)
	return d, err
}

// saved is the last place in Raft's log whose entry is saved here.
func (e *entries) saved(ctx context.Context) (n uint64, err error) {
	err = e.db.QueryRowContext(ctx, `SELECT log_index FROM applied`).Scan(&n)
	return n, err
}

func (e *entries) last(ctx context.Context) (n uint64, err error) {
	err = e.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(position), 0) FROM entries`).Scan(&n)
	return n, err
}

func (e *entries) list(ctx context.Context, after uint64, limit int) ([]Entry, error) {
	rows, err := e.db.QueryContext(ctx, `SELECT position, entry, answer, reason FROM entries WHERE position > ? ORDER BY position LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var x Entry
		if err := rows.Scan(&x.Position, &x.Bytes, &x.Answer, &x.Reason); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// A snapshot is the whole list in one file, so that Raft can forget its old
// log, and send the list to a hospital that has nothing:
// version, last log index, number of entries, then each length and entry.
const snapshotVersion = 1

type snapshot struct {
	e            *entries
	index, count uint64
}

func (e *entries) Snapshot() (raft.FSMSnapshot, error) {
	s := &snapshot{e: e}
	err := e.db.QueryRow(`SELECT (SELECT log_index FROM applied), (SELECT COUNT(*) FROM entries)`).Scan(&s.index, &s.count)
	return s, err
}

func (s *snapshot) Release() {}

func (s *snapshot) Persist(sink raft.SnapshotSink) error {
	err := s.write(sink)
	if err != nil {
		return errors.Join(err, sink.Cancel())
	}
	return sink.Close()
}

func (s *snapshot) write(w io.Writer) error {
	b := bufio.NewWriter(w)
	put := func(n uint64) { binary.Write(b, binary.BigEndian, n) } // Flush reports errors
	put(snapshotVersion)
	put(s.index)
	put(s.count)
	// Entries are only ever added, so the first ones do not change meanwhile.
	for after := uint64(0); after < s.count; {
		page, err := s.e.list(context.Background(), after, 100)
		if err != nil {
			return err
		}
		if len(page) == 0 {
			return errors.New("agree: entries are missing")
		}
		for _, x := range page {
			if after == s.count {
				break
			}
			put(uint64(len(x.Bytes)))
			b.Write(x.Bytes)
			after = x.Position
		}
	}
	return b.Flush()
}

// Restore replaces the list with a snapshot.
func (e *entries) Restore(rc io.ReadCloser) error {
	defer rc.Close()
	r := bufio.NewReader(rc)
	var head [3]uint64
	if err := binary.Read(r, binary.BigEndian, &head); err != nil {
		return err
	}
	version, index, count := head[0], head[1], head[2]
	if version != snapshotVersion {
		return fmt.Errorf("agree: unknown snapshot version %d", version)
	}
	tx, err := e.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var done uint64
	if err := tx.QueryRow(`SELECT log_index FROM applied`).Scan(&done); err != nil {
		return err
	}
	if index <= done {
		return nil // at a start, an old snapshot of what is already here
	}
	if _, err := tx.Exec(`DELETE FROM entries`); err != nil {
		return err
	}
	for p := uint64(1); p <= count; p++ {
		var n uint64
		if err := binary.Read(r, binary.BigEndian, &n); err != nil {
			return err
		}
		if n > MaxEntry {
			return fmt.Errorf("agree: an entry of %d bytes in a snapshot", n)
		}
		entry := make([]byte, n)
		if _, err := io.ReadFull(r, entry); err != nil {
			return err
		}
		hash := sha256.Sum256(entry)
		if _, err := tx.Exec(`INSERT INTO entries (position, hash, entry) VALUES (?, ?, ?)`, p, hash[:], entry); err != nil {
			return err
		}
	}
	if _, err := r.ReadByte(); err != io.EOF {
		return errors.New("agree: a snapshot has too much in it")
	}
	if err := e.redecide(tx); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE applied SET log_index = ?`, index); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	e.announce()
	return nil
}
