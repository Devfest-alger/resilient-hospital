package courier

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Export writes device copies without overwriting files. The registered paths
// survive a restart so receipt confirmation can remove them when mounted again.
// Device enrollment and remote device revocation belong to #114.
func (o *Outbox) Export(ctx context.Context, to, dir string) ([]string, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	tx, err := o.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT bundle_id,bundle FROM courier_bundles WHERE destination=? AND state<>? AND expires_at>? ORDER BY created_at,bundle_id LIMIT 32`, to, StateDelivered, o.now().Unix())
	if err != nil {
		return nil, err
	}
	type copy struct {
		id  string
		raw []byte
	}
	var all []copy
	for rows.Next() {
		var c copy
		if err := rows.Scan(&c.id, &c.raw); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Persist cleanup intentions before writing any device file. A power cut or
	// a partial write must never leave a copy unknown to receipt cleanup.
	var paths []string
	for _, c := range all {
		if !identifier.MatchString(c.id) {
			return nil, errors.New("courier: invalid stored bundle ID")
		}
		path := filepath.Join(root, c.id+".bundle")
		if _, err := tx.ExecContext(ctx, `INSERT INTO courier_copies (bundle_id,path) VALUES (?,?) ON CONFLICT (path) DO NOTHING`, c.id, path); err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	for i, c := range all {
		if err := o.writeCopy(ctx, c.id, c.raw, paths[i]); err != nil {
			return nil, err
		}
	}
	return paths, nil
}

func (o *Outbox) writeCopy(ctx context.Context, id string, raw []byte, path string) error {
	tx, err := o.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Serialize export against receipt processing. A delivered bundle cannot
	// be recreated by an export that started before its receipt arrived.
	var state string
	if err := tx.QueryRowContext(ctx, `SELECT state FROM courier_bundles WHERE bundle_id=?`, id).Scan(&state); err != nil {
		return err
	}
	if state == StateDelivered {
		return errors.New("courier: bundle was delivered during export")
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(raw)
	syncErr := f.Sync()
	closeErr := f.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE courier_bundles SET state=? WHERE bundle_id=?`, StateInTransit, id); err != nil {
		return err
	}
	return tx.Commit()
}

// cleanCopies only removes regular files still containing the authenticated
// bundle. Missing/unmounted devices stay queued for cleanup on receipt replay.
func (o *Outbox) cleanCopies(ctx context.Context, id string, sum []byte) error {
	rows, err := o.DB.QueryContext(ctx, `SELECT path FROM courier_copies WHERE bundle_id=?`, id)
	if err != nil {
		return err
	}
	var paths []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			return err
		}
		paths = append(paths, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range paths {
		info, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			// A removed file and an absent device cannot be distinguished. Retain the
			// cleanup row so a reconnected device can be checked on another confirm.
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("courier: copy is not a regular file: %s", p)
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		opened, statErr := f.Stat()
		raw, readErr := io.ReadAll(io.LimitReader(f, MaxBundle+1))
		closeErr := f.Close()
		if err := errors.Join(statErr, readErr, closeErr); err != nil {
			return err
		}
		digest := sha256.Sum256(raw)
		if !os.SameFile(info, opened) || len(raw) > MaxBundle || !bytes.Equal(digest[:], sum) {
			return fmt.Errorf("courier: copy changed: %s", p)
		}
		if err := os.Remove(p); err != nil {
			return err
		}
		if _, err := o.DB.ExecContext(ctx, `DELETE FROM courier_copies WHERE bundle_id=? AND path=?`, id, p); err != nil {
			return err
		}
	}
	return nil
}
