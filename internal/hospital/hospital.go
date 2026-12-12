// Package hospital is the work of one hospital: patients now, then requests
// and stays. Every change is an event in the node's feed, saved in the same
// transaction as the change, and applied the same way on every node that
// receives it. Each kind of event is accepted only from the department the
// shared contracts name as its writer.
package hospital

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

var (
	ErrInvalid  = errors.New("invalid")
	ErrNotFound = errors.New("not found")
	// ErrNotHere: this node does not run the department, or the person has
	// no role in it.
	ErrNotHere = errors.New("not here")
)

// Auditor records refusals. audit.Log is one.
type Auditor interface {
	Append(ctx context.Context, r audit.Record) (audit.Line, error)
}

// Service is the hospital work of one node.
type Service struct {
	db     *sql.DB
	log    *feed.Log
	staff  *staff.Service
	audit  Auditor
	here   []string // the departments this node runs
	logger *slog.Logger
	now    func() time.Time

	// Heard, if set, says when each sibling was last heard, for the bed
	// overview.
	Heard func() []feed.SiblingState
}

// New makes the service of the node described by cfg.
func New(cfg *config.Config, db *sql.DB, log *feed.Log, st *staff.Service, a Auditor, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Service{db: db, log: log, staff: st, audit: a, here: slices.Clone(cfg.Departments), logger: logger, now: time.Now}
}

// Apply runs in the transaction that saves an event from another node.
func (s *Service) Apply(ctx context.Context, tx *sql.Tx, e feed.Event) error {
	if !slices.ContainsFunc([]string{"patient.", "request.", "stay.", "bed.", "care.", "stock.", "lab.", "imaging.", "room."}, func(p string) bool { return strings.HasPrefix(e.Type, p) }) {
		return nil
	}
	// A department node runs the one department it is named after. A gateway
	// of a hospital split into nodes runs none, so it writes nothing here.
	_, node, _, err := feed.ParseSource(e.Source)
	if err == nil {
		err = s.apply(ctx, tx, []string{node}, e)
	}
	if err != nil && !errors.Is(err, ErrInvalid) {
		return err // the database: try again later
	}
	if err != nil {
		// Never accepted, however often it is read. It must not stop the feed.
		s.logger.Warn("ignored an event", "source", e.Source, "seq", e.Seq, "type", e.Type, "err", err)
	}
	return nil
}

// write saves one event and applies it here, in one transaction: exactly what
// another node will do when it receives it.
// apply makes the change an event describes. from are the departments of the
// node that wrote it.
func (s *Service) apply(ctx context.Context, tx *sql.Tx, from []string, e feed.Event) error {
	switch {
	case strings.HasPrefix(e.Type, "request."):
		return s.applyRequest(ctx, tx, from, e)
	case strings.HasPrefix(e.Type, "stay."):
		return s.applyStay(ctx, tx, from, e)
	case strings.HasPrefix(e.Type, "bed."):
		return applyBed(ctx, tx, from, e)
	case strings.HasPrefix(e.Type, "care."):
		return applyCare(ctx, tx, from, e)
	case strings.HasPrefix(e.Type, "stock."):
		return applyStock(ctx, tx, from, e)
	case strings.HasPrefix(e.Type, "lab."):
		return applyLab(ctx, tx, from, e)
	case strings.HasPrefix(e.Type, "imaging."):
		return applyImaging(ctx, tx, from, e)
	case strings.HasPrefix(e.Type, "room."):
		return applyRoom(ctx, tx, from, e)
	}
	return applyPatient(ctx, tx, from, e)
}

// write saves one event for every department and applies it here.
func (s *Service) write(ctx context.Context, by, typ, subject string, data any, check func(tx *sql.Tx) error) (feed.Event, error) {
	return s.writeTo(ctx, config.Departments, by, typ, subject, data, check)
}

// writeTo saves one event for some departments and applies it here, in one
// transaction: exactly what another node does when it receives it.
func (s *Service) writeTo(ctx context.Context, to []string, by, typ, subject string, data any, check func(tx *sql.Tx) error) (feed.Event, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return feed.Event{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return feed.Event{}, err
	}
	defer tx.Rollback()
	if check != nil {
		if err := check(tx); err != nil {
			return feed.Event{}, err
		}
	}
	e, err := s.log.Append(ctx, tx, feed.Draft{Type: typ, By: by, To: to, Subject: subject, Data: raw})
	if err != nil {
		return feed.Event{}, err
	}
	if err := s.apply(ctx, tx, s.here, e); err != nil {
		return feed.Event{}, err
	}
	return e, tx.Commit()
}

// --- HTTP, in the shape of the shared contracts ---

type failure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type reply struct {
	Data  any      `json:"data"`
	Error *failure `json:"error"`
}

func send(w http.ResponseWriter, status int, v reply) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func answer(w http.ResponseWriter, data any) { send(w, http.StatusOK, reply{Data: data}) }

func refuse(w http.ResponseWriter, status int, code, message string) {
	send(w, status, reply{Error: &failure{code, message}})
}

func (s *Service) fail(w http.ResponseWriter, err error) {
	var exists *ExistsError
	var open *OpenRequestsError
	switch {
	case errors.As(err, &open):
		send(w, http.StatusConflict, reply{Data: open.Requests, Error: &failure{"decide", err.Error()}})
	case errors.As(err, &exists):
		send(w, http.StatusConflict, reply{Data: exists.Patient, Error: &failure{"exists", err.Error()}})
	case errors.Is(err, ErrNotFound):
		refuse(w, http.StatusNotFound, "not_found", "Not found.")
	case errors.Is(err, ErrNotHere):
		refuse(w, http.StatusForbidden, "no_access", "Your role does not allow this here.")
	case errors.Is(err, ErrInvalid):
		refuse(w, http.StatusBadRequest, "invalid", err.Error())
	case errors.Is(err, errNotRecorded):
		refuse(w, http.StatusServiceUnavailable, "not_recorded", "This read could not be written to the audit, so nothing is shown.")
	default:
		s.logger.Error("hospital", "err", err)
		refuse(w, http.StatusInternalServerError, "error", "Something went wrong.")
	}
}

// ReasonHeader carries the reason a person gives for reading a patient's
// data. Without it, the reason is their care role (law 25-11, art. 41 bis 3).
const ReasonHeader = "X-Access-Reason"

// errNotRecorded: the read could not be written to the audit, so it is
// refused (deny by default).
var errNotRecorded = errors.New("the read could not be recorded")

// TypedReason is the reason a person typed, in ReasonHeader, or "". At most
// 200 characters (not bytes: Arabic counts as French). Control and format
// characters, line and paragraph separators are refused: a typed reason
// cannot break an audit line, nor reorder the text on screen with
// bidirectional overrides. A reason must not hold patient data: the
// administrator reads it.
//
// The header is percent-encoded UTF-8, as encodeURIComponent makes it:
// browsers allow only Latin-1 in a header, so an Arabic reason cannot be sent
// as it is. Plain ASCII without "%" needs no encoding.
func TypedReason(r *http.Request) (string, error) {
	typed, err := url.PathUnescape(r.Header.Get(ReasonHeader))
	if err != nil {
		return "", fmt.Errorf("%w: %s: percent-encoded UTF-8 (encodeURIComponent)", ErrInvalid, ReasonHeader)
	}
	typed = strings.TrimSpace(typed)
	if utf8.RuneCountInString(typed) > 200 || !utf8.ValidString(typed) || strings.ContainsFunc(typed, func(c rune) bool {
		return unicode.In(c, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp)
	}) {
		return "", fmt.Errorf("%w: %s: at most 200 characters, one line, no formatting characters", ErrInvalid, ReasonHeader)
	}
	return typed, nil
}

// Reason is why a person reads a patient's data: what they typed (see
// TypedReason), or else their care role.
func Reason(r *http.Request, p staff.Person) (string, error) {
	typed, err := TypedReason(r)
	if err != nil || typed != "" {
		return typed, err
	}
	var roles []string
	for _, role := range p.Roles {
		roles = append(roles, role.Role+" in "+role.Department)
	}
	return "care: " + strings.Join(roles, ", "), nil
}

// viewed writes one audit line for a read of a patient's data, before the
// data is sent. An error means: send nothing.
func (s *Service) viewed(r *http.Request, patient, what string) error {
	p, _ := staff.Signed(r.Context())
	reason, err := Reason(r, p)
	if err != nil {
		return err
	}
	var roles []string
	for _, role := range p.Roles {
		roles = append(roles, role.Role)
	}
	if _, err := s.audit.Append(r.Context(), audit.Record{Who: p.ID, Role: strings.Join(roles, ", "), Patient: patient,
		Action: "view", Decision: audit.Allowed, Reason: what + " (" + reason + ")"}); err != nil {
		s.logger.Error("cannot record a read", "err", err)
		return errNotRecorded
	}
	return nil
}

// deny refuses, and records the refusal as Require does.
func (s *Service) deny(w http.ResponseWriter, r *http.Request, p staff.Person, a staff.Action) {
	var roles []string
	for _, role := range p.Roles {
		roles = append(roles, role.Role)
	}
	if _, err := s.audit.Append(r.Context(), audit.Record{
		Who: p.ID, Role: strings.Join(roles, ", "), Action: string(a), Decision: audit.Denied, Reason: "the role does not allow it",
	}); err != nil {
		s.logger.Error("cannot record a refusal", "err", err)
	}
	refuse(w, http.StatusForbidden, "no_access", "Your role does not allow this.")
}

// read decodes a small JSON body, refusing unknown fields.
func read(w http.ResponseWriter, r *http.Request, v any) bool {
	t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	dec.DisallowUnknownFields()
	if t != "application/json" || dec.Decode(v) != nil {
		refuse(w, http.StatusBadRequest, "bad_request", "The request is not valid.")
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		refuse(w, http.StatusBadRequest, "bad_request", "The request is not valid.")
		return false
	}
	return true
}
