package feed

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
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
)

// restoreKey in meta holds the gateway position of a rebuild in progress.
// It is absent when there is nothing to rebuild.
const restoreKey = "restore_next"

// Sibling is another node of the same hospital that this node reads.
type Sibling struct {
	Name string
	// URL is the node port, such as https://a-gateway:8443.
	URL string
	// Client is pinned to the sibling's key (nodetls.ClientConfig).
	Client *http.Client
}

// Reader keeps this node in step with its siblings: it reads their feeds
// and saves what is addressed to this node. Local work never waits for it.
type Reader struct {
	DB       *sql.DB
	Log      *Log // this node's own feed
	Siblings []Sibling
	Status   *Status
	// Apply, if set, runs in the transaction that saves a new event, so the
	// event and its effect are saved together. It never sees an event twice.
	Apply func(ctx context.Context, tx *sql.Tx, e Event) error
	// Every is the wait between two asks; it doubles after a failure, up to
	// MaxWait. Defaults: one second and 15 seconds, as in the contract.
	Every, MaxWait time.Duration
	Logger         *slog.Logger
	Now            func() time.Time
}

func (r *Reader) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Reader) every() time.Duration {
	if r.Every > 0 {
		return r.Every
	}
	return time.Second
}

func (r *Reader) maxWait() time.Duration {
	if r.MaxWait > 0 {
		return r.MaxWait
	}
	return 15 * time.Second
}

func (r *Reader) logger() *slog.Logger {
	if r.Logger != nil {
		return r.Logger
	}
	return slog.New(slog.DiscardHandler)
}

// self returns this node's hospital and name, from its own source.
func (r *Reader) self() (hospital, node string) {
	hospital, node, _, _ = ParseSource(r.Log.Source())
	return hospital, node
}

// errRejected marks a page that arrived but failed the checks.
type errRejected struct{ err error }

func (e errRejected) Error() string { return "rejected page: " + e.err.Error() }
func (e errRejected) Unwrap() error { return e.err }

// Run follows every sibling until ctx ends. On a rebuilt department node it
// also recovers, from the gateway, what the gateway had received from it.
func (r *Reader) Run(ctx context.Context) {
	r.loadHeard(ctx)
	var wg sync.WaitGroup
	for _, s := range r.Siblings {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.follow(ctx, s.Name, true, func(ctx context.Context) (bool, error) { return r.Pull(ctx, s) })
		}()
		if s.Name == config.Gateway {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r.restore(ctx, s)
			}()
		}
	}
	wg.Wait()
}

// loadHeard fills the banner's "last heard" from the database.
func (r *Reader) loadHeard(ctx context.Context) {
	rows, err := r.DB.QueryContext(ctx, `SELECT sibling, heard_at FROM cursors`)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var name, at string
		if rows.Scan(&name, &at) != nil {
			return
		}
		if t, err := time.Parse(time.RFC3339, at); err == nil {
			r.Status.heard(name, t)
		}
	}
}

// errDone stops follow.
var errDone = errors.New("done")

// follow calls pull every second while it works, with a growing wait after
// a failure, until ctx ends or pull returns errDone. With track, the result
// shows in the banner.
func (r *Reader) follow(ctx context.Context, name string, track bool, pull func(context.Context) (bool, error)) {
	wait := r.every()
	for ctx.Err() == nil {
		more, err := pull(ctx)
		switch {
		case ctx.Err() != nil, errors.Is(err, errDone):
			return
		case err != nil:
			if rejected := (errRejected{}); errors.As(err, &rejected) {
				r.logger().Warn("sibling sent a bad page", "sibling", name, "err", err)
			}
			if track && r.Status.failed(name, r.now()) {
				r.logger().Warn("sibling unreachable", "sibling", name, "err", err)
			}
			wait = min(wait*2, r.maxWait())
		default:
			if track && r.Status.ok(name, r.now()) {
				r.logger().Info("sibling reachable", "sibling", name)
			}
			wait = r.every()
			if more {
				continue
			}
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

type cursor struct {
	source string
	next   int64
}

// Pull asks a sibling once for what comes after the last saved number, and
// saves the answer. more is true when there may be more to read right away.
func (r *Reader) Pull(ctx context.Context, s Sibling) (more bool, err error) {
	var cur cursor
	err = r.DB.QueryRowContext(ctx, `SELECT source, next FROM cursors WHERE sibling = ?`, s.Name).Scan(&cur.source, &cur.next)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	q := url.Values{"after": {strconv.FormatInt(cur.next, 10)}}
	if cur.source != "" {
		q.Set("source", cur.source)
	}
	var page Page
	if err := get(ctx, s, "/feed?"+q.Encode(), &page); err != nil {
		return false, err
	}
	hospital, _ := r.self()
	if err := checkSource(page.Source, hospital, s.Name); err != nil {
		return false, errRejected{err}
	}
	if cur.source != "" && page.Source != cur.source {
		// The sibling was rebuilt and started a new life: read it from 0.
		if len(page.Events) != 0 || page.Next != 0 {
			return false, errRejected{errors.New("a new life must start with an empty page")}
		}
		r.logger().Info("sibling started a new life", "sibling", s.Name, "old", cur.source, "new", page.Source)
		return true, r.save(ctx, s.Name, Page{Source: page.Source, Next: 0})
	}
	if err := r.checkPage(&page, cur.next); err != nil {
		return false, errRejected{err}
	}
	if cur.source != "" && page.Next == cur.next && len(page.Events) == 0 {
		return false, nil // nothing new
	}
	return page.Next > cur.next, r.save(ctx, s.Name, page)
}

func checkSource(source, hospital, node string) error {
	h, n, _, err := ParseSource(source)
	if err != nil {
		return err
	}
	if h != hospital || n != node {
		return fmt.Errorf("source %q does not belong to %s.%s", source, hospital, node)
	}
	return nil
}

// checkPage checks a page read after `after`: increasing numbers, all
// after `after` and not past next, every event valid and addressed to us.
func (r *Reader) checkPage(page *Page, after int64) error {
	_, self := r.self()
	if len(page.Events) > MaxPageSize {
		return fmt.Errorf("%d events in one page", len(page.Events))
	}
	if page.Next < after {
		return fmt.Errorf("next %d goes back before %d", page.Next, after)
	}
	prev := after
	for i := range page.Events {
		e := &page.Events[i]
		if err := checkReceived(e, page.Source); err != nil {
			return err
		}
		if e.Seq <= prev {
			return fmt.Errorf("seq %d after %d: out of order", e.Seq, prev)
		}
		if !slices.Contains(e.To, self) {
			return fmt.Errorf("seq %d is not addressed to %s", e.Seq, self)
		}
		prev = e.Seq
	}
	if page.Next < prev {
		return fmt.Errorf("next %d is before seq %d", page.Next, prev)
	}
	return nil
}

// save stores a page and the new cursor in one transaction. Receiving the
// same page twice changes nothing.
func (r *Reader) save(ctx context.Context, sibling string, page Page) error {
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := r.now().Format(time.RFC3339)
	for _, e := range page.Events {
		if err := r.insert(ctx, tx, e, now); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO cursors (sibling, source, next, heard_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT (sibling) DO UPDATE SET source = excluded.source, next = excluded.next, heard_at = excluded.heard_at`,
		sibling, page.Source, page.Next, now); err != nil {
		return err
	}
	return tx.Commit()
}

// insert saves one received event, and applies it if it is new.
func (r *Reader) insert(ctx context.Context, tx *sql.Tx, e Event, now string) error {
	to, err := json.Marshal(e.To)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO received (source, seq, id, type, at, by, "to", subject, data, received_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (source, seq) DO NOTHING`,
		e.Source, e.Seq, e.ID, e.Type, e.At, e.By, string(to), e.Subject, string(e.Data), now)
	if err != nil {
		return fmt.Errorf("save %s %d: %w", e.Source, e.Seq, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 || r.Apply == nil {
		return err
	}
	return r.Apply(ctx, tx, e)
}

// restore recovers, on a rebuilt department node, the events the gateway
// had received from this node's earlier lives (M1-15). It retries until it
// is done, without stopping local work.
func (r *Reader) restore(ctx context.Context, gateway Sibling) {
	r.follow(ctx, "gateway copy", false, func(ctx context.Context) (bool, error) {
		more, err := r.RestoreOnce(ctx, gateway)
		if err == nil && !more {
			return false, errDone
		}
		return more, err
	})
}

// RestoreOnce reads one page of the gateway's copy. more is false when the
// rebuild is complete, or was never needed.
func (r *Reader) RestoreOnce(ctx context.Context, gateway Sibling) (more bool, err error) {
	var value string
	err = r.DB.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, restoreKey).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	after, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return false, err
	}
	var page CopyPage
	if err := get(ctx, gateway, "/copy?after="+strconv.FormatInt(after, 10), &page); err != nil {
		return false, err
	}
	hospital, self := r.self()
	if len(page.Events) > MaxPageSize {
		return false, errRejected{fmt.Errorf("%d events in one page", len(page.Events))}
	}
	if len(page.Events) > 0 && page.Next <= after {
		return false, errRejected{fmt.Errorf("next %d does not move past %d", page.Next, after)}
	}
	keep := page.Events[:0]
	for i := range page.Events {
		e := page.Events[i]
		if err := checkSource(e.Source, hospital, self); err != nil {
			return false, errRejected{err}
		}
		if err := checkReceived(&e, e.Source); err != nil {
			return false, errRejected{err}
		}
		if e.Source == r.Log.Source() { // this life's events are already here
			continue
		}
		// After a restore, the events saved before the backup are here too.
		// Applying them again would count a stock move twice.
		var mine int
		if err := r.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE id = ?`, e.ID).Scan(&mine); err != nil {
			return false, err
		}
		if mine == 0 {
			keep = append(keep, e)
		}
	}

	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	now := r.now().Format(time.RFC3339)
	for _, e := range keep {
		if err := r.insert(ctx, tx, e, now); err != nil {
			return false, err
		}
	}
	if len(page.Events) == 0 {
		_, err = tx.ExecContext(ctx, `DELETE FROM meta WHERE key = ?`, restoreKey)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE meta SET value = ? WHERE key = ?`, strconv.FormatInt(page.Next, 10), restoreKey)
	}
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	if len(page.Events) == 0 {
		r.logger().Info("rebuild from the gateway's copy complete")
	}
	return len(page.Events) > 0, nil
}

// get reads a JSON answer from a sibling. The whole body is read, within a
// size limit, before it is decoded; unknown fields and trailing data are
// refused.
func get(ctx context.Context, s Sibling, path string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.URL+path, nil)
	if err != nil {
		return err
	}
	resp, err := s.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", s.Name, resp.Status)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		return errRejected{fmt.Errorf("content type %q", ct)}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxPageBytes+1))
	if err != nil {
		return err
	}
	if len(raw) > MaxPageBytes {
		return errRejected{fmt.Errorf("page over %d bytes", MaxPageBytes)}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errRejected{err}
	}
	if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return errRejected{errors.New("data after the page")}
	}
	return nil
}
