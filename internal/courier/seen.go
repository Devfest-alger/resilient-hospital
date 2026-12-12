package courier

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"time"
)

// StoreSeen keeps Seen in the node's database (table courier_seen), so a
// bundle taken in before a restart is still refused as a replay after it.
// Accept also keeps there the receipt it signed for each bundle.
type StoreSeen struct {
	DB *sql.DB
}

// Add reports true the first time a sender's bundle ID is seen.
func (s *StoreSeen) Add(sender, bundleID string, expires, now time.Time) (bool, error) {
	return s.add(sender, bundleID, nil, expires, now)
}

// add records a bundle taken in. Rows whose bundle has expired are forgotten
// first: an expired bundle is refused before Seen is asked.
//
// With sum set (Accept), a row already holding the same SHA-256 and no
// receipt yet still counts as first: Accept was cut short after the row was
// written, and the exact same signed bytes may finish it. Entries are stored
// once by sender and ID, so doing it again stores nothing twice. A row made by
// Add without a sum, other bytes, or a receipt already signed: a replay.
func (s *StoreSeen) add(sender, bundleID string, sum []byte, expires, now time.Time) (bool, error) {
	if s.DB == nil {
		return false, errors.New("courier: no database for Seen")
	}
	ctx := context.Background()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM courier_seen WHERE expires <= ?`, now.Unix()); err != nil {
		return false, err
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO courier_seen (sender, bundle_id, expires, sha256) VALUES (?, ?, ?, ?) ON CONFLICT (sender, bundle_id) DO NOTHING`,
		sender, bundleID, expires.Unix(), sum)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 1 {
		return true, tx.Commit()
	}
	if sum == nil {
		return false, nil
	}
	var saved, receipt []byte
	if err := tx.QueryRowContext(ctx, `SELECT sha256, receipt FROM courier_seen WHERE sender = ? AND bundle_id = ?`, sender, bundleID).
		Scan(&saved, &receipt); err != nil {
		return false, err
	}
	return saved != nil && bytes.Equal(saved, sum) && receipt == nil, nil
}

// receipt gives the receipt already signed for the bundle whose exact bytes
// have this SHA-256, while the bundle has not expired, or nil.
func (s *StoreSeen) receipt(ctx context.Context, sum []byte, now time.Time) ([]byte, error) {
	var raw []byte
	err := s.DB.QueryRowContext(ctx,
		`SELECT receipt FROM courier_seen WHERE sha256 = ? AND receipt IS NOT NULL AND expires > ?`, sum, now.Unix()).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return raw, err
}

// saveReceipt keeps the receipt signed for a bundle taken in.
func (s *StoreSeen) saveReceipt(ctx context.Context, sender, bundleID string, sum, receipt []byte) error {
	res, err := s.DB.ExecContext(ctx,
		`UPDATE courier_seen SET receipt = ? WHERE sender = ? AND bundle_id = ? AND sha256 = ? AND receipt IS NULL`,
		receipt, sender, bundleID, sum)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, errors.New("courier: the bundle taken in is no longer in Seen"))
	}
	return nil
}

// acceptSeen is the Seen of one Accept call: the bundle's SHA-256 goes with
// its row.
type acceptSeen struct {
	store *StoreSeen
	sum   []byte
}

func (s *acceptSeen) Add(sender, bundleID string, expires, now time.Time) (bool, error) {
	return s.store.add(sender, bundleID, s.sum, expires, now)
}
