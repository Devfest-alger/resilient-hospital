package staff

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
)

const (
	maxWrong = 5
	waitFor  = 5 * time.Minute
	idleFor  = 10 * time.Minute
	// shift ends a session whatever happens.
	shift = 12 * time.Hour
)

var (
	// ErrSignIn never says which part was wrong.
	ErrSignIn    = errors.New("staff: wrong number or password")
	ErrWait      = errors.New("staff: too many wrong passwords, wait 5 minutes")
	ErrSignedOut = errors.New("staff: not signed in")
	ErrLocked    = errors.New("staff: the session is locked")
)

// session lives in memory only: a restart signs everyone out.
type session struct {
	id      string
	hash    string // changes with the password, which ends the session
	started time.Time
	active  time.Time
	locked  bool
}

// Person is who is signed in, with their roles on this node.
type Person struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Roles []RoleIn `json:"roles"`
}

// Can reports whether the person may do something here.
func (p Person) Can(a Action) bool { return can(p.Roles, a) }

// WorksIn reports whether the person holds a role in that department.
func (p Person) WorksIn(department string) bool {
	return slices.ContainsFunc(p.Roles, func(r RoleIn) bool { return r.Department == department })
}

// CanIn reports whether a role the person holds in that department allows it.
func (p Person) CanIn(a Action, department string) bool {
	return can(slices.DeleteFunc(slices.Clone(p.Roles), func(r RoleIn) bool { return r.Department != department }), a)
}

func (p Person) roleNames() string {
	var names []string
	for _, r := range p.Roles {
		names = append(names, r.Role)
	}
	return strings.Join(names, ", ")
}

// person keeps the roles that count on this node.
func (s *Service) person(a Account) Person {
	p := Person{ID: a.ID, Name: a.Name}
	for _, r := range a.Roles {
		if r.valid() && slices.Contains(s.here, r.Department) {
			p.Roles = append(p.Roles, r)
		}
	}
	return p
}

// SignIn checks a password on this node alone, and starts a session.
func (s *Service) SignIn(ctx context.Context, id, password string) (token string, p Person, err error) {
	id = strings.ToLower(strings.TrimSpace(id))
	p, hash, err := s.check(ctx, id, password)
	who, role := id, p.roleNames()
	if !staffID.MatchString(id) {
		who = "unknown" // people type their password in the wrong box
	}
	record := audit.Record{Who: who, Role: role, Action: "sign_in", Decision: audit.Allowed}
	if err != nil {
		record.Decision, record.Reason, record.Role = audit.Denied, err.Error(), "none"
	}
	if _, aerr := s.audit.Append(ctx, record); aerr != nil {
		s.logger.Error("cannot record a sign-in, so refused", "err", aerr)
		return "", Person{}, errors.Join(err, aerr)
	}
	if err != nil {
		return "", Person{}, err
	}
	token = rand.Text()
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for t, old := range s.sessions {
		if now.Sub(old.started) >= shift {
			delete(s.sessions, t)
		}
	}
	s.sessions[token] = &session{id: id, hash: hash, started: now, active: now}
	return token, p, nil
}

func (s *Service) check(ctx context.Context, id, password string) (Person, string, error) {
	if !staffID.MatchString(id) || len(password) > maxPassword {
		return Person{}, "", ErrSignIn
	}
	if err := s.attempt(ctx, id); err != nil {
		return Person{}, "", err
	}
	a, hash, err := load(ctx, s.db, id)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Person{}, "", err
	}
	ok, err := verifyPassword(ctx, password, hash)
	if err != nil {
		return Person{}, "", err
	}
	p := s.person(a)
	if !ok || a.Disabled || len(p.Roles) == 0 {
		return Person{}, "", ErrSignIn
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sign_in_tries WHERE id = ?`, id); err != nil {
		return Person{}, "", err
	}
	return p, hash, nil
}

// attempt counts a try before the password is checked, so that many tries at
// the same moment cannot pass together. A right password clears the count.
// Accounts that do not exist count too, or waiting would reveal which do.
func (s *Service) attempt(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := s.now()
	// Old counts go, so invented numbers do not pile up.
	if _, err := tx.ExecContext(ctx, `DELETE FROM sign_in_tries WHERE last < ?`, now.Add(-time.Hour).Unix()); err != nil {
		return err
	}
	var tries int
	var last int64
	err = tx.QueryRowContext(ctx, `SELECT tries, last FROM sign_in_tries WHERE id = ?`, id).Scan(&tries, &last)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if tries >= maxWrong {
		if now.Before(time.Unix(last, 0).Add(waitFor)) {
			return ErrWait
		}
		tries = 0
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO sign_in_tries (id, tries, last) VALUES (?, ?, ?)
		 ON CONFLICT (id) DO UPDATE SET tries = excluded.tries, last = excluded.last`, id, tries+1, now.Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// who returns the person of a session. The account is read again each time, so
// a disabled account or a lost role counts at once. Only active keeps the
// session from locking: a screen that refreshes by itself does not.
func (s *Service) who(ctx context.Context, token string, active bool) (Person, error) {
	s.mu.Lock()
	se, ok := s.sessions[token]
	var id, hash string
	if ok {
		now := s.now()
		if now.Sub(se.started) >= shift {
			delete(s.sessions, token)
			ok = false
		} else if now.Sub(se.active) >= idleFor {
			se.locked = true
		}
		id, hash = se.id, se.hash
		if se.locked {
			s.mu.Unlock()
			return Person{}, ErrLocked
		}
		if ok && active {
			se.active = now
		}
	}
	s.mu.Unlock()
	if !ok {
		return Person{}, ErrSignedOut
	}
	a, current, err := load(ctx, s.db, id)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Person{}, err
	}
	p := s.person(a)
	if err != nil || a.Disabled || current != hash || len(p.Roles) == 0 {
		s.signOut(token)
		return Person{}, ErrSignedOut
	}
	return p, nil
}

func (s *Service) signOut(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, token)
}

func (s *Service) lock(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if se, ok := s.sessions[token]; ok {
		se.locked = true
	}
}
