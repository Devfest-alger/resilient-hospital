// Package staff lets people sign in with their own account, and refuses what
// their role does not allow.
//
// The gateway creates accounts. Each account reaches the departments where the
// person works through the hospital's feed, with the password's hash, and is
// checked there. So a department signs people in with every other machine off.
package staff

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/feed"
)

const (
	eventSaved    = "staff.saved"
	eventDisabled = "staff.disabled"
)

var (
	ErrInvalid    = errors.New("staff: invalid account")
	ErrNotGateway = errors.New("staff: accounts are managed on the gateway only")
	ErrNotFound   = errors.New("staff: no such account")
	ErrDisabled   = errors.New("staff: the account is disabled")
	ErrLastAdmin  = errors.New("staff: the hospital needs one enabled administrator")
	ErrHasAdmin   = errors.New("staff: the hospital already has an administrator")
)

var staffID = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)

// Account is one person.
type Account struct {
	ID       string   `json:"id"` // such as staff-017
	Name     string   `json:"name"`
	Roles    []RoleIn `json:"roles"`
	Disabled bool     `json:"disabled"`
}

// saved is what a staff.saved event carries.
type saved struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Hash  string   `json:"hash"`
	Roles []RoleIn `json:"roles"`
}

// Auditor is the node's audit log.
type Auditor interface {
	Append(ctx context.Context, r audit.Record) (audit.Line, error)
}

// Service keeps the accounts and sessions of one node.
type Service struct {
	db      *sql.DB
	log     *feed.Log
	audit   Auditor
	here    []string // the departments this node runs
	gateway bool
	cookie  string
	logger  *slog.Logger
	now     func() time.Time

	mu       sync.Mutex
	sessions map[string]*session
}

// New makes the service of the node described by cfg.
func New(cfg *config.Config, db *sql.DB, log *feed.Log, a Auditor, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	here := slices.Clone(cfg.Departments)
	if cfg.Gateway {
		here = append(here, config.Gateway)
	}
	return &Service{
		db: db, log: log, audit: a, here: here, gateway: cfg.Gateway, logger: logger, now: time.Now,
		// Browsers share cookies between ports: one name for each node.
		cookie:   "session-" + cfg.Hospital + "-" + cfg.Name(),
		sessions: map[string]*session{},
	}
}

func (a Account) validate() error {
	if !staffID.MatchString(a.ID) {
		return fmt.Errorf("%w: the number is 2 to 32 small letters, digits and hyphens, starting with a letter", ErrInvalid)
	}
	if strings.TrimSpace(a.Name) == "" || len(a.Name) > 128 || strings.ContainsFunc(a.Name, unicode.IsControl) {
		return fmt.Errorf("%w: a name of at most 128 bytes is required", ErrInvalid)
	}
	if len(a.Roles) == 0 || len(a.Roles) > 8 {
		return fmt.Errorf("%w: 1 to 8 roles are required", ErrInvalid)
	}
	seen := map[RoleIn]bool{}
	for _, r := range a.Roles {
		if !r.valid() || seen[r] {
			return fmt.Errorf("%w: role %q in %q does not exist or is repeated", ErrInvalid, r.Role, r.Department)
		}
		if r.Role == Administrator && len(a.Roles) > 1 {
			return fmt.Errorf("%w: an administrator has no other role", ErrInvalid)
		}
		seen[r] = true
	}
	return nil
}

// Save creates or changes an account, for the administrator called by. An empty
// password keeps the old one. A disabled account needs enable.
func (s *Service) Save(ctx context.Context, by string, a Account, password string, enable bool) error {
	return s.save(ctx, by, a, password, enable, false)
}

// First creates the hospital's first administrator, from the gateway itself.
func (s *Service) First(ctx context.Context, id, name, password string) error {
	a := Account{ID: id, Name: name, Roles: []RoleIn{{Administrator, config.Gateway}}}
	return s.save(ctx, "setup", a, password, false, true)
}

func (s *Service) save(ctx context.Context, by string, a Account, password string, enable, first bool) error {
	if !s.gateway {
		return ErrNotGateway
	}
	a.Name = strings.TrimSpace(a.Name)
	if err := a.validate(); err != nil {
		return err
	}
	hash := ""
	if password != "" {
		if err := checkPassword(password); err != nil {
			return err
		}
		var err error
		if hash, err = hashPassword(ctx, password); err != nil { // slow: before the transaction
			return err
		}
	}
	return s.change(ctx, by, a.ID, eventSaved, func(tx *sql.Tx, old Account, oldHash string, exists bool) (any, []RoleIn, error) {
		if first {
			if n, err := admins(ctx, tx); err != nil || n > 0 {
				return nil, nil, errors.Join(err, ErrHasAdmin)
			}
			if exists {
				return nil, nil, fmt.Errorf("%w: %s already exists", ErrInvalid, a.ID)
			}
		}
		if exists && old.Disabled && !enable {
			return nil, nil, ErrDisabled
		}
		if hash == "" {
			hash = oldHash
		}
		if hash == "" {
			return nil, nil, fmt.Errorf("%w: a new account needs a password", ErrInvalid)
		}
		return saved{a.ID, a.Name, hash, a.Roles}, a.Roles, nil
	})
}

// Disable stops an account on every node that receives the change.
func (s *Service) Disable(ctx context.Context, by, id string) error {
	if !s.gateway {
		return ErrNotGateway
	}
	return s.change(ctx, by, id, eventDisabled, func(_ *sql.Tx, _ Account, _ string, exists bool) (any, []RoleIn, error) {
		if !exists {
			return nil, nil, ErrNotFound
		}
		return struct{}{}, nil, nil
	})
}

// change saves an account's change and the event that announces it together.
func (s *Service) change(ctx context.Context, by, id, typ string, what func(tx *sql.Tx, old Account, hash string, exists bool) (any, []RoleIn, error)) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	old, hash, err := load(ctx, tx, id)
	exists := err == nil
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	content, newRoles, err := what(tx, old, hash, exists)
	if err != nil {
		return err
	}
	data, err := json.Marshal(content)
	if err != nil {
		return err
	}
	// Also where the person worked before, or they could still sign in there.
	var to []string
	for _, r := range append(slices.Clone(old.Roles), newRoles...) {
		to = append(to, r.Department)
	}
	if _, err := s.log.Append(ctx, tx, feed.Draft{Type: typ, By: by, To: to, Subject: id, Data: data}); err != nil {
		return err
	}
	if err := apply(ctx, tx, typ, id, data); err != nil {
		return err
	}
	if n, err := admins(ctx, tx); err != nil || n == 0 {
		return errors.Join(err, ErrLastAdmin)
	}
	// Recorded first: a change nobody can see does not happen.
	if _, err := s.audit.Append(ctx, audit.Record{Who: by, Role: Administrator, Action: typ, Decision: audit.Allowed, Reason: "account " + id}); err != nil {
		return err
	}
	return tx.Commit()
}

// Apply runs in the transaction that saves an event from another node. Only the
// gateway speaks about staff: anything else is ignored, or a stolen pharmacy
// machine could make itself an administrator.
func (s *Service) Apply(ctx context.Context, tx *sql.Tx, e feed.Event) error {
	if !strings.HasPrefix(e.Type, "staff.") {
		return nil
	}
	_, node, _, err := feed.ParseSource(e.Source)
	if err != nil || node != config.Gateway || s.gateway {
		s.logger.Warn("ignored a staff event that is not from the gateway", "source", e.Source, "seq", e.Seq)
		return nil
	}
	if err := apply(ctx, tx, e.Type, e.Subject, e.Data); err != nil {
		if !errors.Is(err, ErrInvalid) {
			return err // the database: try again later
		}
		// Never accepted, however often it is read. It must not stop the feed.
		s.logger.Warn("ignored a bad staff event", "source", e.Source, "seq", e.Seq, "err", err)
	}
	return nil
}

func apply(ctx context.Context, tx *sql.Tx, typ, id string, data []byte) error {
	switch typ {
	case eventDisabled:
		_, err := tx.ExecContext(ctx, `UPDATE staff SET disabled = 1 WHERE id = ?`, id)
		return err
	case eventSaved:
	default:
		return fmt.Errorf("%w: unknown event %q", ErrInvalid, typ)
	}
	var v saved
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if _, err := dec.Token(); err != io.EOF || v.ID != id {
		return fmt.Errorf("%w: the event is not about %q", ErrInvalid, id)
	}
	if _, _, ok := parseHash(v.Hash); !ok {
		return fmt.Errorf("%w: not a password hash", ErrInvalid)
	}
	if err := (Account{ID: v.ID, Name: v.Name, Roles: v.Roles}).validate(); err != nil {
		return err
	}
	in, err := json.Marshal(v.Roles)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO staff (id, name, hash, roles, disabled) VALUES (?, ?, ?, ?, 0)
		 ON CONFLICT (id) DO UPDATE SET name = excluded.name, hash = excluded.hash, roles = excluded.roles, disabled = 0`,
		v.ID, v.Name, v.Hash, string(in))
	return err
}

type querier interface {
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
}

func load(ctx context.Context, q querier, id string) (a Account, hash string, err error) {
	var in string
	err = q.QueryRowContext(ctx, `SELECT id, name, hash, roles, disabled FROM staff WHERE id = ?`, id).
		Scan(&a.ID, &a.Name, &hash, &in, &a.Disabled)
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, "", ErrNotFound
	}
	if err == nil {
		err = json.Unmarshal([]byte(in), &a.Roles)
	}
	if err != nil {
		return Account{}, "", err
	}
	return a, hash, nil
}

func list(ctx context.Context, q querier) ([]Account, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, name, roles, disabled FROM staff ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Account{}
	for rows.Next() {
		var a Account
		var in string
		if err := rows.Scan(&a.ID, &a.Name, &in, &a.Disabled); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(in), &a.Roles); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// admins counts the enabled administrators.
func admins(ctx context.Context, q querier) (int, error) {
	all, err := list(ctx, q)
	n := 0
	for _, a := range all {
		if !a.Disabled && can(a.Roles, ManageStaff) {
			n++
		}
	}
	return n, err
}
