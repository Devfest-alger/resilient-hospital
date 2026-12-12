package courier

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/queue"
)

// States of a bundle in the outbox. Expired is not stored: a bundle not
// delivered by its expiry is shown as expired.
const (
	StateWaiting   = "waiting"    // made, not yet taken by a device
	StateInTransit = "in_transit" // a device took a copy
	StateDelivered = "delivered"  // the destination signed a receipt
	StateExpired   = "expired"    // past its expiry, no receipt
)

const (
	// DefaultLifetime is how long a bundle travels before it expires. The
	// messages it carries are bundled again after that, if still waiting.
	DefaultLifetime = 7 * 24 * time.Hour
	// DefaultCopies is how many devices a bundle may go on (#114).
	DefaultCopies = 2
)

// Members is the signed list of hospitals: *directory.List.
type Members interface {
	envelope.Directory
	SealingKey(name string) (hpke.PublicKey, bool)
}

// Outbox keeps courier bundles for hospitals that cannot be reached, in the
// node's database, until each is confirmed by a receipt signed by its
// destination, or expires.
type Outbox struct {
	DB     *sql.DB
	Self   string
	Signer ed25519.PrivateKey // Self's signing key: it signs the bundles
	// Directory reads the signed list, again for each use.
	Directory func() (Members, error)
	Audit     Recorder
	Now       func() time.Time
	Lifetime  time.Duration // zero: DefaultLifetime
	Copies    int           // zero: DefaultCopies
	// Unreachable names the hospitals the network status (#9) shows as cut
	// off. Run needs it.
	Unreachable func(ctx context.Context) ([]string, error)
	Every       time.Duration // how often Run looks; zero: 30 seconds
	Logger      *slog.Logger
}

// Bundle is one bundle of the outbox, as staff see it.
type Bundle struct {
	ID          string    `json:"id"`
	Destination string    `json:"destination"`
	State       string    `json:"state"`
	Messages    int       `json:"messages"`
	Created     time.Time `json:"created"`
	Expires     time.Time `json:"expires"`
	Delivered   time.Time `json:"delivered"` // the zero time until then
}

func (o *Outbox) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func (o *Outbox) logger() *slog.Logger {
	if o.Logger != nil {
		return o.Logger
	}
	return slog.New(slog.DiscardHandler)
}

// Fill copies the messages waiting for the hospital called to into a new
// bundle, except those already in a bundle that is neither delivered nor
// expired. It returns the new bundle's ID, or "" when there was nothing to
// copy. The messages stay in the outbox of #8: whichever way arrives first,
// the receiver stores each one once.
func (o *Outbox) Fill(ctx context.Context, to string) (string, error) {
	if len(o.Signer) != ed25519.PrivateKeySize || o.Directory == nil {
		return "", errors.New("courier: the outbox has no signing key or signed list")
	}
	list, err := o.Directory()
	if err != nil {
		return "", err
	}
	sealing, ok := list.SealingKey(to)
	if _, signs := list.SigningKey(to); !ok || !signs {
		return "", fmt.Errorf("courier: %s is not a hospital in the signed list", to)
	}
	now := o.now()
	tx, err := o.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	waiting, err := waitingMessages(ctx, tx, to, now)
	if err != nil {
		return "", err
	}
	lifetime := o.Lifetime
	if lifetime <= 0 || lifetime > MaxLifetime {
		lifetime = DefaultLifetime
	}
	expires := now.Add(lifetime)
	var ids []string
	var entries [][]byte
	for _, m := range waiting {
		fragments, err := sealMessage(o.Self, m, sealing, o.Signer, now, expires)
		if err != nil {
			return "", err
		}
		if len(entries)+len(fragments) > MaxEntries {
			break
		}
		ids = append(ids, m.ID)
		entries = append(entries, fragments...)
	}
	if len(entries) == 0 {
		return "", nil
	}
	copies := o.Copies
	if copies <= 0 || copies > MaxCopies {
		copies = DefaultCopies
	}
	h := Header{Version: Version, BundleID: ulid.Make().String(), Sender: o.Self, Destination: to,
		Created: now.Unix(), Expires: expires.Unix(), Copies: copies}
	raw, err := Seal(h, entries, o.Signer)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO courier_bundles (bundle_id, destination, created_at, expires_at, state, bundle, sha256) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		h.BundleID, to, h.Created, h.Expires, StateWaiting, raw, sum[:]); err != nil {
		return "", err
	}
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `INSERT INTO courier_messages (bundle_id, message_id) VALUES (?, ?)`, h.BundleID, id); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	o.logger().Info("courier bundle made", "to", to, "bundle", h.BundleID, "messages", len(ids))
	return h.BundleID, nil
}

// waitingMessages selects a bounded batch inside the same write transaction
// that creates its bundle. Live bundles never starve later messages.
func waitingMessages(ctx context.Context, tx *sql.Tx, to string, now time.Time) ([]queue.Outgoing, error) {
	rows, err := tx.QueryContext(ctx, `SELECT o.id,o.to_hospital,o.kind,o.body,o.created_at
 FROM outbox o WHERE o.to_hospital = ? AND o.state = ? AND NOT EXISTS (
 SELECT 1 FROM courier_messages m JOIN courier_bundles b ON b.bundle_id=m.bundle_id
 WHERE m.message_id=o.id AND b.destination=o.to_hospital AND b.state<>? AND b.expires_at>?)
 ORDER BY o.seq LIMIT ?`, to, queue.Waiting, StateDelivered, now.Unix(), MaxEntries)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []queue.Outgoing
	for rows.Next() {
		var m queue.Outgoing
		if err := rows.Scan(&m.ID, &m.To, &m.Kind, &m.Body, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Run fills a bundle for each hospital the network status shows as cut off,
// until ctx ends. It first waits one round, so the status has checked every
// hospital at least once.
func (o *Outbox) Run(ctx context.Context) {
	every := o.Every
	if every <= 0 {
		every = 30 * time.Second
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
		cut, err := o.Unreachable(ctx)
		if err != nil {
			o.logger().Warn("courier outbox: no network status", "err", err)
			continue
		}
		for _, h := range cut {
			if _, err := o.Fill(ctx, h); err != nil && ctx.Err() == nil {
				o.logger().Error("courier outbox", "to", h, "err", err)
			}
		}
	}
}

// Confirm takes a receipt back. A receipt signed by the bundle's destination,
// from the signed list as it is now, for a bundle this hospital made for that
// hospital, with the bundle's exact fingerprint, deletes the bundle's bytes
// from the outbox, marks the messages it carried as delivered, and is written
// to the audit first. A receipt for a bundle already delivered changes
// nothing. Anything else is ErrRejected; the reason goes to the local audit.
func (o *Outbox) Confirm(ctx context.Context, raw []byte) error {
	if o.Directory == nil || o.Audit == nil {
		return ErrRejected
	}
	r, why, done := o.checkReceipt(ctx, raw)
	if done {
		return o.cleanCopies(ctx, r.BundleID, r.SHA256)
	}
	if why != "" {
		o.record(ctx, r.Destination, audit.Denied, why)
		return ErrRejected
	}
	// Audit first: nothing leaves the outbox unseen.
	if err := o.record(ctx, r.Destination, audit.Allowed, fmt.Sprintf("bundle %s receipt verified from %s", r.BundleID, r.Destination)); err != nil {
		return ErrRejected
	}
	now := o.now()
	tx, err := o.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx,
		`UPDATE courier_bundles SET state = ?, bundle = NULL, delivered_at = ? WHERE bundle_id = ? AND destination = ? AND state <> ?`,
		StateDelivered, now.Unix(), r.BundleID, r.Destination, StateDelivered)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, errors.New("courier: the bundle changed while its receipt was checked"))
	}
	rows, err := tx.QueryContext(ctx, `SELECT message_id FROM courier_messages WHERE bundle_id = ?`, r.BundleID)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if err := queue.MarkDelivered(ctx, tx, r.Destination, ids, now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return o.cleanCopies(ctx, r.BundleID, r.SHA256)
}

// checkReceipt runs every check on a receipt. done means it confirms a
// bundle already delivered: nothing to do.
func (o *Outbox) checkReceipt(ctx context.Context, raw []byte) (r Receipt, why string, done bool) {
	list, err := o.Directory()
	if err != nil {
		return r, "receipt: cannot read the signed list", false
	}
	r, why = readReceipt(raw, list)
	if why != "" {
		return r, why, false
	}
	if r.Sender != o.Self {
		return r, fmt.Sprintf("receipt from %s for a bundle %s made, not this hospital", r.Destination, r.Sender), false
	}
	var destination, state string
	var sum []byte
	err = o.DB.QueryRowContext(ctx, `SELECT destination, state, sha256 FROM courier_bundles WHERE bundle_id = ?`, r.BundleID).
		Scan(&destination, &state, &sum)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return r, fmt.Sprintf("receipt from %s for bundle %s, which is not in the outbox", r.Destination, r.BundleID), false
	case err != nil:
		return r, "receipt: cannot read the outbox", false
	}
	// Only the hospital a bundle was made for confirms it.
	if destination != r.Destination {
		return r, fmt.Sprintf("receipt from %s for bundle %s, which was made for %s", r.Destination, r.BundleID, destination), false
	}
	if !bytes.Equal(sum, r.SHA256) {
		return r, fmt.Sprintf("receipt from %s for bundle %s names other bytes", r.Destination, r.BundleID), false
	}
	if state == StateDelivered {
		return r, "", true
	}
	return r, "", false
}

func (o *Outbox) record(ctx context.Context, who, decision, reason string) error {
	if who == "" {
		who = "courier"
	}
	if len(reason) > 256 {
		reason = reason[:256]
	}
	_, err := o.Audit.Append(ctx, audit.Record{Who: who, Role: "courier", Action: "courier_receipt", Decision: decision, Reason: reason})
	return err
}

// List shows the outbox's bundles, newest first, at most limit.
func (o *Outbox) List(ctx context.Context, limit int) ([]Bundle, error) {
	if limit < 1 || limit > 100 {
		limit = 100
	}
	rows, err := o.DB.QueryContext(ctx,
		`SELECT b.bundle_id, b.destination, b.state, b.created_at, b.expires_at, b.delivered_at,
		        (SELECT COUNT(*) FROM courier_messages m WHERE m.bundle_id = b.bundle_id)
		 FROM courier_bundles b ORDER BY b.created_at DESC, b.bundle_id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := o.now().Unix()
	var out []Bundle
	for rows.Next() {
		var b Bundle
		var created, expires, delivered int64
		if err := rows.Scan(&b.ID, &b.Destination, &b.State, &created, &expires, &delivered, &b.Messages); err != nil {
			return nil, err
		}
		b.Created, b.Expires = time.Unix(created, 0).UTC(), time.Unix(expires, 0).UTC()
		if delivered > 0 {
			b.Delivered = time.Unix(delivered, 0).UTC()
		}
		if b.State != StateDelivered && now >= expires {
			b.State = StateExpired
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
