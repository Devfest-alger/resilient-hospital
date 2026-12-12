// Package store opens the node's own SQLite database. Each node has one
// file and works on it alone: no other machine is needed to read or write.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	_ "modernc.org/sqlite" // pure Go SQLite: no C compiler, one static program
)

// File is the database's name inside the node's data folder.
const File = "node.db"

// Settings applied to every connection:
//   - journal_mode WAL: screens read while the node writes.
//   - synchronous FULL: a saved transaction survives a power cut.
//   - busy_timeout: wait for the other writer instead of failing.
//   - _txlock immediate: a transaction takes the write lock when it starts,
//     so two writers never deadlock when one upgrades from reading.
const settings = "?_pragma=journal_mode(WAL)" +
	"&_pragma=synchronous(FULL)" +
	"&_pragma=busy_timeout(10000)" +
	"&_pragma=foreign_keys(1)" +
	"&_txlock=immediate"

// Open opens the database at path, creating it if needed, and brings its
// tables up to date.
func Open(ctx context.Context, path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path+settings)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if err := setUp(ctx, db); err != nil {
		db.Close()
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	return db, nil
}

func setUp(ctx context.Context, db *sql.DB) error {
	var mode string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		return err
	}
	if mode != "wal" {
		return fmt.Errorf("journal mode is %q, want wal", mode)
	}
	return migrate(ctx, db)
}

// migrate runs the migrations the database has not seen yet, all in one
// transaction. PRAGMA user_version counts the ones already run.
//
// With nothing to run, it only reads. Taking the write lock to change nothing
// made opening fail while another process kept writing: SQLite's lock has no
// queue, so a busy writer can keep the others out for all of busy_timeout.
func migrate(ctx context.Context, db *sql.DB) error {
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version == len(migrations) {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Again, now that nobody else can write: another process may have just
	// run them.
	var done int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&done); err != nil {
		return err
	}
	if done > len(migrations) {
		return errors.New("the database was made by a newer version of this program")
	}
	for i := done; i < len(migrations); i++ {
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
	}
	// PRAGMA takes no parameters; the value is a number we control.
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", len(migrations))); err != nil {
		return err
	}
	return tx.Commit()
}

// migrations are never edited once merged: add a new one instead.
var migrations = []string{
	// 1: events and feeds.
	`
CREATE TABLE meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
) STRICT;

-- This node's own events, numbered from 1 in each life of the node.
CREATE TABLE events (
	seq     INTEGER PRIMARY KEY CHECK (seq > 0),
	id      TEXT NOT NULL UNIQUE,
	type    TEXT NOT NULL,
	at      TEXT NOT NULL,
	by      TEXT NOT NULL,
	"to"    TEXT NOT NULL,
	subject TEXT NOT NULL,
	data    TEXT NOT NULL
) STRICT;

-- Events read from the other nodes of the hospital.
CREATE TABLE received (
	source      TEXT NOT NULL,
	seq         INTEGER NOT NULL CHECK (seq > 0),
	id          TEXT NOT NULL UNIQUE,
	type        TEXT NOT NULL,
	at          TEXT NOT NULL,
	by          TEXT NOT NULL,
	"to"        TEXT NOT NULL,
	subject     TEXT NOT NULL,
	data        TEXT NOT NULL,
	received_at TEXT NOT NULL,
	PRIMARY KEY (source, seq)
) STRICT;

-- How far this node has read each sibling's feed.
CREATE TABLE cursors (
	sibling  TEXT PRIMARY KEY,
	source   TEXT NOT NULL,
	next     INTEGER NOT NULL CHECK (next >= 0),
	heard_at TEXT NOT NULL
) STRICT;

-- How far each sibling has read this node's feed: "Sent" becomes "Received".
CREATE TABLE acks (
	reader TEXT NOT NULL,
	source TEXT NOT NULL,
	after  INTEGER NOT NULL CHECK (after >= 0),
	at     TEXT NOT NULL,
	PRIMARY KEY (reader, source)
) STRICT;

-- Nothing medical is deleted, and an event is never changed.
CREATE TRIGGER events_keep_update BEFORE UPDATE ON events
	BEGIN SELECT RAISE(ABORT, 'events are never changed'); END;
CREATE TRIGGER events_keep_delete BEFORE DELETE ON events
	BEGIN SELECT RAISE(ABORT, 'events are never deleted'); END;
CREATE TRIGGER received_keep_update BEFORE UPDATE ON received
	BEGIN SELECT RAISE(ABORT, 'events are never changed'); END;
CREATE TRIGGER received_keep_delete BEFORE DELETE ON received
	BEGIN SELECT RAISE(ABORT, 'events are never deleted'); END;
`,
	// 2: staff accounts.
	`
CREATE TABLE staff (
	id       TEXT PRIMARY KEY,
	name     TEXT NOT NULL,
	hash     TEXT NOT NULL,
	roles    TEXT NOT NULL,
	disabled INTEGER NOT NULL
) STRICT;

-- Sign-in tries since the last right password.
CREATE TABLE sign_in_tries (
	id    TEXT PRIMARY KEY,
	tries INTEGER NOT NULL,
	last  INTEGER NOT NULL
) STRICT;
`,
	// 3: patients (issue #29).
	`
CREATE TABLE patients (
	id              TEXT PRIMARY KEY,
	name_fr         TEXT NOT NULL,
	name_ar         TEXT NOT NULL,
	norm_fr         TEXT NOT NULL, -- as compared: see hospital.normalize
	norm_ar         TEXT NOT NULL,
	sex             TEXT NOT NULL CHECK (sex IN ('F', 'M', 'U')),
	birth_date      TEXT NOT NULL, -- empty when only an age is known
	birth_year      INTEGER NOT NULL,
	nin             TEXT NOT NULL,
	hospital_number TEXT NOT NULL,
	confirmed       INTEGER NOT NULL CHECK (confirmed IN (0, 1)),
	registered_at   TEXT NOT NULL,
	registered_by   TEXT NOT NULL,
	registered_in   TEXT NOT NULL
) STRICT;
CREATE INDEX patients_nin ON patients (nin) WHERE nin <> '';
CREATE INDEX patients_number ON patients (hospital_number) WHERE hospital_number <> '';
CREATE INDEX patients_birth ON patients (birth_date) WHERE birth_date <> '';

-- Two records of one person. Undoing a link keeps the row, with linked = 0.
CREATE TABLE patient_links (
	a      TEXT NOT NULL,
	b      TEXT NOT NULL,
	linked INTEGER NOT NULL CHECK (linked IN (0, 1)),
	at     TEXT NOT NULL,
	by     TEXT NOT NULL,
	PRIMARY KEY (a, b),
	CHECK (a < b)
) STRICT;
`,
	// 4: requests between departments (issue #30).
	`
-- Every request event, as received. The request is worked out again from
-- them, so they may arrive in any order or twice.
CREATE TABLE request_events (
	id         TEXT PRIMARY KEY, -- the event's ID
	request    TEXT NOT NULL,
	type       TEXT NOT NULL,
	department TEXT NOT NULL, -- who wrote it
	life       INTEGER NOT NULL,
	seq        INTEGER NOT NULL,
	source     TEXT NOT NULL,
	at         TEXT NOT NULL,
	by         TEXT NOT NULL,
	data       TEXT NOT NULL
) STRICT;
CREATE INDEX request_events_request ON request_events (request, life, seq);

CREATE TABLE requests (
	id             TEXT PRIMARY KEY,
	patient        TEXT NOT NULL,
	kind           TEXT NOT NULL,
	from_dept      TEXT NOT NULL,
	to_dept        TEXT NOT NULL,
	priority       TEXT NOT NULL CHECK (priority IN ('urgent', 'normal')),
	reason         TEXT NOT NULL,
	created_at     TEXT NOT NULL,
	created_by     TEXT NOT NULL,
	created_source TEXT NOT NULL,
	created_seq    INTEGER NOT NULL,
	state          TEXT NOT NULL,
	step           TEXT NOT NULL,
	cancel_asked   INTEGER NOT NULL,
	worker_by      TEXT NOT NULL,
	worker_at      TEXT NOT NULL,
	decline_reason TEXT NOT NULL
) STRICT;
CREATE INDEX requests_to ON requests (to_dept, state);
CREATE INDEX requests_from ON requests (from_dept, created_at);
CREATE INDEX requests_patient ON requests (patient);
`,
	// 5: stays and beds (issue #31).
	`
CREATE TABLE stay_events (
	id         TEXT PRIMARY KEY, -- the event's ID
	stay       TEXT NOT NULL,
	type       TEXT NOT NULL,
	department TEXT NOT NULL, -- who wrote it
	at         TEXT NOT NULL,
	by         TEXT NOT NULL,
	data       TEXT NOT NULL
) STRICT;
CREATE INDEX stay_events_stay ON stay_events (stay, at);

-- Worked out again from stay_events and accepted handovers.
CREATE TABLE stays (
	id          TEXT PRIMARY KEY,
	patient     TEXT NOT NULL,
	reason      TEXT NOT NULL,
	opened_in   TEXT NOT NULL,
	responsible TEXT NOT NULL,
	opened_at   TEXT NOT NULL,
	opened_by   TEXT NOT NULL,
	open        INTEGER NOT NULL CHECK (open IN (0, 1)),
	closed_at   TEXT NOT NULL,
	closed_by   TEXT NOT NULL
) STRICT;
CREATE INDEX stays_patient ON stays (patient, open);
CREATE INDEX stays_responsible ON stays (responsible, open);

-- A bed's ID starts with its department, its only writer.
CREATE TABLE beds (
	id         TEXT PRIMARY KEY,
	department TEXT NOT NULL,
	label      TEXT NOT NULL,
	state      TEXT NOT NULL CHECK (state IN ('free', 'used', 'to_clean', 'closed')),
	patient    TEXT NOT NULL,
	stay       TEXT NOT NULL,
	at         TEXT NOT NULL
) STRICT;
CREATE INDEX beds_stay ON beds (stay) WHERE stay <> '';
`,
	// 6: care records and stock (issue #32).
	`
-- Every recorded care fact. Never changed or deleted.
CREATE TABLE care_entries (
	id         TEXT PRIMARY KEY, -- the event's ID
	patient    TEXT NOT NULL,
	type       TEXT NOT NULL,
	department TEXT NOT NULL,
	at         TEXT NOT NULL,
	by         TEXT NOT NULL,
	data       TEXT NOT NULL
) STRICT;
CREATE INDEX care_entries_patient ON care_entries (patient, at);

CREATE TABLE newborns (
	child        TEXT PRIMARY KEY,
	mother       TEXT NOT NULL,
	born_at      TEXT NOT NULL,
	sex          TEXT NOT NULL,
	weight_grams INTEGER NOT NULL
) STRICT;
CREATE INDEX newborns_mother ON newborns (mother);

-- Every stock change. A place's count is what came in minus what went out.
-- from_loc empty: added by a correction. to_loc empty: to a patient, or
-- removed by a correction.
CREATE TABLE stock_moves (
	id       TEXT PRIMARY KEY, -- the event's ID
	kind     TEXT NOT NULL CHECK (kind IN ('move', 'correction')),
	from_loc TEXT NOT NULL,
	to_loc   TEXT NOT NULL,
	medicine TEXT NOT NULL,
	batch    TEXT NOT NULL,
	expiry   TEXT NOT NULL,
	quantity INTEGER NOT NULL CHECK (quantity > 0),
	patient  TEXT NOT NULL,
	request  TEXT NOT NULL,
	reason   TEXT NOT NULL,
	at       TEXT NOT NULL,
	by       TEXT NOT NULL
) STRICT;
CREATE INDEX stock_moves_from ON stock_moves (from_loc, medicine);
CREATE INDEX stock_moves_to ON stock_moves (to_loc, medicine);
CREATE INDEX stock_moves_request ON stock_moves (request) WHERE request <> '';
`,
	// 7: laboratory (issue #33).
	`
-- What depends on a request's kind: the specimen, the released result.
ALTER TABLE requests ADD COLUMN details TEXT NOT NULL DEFAULT '{}';

-- Results typed in the laboratory, before release. Kept only there.
CREATE TABLE lab_drafts (
	id      TEXT PRIMARY KEY, -- the event's ID
	request TEXT NOT NULL,
	data    TEXT NOT NULL,
	at      TEXT NOT NULL,
	by      TEXT NOT NULL
) STRICT;
CREATE INDEX lab_drafts_request ON lab_drafts (request, at);
`,
	// 8: radiology reports (issue #35). Kept only in radiology until release.
	`
CREATE TABLE imaging_drafts (
	id         TEXT PRIMARY KEY, -- the event's ID
	request    TEXT NOT NULL,
	conclusion TEXT NOT NULL,
	at         TEXT NOT NULL,
	by         TEXT NOT NULL
) STRICT;
CREATE INDEX imaging_drafts_request ON imaging_drafts (request);

-- One image in parts, named by the SHA-256 of its bytes.
CREATE TABLE image_parts (
	request TEXT NOT NULL,
	sha256  TEXT NOT NULL,
	part    INTEGER NOT NULL,
	parts   INTEGER NOT NULL,
	type    TEXT NOT NULL,
	size    INTEGER NOT NULL,
	data    BLOB NOT NULL,
	at      TEXT NOT NULL,
	PRIMARY KEY (request, sha256, part)
) STRICT;
`,
	// 9: operating rooms (issue #36).
	`
CREATE TABLE rooms (
	department TEXT NOT NULL,
	label      TEXT NOT NULL,
	at         TEXT NOT NULL,
	by         TEXT NOT NULL,
	PRIMARY KEY (department, label)
) STRICT;

CREATE TABLE room_cleanings (
	id         TEXT PRIMARY KEY, -- the event's ID
	department TEXT NOT NULL,
	label      TEXT NOT NULL,
	at         TEXT NOT NULL,
	by         TEXT NOT NULL
) STRICT;
CREATE INDEX room_cleanings_room ON room_cleanings (department, label, at);
`,
	// 10: messages between hospitals (issue #8). The outbox is saved in the
	// same transaction as the change that caused the message.
	`
CREATE TABLE outbox (
	seq         INTEGER PRIMARY KEY AUTOINCREMENT, -- the order of writing
	id          TEXT NOT NULL UNIQUE,
	to_hospital TEXT NOT NULL,
	kind        TEXT NOT NULL,
	body        BLOB NOT NULL,
	created_at  TEXT NOT NULL,
	state       TEXT NOT NULL CHECK (state IN ('waiting', 'delivered', 'failed')),
	attempts    INTEGER NOT NULL DEFAULT 0,
	next_try    INTEGER NOT NULL DEFAULT 0, -- Unix milliseconds
	last_error  TEXT NOT NULL DEFAULT '',
	done_at     TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE INDEX outbox_next ON outbox (to_hospital, state, seq);

-- What other hospitals sent. A message is stored once, whatever the repeats.
CREATE TABLE inbox (
	from_hospital TEXT NOT NULL, -- from its key, never from the message
	id            TEXT NOT NULL,
	kind          TEXT NOT NULL,
	body          BLOB NOT NULL,
	sent_at       TEXT NOT NULL,
	received_at   TEXT NOT NULL,
	PRIMARY KEY (from_hospital, id)
) STRICT;
CREATE TRIGGER inbox_keep_update BEFORE UPDATE ON inbox
	BEGIN SELECT RAISE(ABORT, 'received messages are never changed'); END;
CREATE TRIGGER inbox_keep_delete BEFORE DELETE ON inbox
	BEGIN SELECT RAISE(ABORT, 'received messages are never deleted'); END;
`,
	// 11: which shared file is a patient's (issue #41). Only the link: the
	// entries stay sealed in the agreement's own database.
	`
CREATE TABLE shared_files (
	patient TEXT PRIMARY KEY,
	file_id TEXT NOT NULL UNIQUE
) STRICT;
`,
	// 12: shared entries waiting for the other hospitals (issue #42), sealed
	// and signed when a person pressed share. Sent in order; a sent one keeps
	// its answer, as history: nothing is deleted.
	`
CREATE TABLE shared_queue (
	seq        INTEGER PRIMARY KEY AUTOINCREMENT,
	entry_id   TEXT NOT NULL UNIQUE,
	file_id    TEXT NOT NULL,
	sealed     BLOB NOT NULL,
	queued_at  INTEGER NOT NULL,
	tries      INTEGER NOT NULL DEFAULT 0,
	last_error TEXT NOT NULL DEFAULT '',
	sent_at    INTEGER,
	position   INTEGER,
	answer     TEXT,
	reason     TEXT
) STRICT;
CREATE INDEX shared_queue_waiting ON shared_queue (seq) WHERE sent_at IS NULL;
CREATE TRIGGER shared_queue_keep BEFORE DELETE ON shared_queue
	BEGIN SELECT RAISE(ABORT, 'shared entries are never deleted'); END;
`,
	// 13: the courier outbox (issue #112). Bundles for a hospital that cannot
	// be reached, kept until it signs a receipt, and on the receiving side the
	// bundles taken in, so a replay is refused after a restart too. Additive:
	// new tables only.
	`
CREATE TABLE courier_bundles (
	bundle_id    TEXT PRIMARY KEY,
	destination  TEXT NOT NULL,
	created_at   INTEGER NOT NULL, -- Unix seconds
	expires_at   INTEGER NOT NULL, -- Unix seconds
	state        TEXT NOT NULL CHECK (state IN ('waiting', 'in_transit', 'delivered')),
	bundle       BLOB,             -- the signed bundle; removed only once delivered
	sha256       BLOB NOT NULL,    -- of the signed bundle: the receipt names it
	delivered_at INTEGER NOT NULL DEFAULT 0,
	CHECK ((state = 'delivered') = (bundle IS NULL))
) STRICT;
CREATE INDEX courier_bundles_destination ON courier_bundles (destination, state);

-- The outbox messages (migration 10) each bundle carries.
CREATE TABLE courier_messages (
	bundle_id  TEXT NOT NULL REFERENCES courier_bundles (bundle_id),
	message_id TEXT NOT NULL,
	PRIMARY KEY (bundle_id, message_id)
) STRICT;
CREATE INDEX courier_messages_message ON courier_messages (message_id);

-- Files written on a device, removed when the bundle's receipt comes back.
CREATE TABLE courier_copies (
	bundle_id TEXT NOT NULL REFERENCES courier_bundles (bundle_id),
	path      TEXT NOT NULL UNIQUE,
	PRIMARY KEY (bundle_id, path)
) STRICT;

-- Receiving side: the two halves of a message too large for one entry.
CREATE TABLE courier_parts (
	sender     TEXT NOT NULL,
	message_id TEXT NOT NULL,
	part       INTEGER NOT NULL CHECK (part BETWEEN 0 AND 1),
	content    BLOB NOT NULL,
	PRIMARY KEY (sender, message_id, part)
) STRICT;

-- Receiving side: bundles taken in, by sender and ID, until they expire,
-- with the exact bytes' SHA-256 and the receipt signed for them, so a device
-- that lost the receipt gets the same one back.
CREATE TABLE courier_seen (
	sender    TEXT NOT NULL,
	bundle_id TEXT NOT NULL,
	expires   INTEGER NOT NULL, -- Unix seconds
	sha256    BLOB,
	receipt   BLOB,
	PRIMARY KEY (sender, bundle_id)
) STRICT;
CREATE INDEX courier_seen_sha256 ON courier_seen (sha256);
`,
	// 14: transfers between hospitals (#45). One row per transfer on each
	// side, with the same ID, unique per other hospital: a hospital cannot
	// touch another's transfer. Additive: a new table only.
	`
CREATE TABLE transfers (
	direction  TEXT NOT NULL CHECK (direction IN ('out', 'in')),
	peer       TEXT NOT NULL, -- the other hospital
	id         TEXT NOT NULL,
	patient    TEXT,          -- this hospital's patient: the sender's, or the receiver's once admitted
	file_id    TEXT,          -- the shared file, once the receiver may read it
	state      TEXT NOT NULL,
	request    TEXT NOT NULL, -- JSON: reason, condition, needs, urgency, who asked
	steps      TEXT NOT NULL, -- JSON: every step, with who and when
	updated_at TEXT NOT NULL,
	PRIMARY KEY (direction, peer, id)
) STRICT;
`,
}
