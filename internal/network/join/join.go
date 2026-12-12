// Package join lets a new hospital ask to join, and the hospitals approve it
// (#181).
//
// The newcomer, on its own PC, makes its keys and its Nebula authority, and
// sends only the public parts, with the invitation code it was given, to the
// join door of the inviting hospital's gateway. The door checks the code
// (package invite), drafts the next signed list with the newcomer added, and
// keeps it as a request. An administrator of each hospital reads the request
// and approves it: its gateway checks that the draft is exactly the list it
// trusts plus that one hospital, signs it, and sends the signature to the door.
// When the signatures are enough for the trusted list's rule, the door
// proposes the list to the agreement (#179).
package join

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
	"github.com/Devfest-alger/resilient-hospital/internal/network/invite"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
	_ "modernc.org/sqlite"
)

// Limits of the door, which guests reach before anyone trusts them.
const (
	MaxRequest = 16 << 10 // bytes of one request
	PerMinute  = 6        // requests the door reads in a minute, from everyone
)

// States of a request.
const (
	Pending  = "pending"  // waiting for signatures
	Proposed = "proposed" // agreed: see Answer
	Stale    = "stale"    // the trusted list changed under it: ask again
	Refused  = "refused"  // refused by the hospital whose door holds it
)

var (
	ErrBusy     = errors.New("join: too many requests, try again in a minute")
	ErrRequest  = errors.New("join: not a valid request")
	ErrUnknown  = errors.New("join: no such request")
	ErrClosed   = errors.New("join: the request is no longer pending")
	ErrDraft    = errors.New("join: the draft is not the trusted list plus one hospital")
	ErrNotYours = errors.New("join: this hospital may not sign")
)

// Request is what the newcomer sends: public parts only.
type Request struct {
	Code       string `json:"code"`
	Name       string `json:"name"`
	Address    string `json:"address"`     // Nebula address, e.g. 10.42.4.1
	Range      string `json:"range"`       // e.g. 10.42.4.0/24
	NebulaCA   string `json:"nebula_ca"`   // its authority certificate, PEM
	SigningKey string `json:"signing_key"` // base64, from "directory keygen"
	SealingKey string `json:"sealing_key"`
}

// Waiting is a request as the hospitals see it.
type Waiting struct {
	ID          string   `json:"id"`
	At          string   `json:"at"` // the hospital whose door holds it
	Name        string   `json:"name"`
	Address     string   `json:"address"`
	Range       string   `json:"range"`
	Fingerprint string   `json:"fingerprint"`
	SignedBy    []string `json:"signed_by"`
	Need        int      `json:"need"`
	Signers     []string `json:"signers"` // who may sign
	State       string   `json:"state"`
	Answer      string   `json:"answer,omitempty"`
	Reason      string   `json:"reason,omitempty"`
	Position    uint64   `json:"position,omitempty"`
	Draft       []byte   `json:"draft"`
}

// Door is one gateway's join door and its requests.
type Door struct {
	db       *sql.DB
	hospital string
	book     *invite.Book
	// Base is the list this hospital trusts now: the last agreed one, or the
	// one it imported.
	Base func(context.Context) (*directory.List, error)
	// Propose sends a list entry to the agreement.
	Propose func(ctx context.Context, entry []byte) (uint64, rules.Decision, error)
	// Audit writes one line; an error means the step did not happen.
	Audit func(ctx context.Context, action, decision, reason string) error
	Now   func() time.Time

	signing sync.Mutex // one change of a request at a time

	mu     sync.Mutex // the rate limit
	window time.Time
	count  int
}

const schema = `
CREATE TABLE IF NOT EXISTS requests (
	id       TEXT PRIMARY KEY,
	name     TEXT NOT NULL,
	draft    BLOB NOT NULL,
	state    TEXT NOT NULL,
	answer   TEXT NOT NULL DEFAULT '',
	reason   TEXT NOT NULL DEFAULT '',
	position INTEGER NOT NULL DEFAULT 0,
	need     INTEGER NOT NULL DEFAULT 0, -- once proposed: counted then
	signers  TEXT NOT NULL DEFAULT '',   -- once proposed: who could sign then
	at       INTEGER NOT NULL
) STRICT;`

// Open opens the door's requests.
func Open(path, hospital string, book *invite.Book) (*Door, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, q := range []string{"PRAGMA busy_timeout = 5000", schema} {
		if _, err := db.Exec(q); err != nil {
			db.Close()
			return nil, fmt.Errorf("join: %w", err)
		}
	}
	return &Door{db: db, hospital: hospital, book: book, Now: time.Now}, nil
}

func (d *Door) Close() error { return d.db.Close() }

// allow is the door's rate limit, for everyone at once: guests are few.
func (d *Door) allow() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.Now()
	if now.Sub(d.window) >= time.Minute {
		d.window, d.count = now, 0
	}
	d.count++
	return d.count <= PerMinute
}

// Ask handles one request from a guest. It returns the waiting request.
func (d *Door) Ask(ctx context.Context, body []byte) (Waiting, error) {
	if !d.allow() {
		return Waiting{}, ErrBusy
	}
	if len(body) > MaxRequest {
		return Waiting{}, ErrRequest
	}
	var r Request
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil || dec.More() {
		return Waiting{}, ErrRequest
	}
	// The code first, without using it: nobody without one gets further.
	inv, err := d.book.Read(r.Code)
	if err != nil {
		return d.refused(ctx, r.Name, err)
	}
	if inv.Name != r.Name {
		return d.refused(ctx, r.Name, invite.ErrName)
	}
	base, err := d.Base(ctx)
	if err != nil {
		return Waiting{}, err
	}
	draft, err := drafted(base, r)
	if err != nil {
		return d.refused(ctx, r.Name, err)
	}
	if _, err := d.book.Use(ctx, r.Code, r.Name, d.Now()); err != nil {
		return d.refused(ctx, r.Name, err)
	}
	id := make([]byte, 8)
	rand.Read(id)
	w := Waiting{ID: hex.EncodeToString(id)}
	fp, _ := directory.Fingerprint(draft)
	if err := d.Audit(ctx, "join_request", "allowed", fmt.Sprintf("%s asks to join with invitation, list %s", r.Name, fp)); err != nil {
		return Waiting{}, err
	}
	if _, err := d.db.ExecContext(ctx, `INSERT INTO requests (id, name, draft, state, at) VALUES (?, ?, ?, ?, ?)`,
		w.ID, r.Name, draft, Pending, d.Now().Unix()); err != nil {
		return Waiting{}, err
	}
	return d.Get(ctx, w.ID)
}

func (d *Door) refused(ctx context.Context, name string, why error) (Waiting, error) {
	if len(name) > 64 {
		name = name[:64]
	}
	if err := d.Audit(ctx, "join_request", "denied", fmt.Sprintf("join request for %q refused: %v", name, why)); err != nil {
		return Waiting{}, err
	}
	return Waiting{}, why
}

// drafted is the base list, one version up, with the newcomer added.
func drafted(base *directory.List, r Request) ([]byte, error) {
	m := directory.Member{Name: r.Name, Type: "hospital", NebulaCA: r.NebulaCA}
	var err error
	if m.Address, err = netip.ParseAddr(r.Address); err != nil {
		return nil, fmt.Errorf("%w: address", ErrRequest)
	}
	if m.Range, err = netip.ParsePrefix(r.Range); err != nil {
		return nil, fmt.Errorf("%w: range", ErrRequest)
	}
	if m.SigningKey, err = base64.StdEncoding.DecodeString(r.SigningKey); err != nil {
		return nil, fmt.Errorf("%w: signing_key", ErrRequest)
	}
	if m.SealingKey, err = base64.StdEncoding.DecodeString(r.SealingKey); err != nil {
		return nil, fmt.Errorf("%w: sealing_key", ErrRequest)
	}
	if _, exists := base.Member(r.Name); exists {
		return nil, fmt.Errorf("%w: %s is already listed", ErrRequest, r.Name)
	}
	c := base.Content()
	c.Version++
	c.Members = append(c.Members, m)
	raw, err := directory.New(c) // checks the member: addresses, keys, certificate
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRequest, err)
	}
	return raw, nil
}

// Check is what an approving hospital runs before it signs: the draft must be
// exactly its trusted list, one version up, plus one hospital. It returns
// that hospital.
func Check(base *directory.List, draft []byte) (directory.Member, error) {
	c, _, err := directory.Inspect(draft)
	if err != nil {
		return directory.Member{}, ErrDraft
	}
	b := base.Content()
	if c.Version != b.Version+1 || len(c.Members) != len(b.Members)+1 || c.Rule != b.Rule ||
		!reflect.DeepEqual(c.Founders, b.Founders) || !reflect.DeepEqual(c.Members[:len(b.Members)], b.Members) {
		return directory.Member{}, ErrDraft
	}
	m := c.Members[len(b.Members)]
	if m.Type != "hospital" {
		return directory.Member{}, ErrDraft
	}
	return m, nil
}

// List returns the requests, newest first.
func (d *Door) List(ctx context.Context) ([]Waiting, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT id FROM requests ORDER BY at DESC, id LIMIT 50`)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []Waiting{}
	for _, id := range ids {
		w, err := d.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, nil
}

// Get returns one request, with who signed it so far.
func (d *Door) Get(ctx context.Context, id string) (Waiting, error) {
	w := Waiting{ID: id, At: d.hospital}
	var need int
	var signers string
	err := d.db.QueryRowContext(ctx, `SELECT name, draft, state, answer, reason, position, need, signers FROM requests WHERE id = ?`, id).
		Scan(&w.Name, &w.Draft, &w.State, &w.Answer, &w.Reason, &w.Position, &need, &signers)
	if errors.Is(err, sql.ErrNoRows) {
		return w, ErrUnknown
	}
	if err != nil {
		return w, err
	}
	w.Fingerprint, _ = directory.Fingerprint(w.Draft)
	if c, _, err := directory.Inspect(w.Draft); err == nil {
		m := c.Members[len(c.Members)-1]
		w.Address, w.Range = m.Address.String(), m.Range.String()
	}
	if w.State == Proposed {
		// Counted against the list trusted when it was proposed: the
		// trusted list now may be this one.
		_, w.SignedBy, _ = directory.Inspect(w.Draft)
		w.Need, w.Signers = need, strings.Split(signers, ",")
	} else if base, err := d.Base(ctx); err == nil {
		w.Signers, w.Need = directory.Signers(base.Content())
		w.SignedBy, _, _ = base.Signed(w.Draft)
	}
	if w.SignedBy == nil {
		w.SignedBy = []string{}
	}
	return w, nil
}

// Sign adds signer's signature to a request; signer comes from the caller's
// verified identity, never from what it says. When the signatures are
// enough, the list is proposed. Proposing again (Retry) is the same call
// with no new signature.
func (d *Door) Sign(ctx context.Context, id, signer string, sig []byte) (Waiting, error) {
	d.signing.Lock() // signatures may arrive together
	defer d.signing.Unlock()
	w, err := d.Get(ctx, id)
	if err != nil {
		return w, err
	}
	if w.State != Pending {
		return w, ErrClosed
	}
	base, err := d.Base(ctx)
	if err != nil {
		return w, err
	}
	if _, err := Check(base, w.Draft); err != nil {
		// The trusted list moved on: these signatures can never count.
		d.db.ExecContext(ctx, `UPDATE requests SET state = ? WHERE id = ?`, Stale, id)
		d.Audit(ctx, "join_signature", "denied", fmt.Sprintf("join of %s: the trusted list changed, ask again", w.Name))
		return d.Get(ctx, id)
	}
	draft := w.Draft
	if sig != nil {
		if draft, err = base.Countersign(w.Draft, signer, sig); err != nil {
			d.Audit(ctx, "join_signature", "denied", fmt.Sprintf("join of %s: signature by %s refused", w.Name, signer))
			return w, ErrNotYours
		}
		if err := d.Audit(ctx, "join_signature", "allowed", fmt.Sprintf("join of %s: signed by %s, list %s", w.Name, signer, w.Fingerprint)); err != nil {
			return w, err
		}
		if _, err := d.db.ExecContext(ctx, `UPDATE requests SET draft = ? WHERE id = ?`, draft, id); err != nil {
			return w, err
		}
	}
	good, need, err := base.Signed(draft)
	if err != nil || len(good) < need {
		return d.Get(ctx, id)
	}
	// Enough: the hospitals agree on it, and every one decides it alike.
	position, decision, err := d.Propose(ctx, append([]byte(rules.ListPrefix), draft...))
	if err != nil {
		d.Audit(ctx, "join_proposed", "denied", fmt.Sprintf("join of %s: not agreed yet (%v), will try again at the next signature or approval", w.Name, err))
		return d.Get(ctx, id)
	}
	who, _ := directory.Signers(base.Content())
	if _, err := d.db.ExecContext(ctx, `UPDATE requests SET state = ?, answer = ?, reason = ?, position = ?, need = ?, signers = ? WHERE id = ?`,
		Proposed, decision.Answer, decision.Reason, position, need, strings.Join(who, ","), id); err != nil {
		return w, err
	}
	result := "allowed"
	if decision.Answer != rules.Accepted {
		result = "denied"
	}
	d.Audit(ctx, "join_proposed", result, fmt.Sprintf("join of %s: agreed at position %d, %s %s", w.Name, position, decision.Answer, decision.Reason))
	return d.Get(ctx, id)
}

// Refuse closes a pending request at this door. Another hospital's refusal
// is only its own audit line: it simply does not sign.
func (d *Door) Refuse(ctx context.Context, id, who string) (Waiting, error) {
	d.signing.Lock()
	defer d.signing.Unlock()
	w, err := d.Get(ctx, id)
	if err != nil {
		return w, err
	}
	if w.State != Pending {
		return w, ErrClosed
	}
	if err := d.Audit(ctx, "join_refuse", "allowed", fmt.Sprintf("join of %s refused at %s by %s", w.Name, d.hospital, who)); err != nil {
		return w, err
	}
	if _, err := d.db.ExecContext(ctx, `UPDATE requests SET state = ? WHERE id = ? AND state = ?`, Refused, id, Pending); err != nil {
		return w, err
	}
	return d.Get(ctx, id)
}
