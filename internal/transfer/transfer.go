// Package transfer moves a patient to another hospital, following the
// official evacuation procedure (issue #45, specs M4-01 to M4-03).
//
//  1. A doctor of the sending hospital asks; the receiving hospital agrees
//     on screen, or the doctor records its agreement by phone (who, when,
//     which number), or, in a life-threatening emergency, records why the
//     transfer goes on without one.
//  2. The director on duty confirms. Only then does the receiving hospital
//     get access to the shared file (M3-09), through an agreed access_grant.
//  3. The receiving team checks the patient's identity and admits her: a
//     stay opens with the information already there.
//
// The steps between hospitals travel as messages of the queue (#8), which
// wait while the other hospital is cut off. The request names no one: it
// holds the reason, the condition, the needs, the urgency, and only a sex
// and an age. Who the patient is reaches the receiver with the access, and
// not before.
package transfer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/oklog/ulid/v2"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
	"github.com/Devfest-alger/resilient-hospital/internal/network/queue"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
	"github.com/Devfest-alger/resilient-hospital/internal/network/shared"
)

// Kinds of message between the two hospitals.
const (
	KindRequest   = "transfer.request"   // sender to receiver
	KindAnswer    = "transfer.answer"    // receiver to sender
	KindConfirmed = "transfer.confirmed" // sender to receiver
	KindArrived   = "transfer.arrived"   // receiver to sender
)

// States of a transfer, the same words on both sides.
const (
	Asked     = "asked"     // waiting for the receiver's agreement
	Agreed    = "agreed"    // on screen, by phone, or an emergency without one
	Refused   = "refused"   // the receiver said no
	Confirmed = "confirmed" // the director on duty confirmed: the receiver may read the file
	Arrived   = "arrived"   // the receiver checked her identity and admitted her
	ToCheck   = "to_check"  // she arrived, but the identity did not match
)

var (
	ErrInvalid  = errors.New("invalid")
	ErrNotFound = errors.New("no such transfer")
	ErrState    = errors.New("not possible at this step")
)

// Files is the shared file, as the transfer uses it.
type Files interface {
	Grant(ctx context.Context, file, author, to string) (shared.Result, error)
	Share(ctx context.Context, file, author, typ, text string, details any, replaces []string) (shared.Result, error)
	Read(ctx context.Context, file string) ([]shared.Entry, error)
}

// Hospital is this hospital's own records.
type Hospital interface {
	Get(ctx context.Context, id string) (hospital.Detail, error)
	Register(ctx context.Context, by string, in hospital.Identity) (hospital.Patient, error)
	Provisional(ctx context.Context, by string, in hospital.Identity) (hospital.Patient, error)
	Admit(ctx context.Context, by string, in hospital.StayIn) (hospital.Stay, error)
}

// Service is this hospital's transfers, both ways.
type Service struct {
	DB       *sql.DB // the node's
	Self     string  // this hospital
	Files    Files
	FileOf   func(ctx context.Context, patient string, open bool) (string, error)
	Hospital Hospital
	Audit    hospital.Auditor
	// Hospitals names the hospitals of the signed list.
	Hospitals func() ([]string, error)
	Now       func() time.Time
	// Paper carries the entries printed on the form (#46). Nil: no codes.
	Printed PaperFiles
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Request is what the sender asks, and all the receiver learns before the
// director confirms.
type Request struct {
	Reason    string `json:"reason"`
	Condition string `json:"condition"`           // the patient's state now
	Needs     string `json:"needs"`               // what she needs on arrival
	Urgency   string `json:"urgency"`             // urgent, very_urgent, life_threatening
	Sex       string `json:"sex,omitempty"`       // F, M or U
	Age       int    `json:"age,omitempty"`       // in years, approximate
	AskedBy   string `json:"asked_by"`            // staff number, never a name
	AskedAt   string `json:"asked_at"`            // RFC 3339
	Specialty string `json:"specialty,omitempty"` // the team asked for, if any
}

// Agreement is how the receiver agreed, or why there was none.
type Agreement struct {
	How    string `json:"how"`              // screen, phone, none
	Who    string `json:"who,omitempty"`    // the person who agreed: name and role, as told
	Number string `json:"number,omitempty"` // phone: the number called
	At     string `json:"at"`               // when, RFC 3339
	Note   string `json:"note,omitempty"`   // screen: the receiver's note; none: why
}

// Step is one line of a transfer's history.
type Step struct {
	What      string     `json:"what"`
	By        string     `json:"by"` // staff number, or the hospital for a message
	At        string     `json:"at"` // RFC 3339
	Agreement *Agreement `json:"agreement,omitempty"`
	Note      string     `json:"note,omitempty"`
}

// Transfer is one transfer, as this hospital sees it.
type Transfer struct {
	ID        string     `json:"id"`
	Direction string     `json:"direction"` // out: we send her; in: we receive her
	Peer      string     `json:"peer"`
	Patient   string     `json:"patient,omitempty"`
	FileID    string     `json:"file_id,omitempty"`
	State     string     `json:"state"`
	Request   Request    `json:"request"`
	Steps     []Step     `json:"steps"`
	UpdatedAt string     `json:"updated_at"`
	Agreement *Agreement `json:"agreement,omitempty"` // the last one recorded
}

var urgencies = []string{"urgent", "very_urgent", "life_threatening"}

var transferID = regexp.MustCompile(`^T[0-9A-HJKMNP-TV-Z]{26}$`)

// text cleans a free text: trimmed, valid, without control characters but
// new lines, and at most max characters.
func text(field, v string, max int, required bool) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" && required {
		return "", fmt.Errorf("%w: %s: required", ErrInvalid, field)
	}
	if !utf8.ValidString(v) || utf8.RuneCountInString(v) > max {
		return "", fmt.Errorf("%w: %s: at most %d characters", ErrInvalid, field, max)
	}
	for _, r := range v {
		if r < 0x20 && r != '\n' {
			return "", fmt.Errorf("%w: %s: no control characters", ErrInvalid, field)
		}
	}
	return v, nil
}

// AskIn is what the doctor fills.
type AskIn struct {
	Patient   string `json:"patient"`
	To        string `json:"to"`
	Reason    string `json:"reason"`
	Condition string `json:"condition"`
	Needs     string `json:"needs"`
	Urgency   string `json:"urgency"`
	Specialty string `json:"specialty"`
}

// Ask starts a transfer of one of our patients to another hospital (M4-01).
// The request waits in the outbox while that hospital is cut off; the doctor
// may then record a phone agreement.
func (s *Service) Ask(ctx context.Context, by string, in AskIn) (Transfer, error) {
	var err error
	r := Request{AskedBy: by, AskedAt: s.now().UTC().Format(time.RFC3339)}
	if r.Reason, err = text("reason", in.Reason, 1000, true); err != nil {
		return Transfer{}, err
	}
	if r.Condition, err = text("condition", in.Condition, 1000, true); err != nil {
		return Transfer{}, err
	}
	if r.Needs, err = text("needs", in.Needs, 1000, false); err != nil {
		return Transfer{}, err
	}
	if r.Specialty, err = text("specialty", in.Specialty, 100, false); err != nil {
		return Transfer{}, err
	}
	if !slices.Contains(urgencies, in.Urgency) {
		return Transfer{}, fmt.Errorf("%w: urgency: one of %s", ErrInvalid, strings.Join(urgencies, ", "))
	}
	r.Urgency = in.Urgency
	if err := s.listed(in.To); err != nil {
		return Transfer{}, err
	}
	p, err := s.Hospital.Get(ctx, in.Patient)
	if err != nil {
		return Transfer{}, err
	}
	r.Sex = p.Sex
	r.Age = age(p.BirthDate, p.BirthYear, s.now())
	// Opened now, so the director's confirmation only has to grant it.
	file, err := s.FileOf(ctx, in.Patient, true)
	if err != nil {
		return Transfer{}, err
	}
	t := Transfer{ID: "T" + ulid.Make().String(), Direction: "out", Peer: in.To, Patient: in.Patient, FileID: file,
		State: Asked, Request: r, Steps: []Step{{What: "asked", By: by, At: r.AskedAt}}}
	body, _ := json.Marshal(wire{ID: t.ID, Request: &r})
	if err := s.save(ctx, &t, func(tx *sql.Tx) error {
		_, err := queue.Enqueue(ctx, tx, s.Self, in.To, KindRequest, body, s.now())
		return err
	}); err != nil {
		return Transfer{}, err
	}
	s.record(ctx, by, in.Patient, "transfer.ask", t.ID+" to "+in.To, in.To)
	return t, nil
}

// age is the patient's age in years, from a birth date or year.
func age(date string, year int, now time.Time) int {
	if d, err := time.Parse(time.DateOnly, date); err == nil {
		a := now.Year() - d.Year()
		if now.YearDay() < d.YearDay() {
			a--
		}
		return max(a, 0)
	}
	if year > 0 {
		return max(now.Year()-year, 0)
	}
	return 0
}

func (s *Service) listed(to string) error {
	if to == s.Self {
		return fmt.Errorf("%w: to: another hospital", ErrInvalid)
	}
	all, err := s.Hospitals()
	if err != nil {
		return err
	}
	if !slices.Contains(all, to) {
		return fmt.Errorf("%w: to: %q is not a hospital of the signed list", ErrInvalid, to)
	}
	return nil
}

// PhoneIn records an agreement given by phone, or, with Emergency, why the
// transfer goes on without one.
type PhoneIn struct {
	Who       string `json:"who"`
	Number    string `json:"number"`
	At        string `json:"at"` // when the call was, RFC 3339; empty: now
	Emergency string `json:"emergency"`
}

var phoneNumber = regexp.MustCompile(`^\+?[0-9][0-9 .-]{3,19}$`)

// Phone records the receiver's agreement given by phone, as the official
// procedure allows "by any means", or a life-threatening emergency without
// agreement, with its reason (M4-01).
func (s *Service) Phone(ctx context.Context, by, id string, in PhoneIn) (Transfer, error) {
	a := Agreement{At: s.now().UTC().Format(time.RFC3339)}
	var err error
	if in.Emergency != "" {
		a.How = "none"
		if a.Note, err = text("emergency", in.Emergency, 500, true); err != nil {
			return Transfer{}, err
		}
	} else {
		a.How = "phone"
		if a.Who, err = text("who", in.Who, 120, true); err != nil {
			return Transfer{}, err
		}
		if !phoneNumber.MatchString(strings.TrimSpace(in.Number)) {
			return Transfer{}, fmt.Errorf("%w: number: a phone number", ErrInvalid)
		}
		a.Number = strings.TrimSpace(in.Number)
		if in.At != "" {
			at, err := time.Parse(time.RFC3339, in.At)
			if err != nil || at.After(s.now().Add(time.Minute)) {
				return Transfer{}, fmt.Errorf("%w: at: a time, not in the future", ErrInvalid)
			}
			a.At = at.UTC().Format(time.RFC3339)
		}
	}
	t, err := s.change(ctx, "out", "", id, func(t *Transfer, tx *sql.Tx) error {
		if t.State != Asked && t.State != Refused {
			return ErrState
		}
		if a.How == "none" && t.Request.Urgency != "life_threatening" {
			return fmt.Errorf("%w: going on without agreement is for a life-threatening emergency", ErrInvalid)
		}
		t.State, t.Agreement = Agreed, &a
		t.Steps = append(t.Steps, Step{What: "agreed_" + a.How, By: by, At: s.now().UTC().Format(time.RFC3339), Agreement: &a})
		return nil
	})
	if err == nil {
		s.record(ctx, by, t.Patient, "transfer.agreement", t.ID+" "+a.How, "")
	}
	return t, err
}

// Answer is the receiver's answer on screen.
func (s *Service) Answer(ctx context.Context, by, id string, agreed bool, note string) (Transfer, error) {
	note, err := text("note", note, 500, !agreed)
	if err != nil {
		return Transfer{}, err
	}
	at := s.now().UTC().Format(time.RFC3339)
	a := Agreement{How: "screen", Who: by, At: at, Note: note}
	t, err := s.change(ctx, "in", "", id, func(t *Transfer, tx *sql.Tx) error {
		if t.State != Asked {
			return ErrState
		}
		t.State, t.Agreement = Refused, &a
		what := "refused"
		if agreed {
			t.State, what = Agreed, "agreed_screen"
		}
		t.Steps = append(t.Steps, Step{What: what, By: by, At: at, Agreement: &a})
		body, _ := json.Marshal(wire{ID: t.ID, Agreed: &agreed, Agreement: &a})
		_, err := queue.Enqueue(ctx, tx, s.Self, t.Peer, KindAnswer, body, s.now())
		return err
	})
	if err == nil {
		s.record(ctx, by, "", "transfer.answer", fmt.Sprintf("%s agreed=%t", t.ID, agreed), t.Peer)
	}
	return t, err
}

// Confirm is the director on duty's confirmation. It gives the receiver
// access to the shared file, and writes the transfer into it (M3-09).
func (s *Service) Confirm(ctx context.Context, by, id string) (Transfer, error) {
	t, err := s.Get(ctx, "out", id)
	if err != nil {
		return Transfer{}, err
	}
	if t.State != Agreed {
		return Transfer{}, ErrState
	}
	// The access first: it waits in the shared file's queue while the
	// others are cut off, and is never shown as agreed before it is.
	g, err := s.Files.Grant(ctx, t.FileID, by, t.Peer)
	if err != nil {
		return Transfer{}, err
	}
	if g.Answer != rules.Accepted && g.Answer != shared.Waiting {
		return Transfer{}, fmt.Errorf("the access for %s was %s: %s", t.Peer, g.Answer, g.Reason)
	}
	how := "on screen"
	if t.Agreement != nil {
		how = map[string]string{"phone": "by phone (" + t.Agreement.Who + ", " + t.Agreement.Number + ")",
			"none": "without agreement: " + t.Agreement.Note, "screen": "on screen"}[t.Agreement.How]
	}
	summary := fmt.Sprintf("Transfer to hospital %s. Reason: %s. Condition: %s. Agreed %s. Confirmed by %s.",
		t.Peer, t.Request.Reason, t.Request.Condition, how, by)
	if _, err := s.Files.Share(ctx, t.FileID, by, "transfer", summary, nil, nil); err != nil {
		return Transfer{}, err
	}
	t, err = s.change(ctx, "out", "", id, func(t *Transfer, tx *sql.Tx) error {
		if t.State != Agreed {
			return ErrState
		}
		t.State = Confirmed
		t.Steps = append(t.Steps, Step{What: "confirmed", By: by, At: s.now().UTC().Format(time.RFC3339), Note: "access " + g.Answer})
		body, _ := json.Marshal(wire{ID: t.ID, FileID: t.FileID})
		_, err := queue.Enqueue(ctx, tx, s.Self, t.Peer, KindConfirmed, body, s.now())
		return err
	})
	if err == nil {
		s.record(ctx, by, t.Patient, "transfer.confirm", t.ID+" to "+t.Peer+", file "+t.FileID, t.Peer)
	}
	return t, err
}

// ArriveIn is the receiving team's check.
type ArriveIn struct {
	// Matches: the person in front of the team is the patient of the file.
	Matches bool `json:"matches"`
	// NIN, if the team read it on her papers.
	NIN string `json:"nin"`
	// Department is the team responsible for the stay.
	Department string `json:"department"`
	// State on arrival, as the reception form records it.
	State string `json:"state"`
}

// Arrive admits the patient (M4-03): with a matching identity, she is
// registered from the shared file and a stay opens; otherwise a provisional
// patient opens and the transfer stays "to check".
func (s *Service) Arrive(ctx context.Context, by, id string, in ArriveIn) (Transfer, error) {
	state, err := text("state", in.State, 500, false)
	if err != nil {
		return Transfer{}, err
	}
	t, err := s.Get(ctx, "in", id)
	if err != nil {
		return Transfer{}, err
	}
	if t.State != Confirmed {
		return Transfer{}, ErrState
	}
	var who *shared.Patient
	if entries, err := s.Files.Read(ctx, t.FileID); err == nil {
		for _, e := range entries {
			if e.Patient != nil {
				who = e.Patient
				break
			}
		}
	}
	matched := in.Matches && who != nil
	var p hospital.Patient
	if matched {
		id := hospital.Identity{NameFR: who.NameFR, NameAR: who.NameAR, Sex: who.Sex, BirthDate: who.BirthDate,
			BirthYear: who.BirthYear, NIN: strings.TrimSpace(in.NIN), As: "admission"}
		if p, err = s.Hospital.Register(ctx, by, id); err != nil {
			var exists *hospital.ExistsError
			if !errors.As(err, &exists) {
				return Transfer{}, err
			}
			p = exists.Patient
		}
	} else {
		sex := t.Request.Sex
		if sex == "" {
			sex = "U"
		}
		ageYears := t.Request.Age
		if p, err = s.Hospital.Provisional(ctx, by, hospital.Identity{Sex: sex, ApproxAge: &ageYears, As: "admission"}); err != nil {
			return Transfer{}, err
		}
	}
	if _, err := s.Hospital.Admit(ctx, by, hospital.StayIn{Patient: p.ID, Department: in.Department, By: "admission",
		Reason: "Transfer from hospital " + t.Peer + ": " + t.Request.Reason}); err != nil {
		return Transfer{}, err
	}
	at := s.now().UTC().Format(time.RFC3339)
	t, err = s.change(ctx, "in", "", id, func(t *Transfer, tx *sql.Tx) error {
		if t.State != Confirmed {
			return ErrState
		}
		t.Patient, t.State = p.ID, Arrived
		if !matched {
			t.State = ToCheck
		}
		t.Steps = append(t.Steps, Step{What: t.State, By: by, At: at, Note: state})
		body, _ := json.Marshal(wire{ID: t.ID, Matched: &matched, At: at, Note: state})
		_, err := queue.Enqueue(ctx, tx, s.Self, t.Peer, KindArrived, body, s.now())
		return err
	})
	if err == nil {
		s.record(ctx, by, p.ID, "transfer.arrive", fmt.Sprintf("%s from %s, identity matched=%t", t.ID, t.Peer, matched), t.Peer)
	}
	return t, err
}

// wire is the body of every transfer message.
type wire struct {
	ID        string     `json:"id"`
	Request   *Request   `json:"request,omitempty"`
	Agreed    *bool      `json:"agreed,omitempty"`
	Agreement *Agreement `json:"agreement,omitempty"`
	FileID    string     `json:"file_id,omitempty"`
	Matched   *bool      `json:"matched,omitempty"`
	At        string     `json:"at,omitempty"`
	Note      string     `json:"note,omitempty"`
}

// Kinds are the queue's handlers for transfer messages. Each runs once, in
// the transaction that stores the message. The sender is the hospital the
// peer port authenticated, never a name inside the message.
func (s *Service) Kinds() map[string]func(context.Context, *sql.Tx, queue.Incoming) error {
	return map[string]func(context.Context, *sql.Tx, queue.Incoming) error{
		KindRequest:   s.onRequest,
		KindAnswer:    s.onAnswer,
		KindConfirmed: s.onConfirmed,
		KindArrived:   s.onArrived,
	}
}

func decode(m queue.Incoming) (wire, error) {
	var w wire
	dec := json.NewDecoder(strings.NewReader(string(m.Body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&w); err != nil || !transferID.MatchString(w.ID) {
		return wire{}, fmt.Errorf("%w: a %s message", ErrInvalid, m.Kind)
	}
	return w, nil
}

func (s *Service) onRequest(ctx context.Context, tx *sql.Tx, m queue.Incoming) error {
	w, err := decode(m)
	if err != nil || w.Request == nil {
		return fmt.Errorf("%w: a transfer request", ErrInvalid)
	}
	r := *w.Request
	for _, f := range []struct {
		name string
		v    *string
		max  int
	}{{"reason", &r.Reason, 1000}, {"condition", &r.Condition, 1000}, {"needs", &r.Needs, 1000},
		{"specialty", &r.Specialty, 100}, {"asked_by", &r.AskedBy, 64}} {
		if *f.v, err = text(f.name, *f.v, f.max, false); err != nil {
			return err
		}
	}
	if !slices.Contains(urgencies, r.Urgency) || !slices.Contains([]string{"", "F", "M", "U"}, r.Sex) || r.Age < 0 || r.Age > 150 {
		return fmt.Errorf("%w: a transfer request", ErrInvalid)
	}
	t := Transfer{ID: w.ID, Direction: "in", Peer: m.From, State: Asked, Request: r,
		Steps: []Step{{What: "asked", By: m.From, At: s.now().UTC().Format(time.RFC3339)}}}
	return s.insert(ctx, tx, &t)
}

// onAnswer: the receiver agreed or refused on screen. A phone agreement
// already recorded stays, and the answer is added to the history.
func (s *Service) onAnswer(ctx context.Context, tx *sql.Tx, m queue.Incoming) error {
	w, err := decode(m)
	if err != nil || w.Agreed == nil || w.Agreement == nil {
		return fmt.Errorf("%w: a transfer answer", ErrInvalid)
	}
	a := *w.Agreement
	a.How = "screen"
	if a.Note, err = text("note", a.Note, 500, false); err != nil {
		return err
	}
	if a.Who, err = text("who", a.Who, 64, false); err != nil {
		return err
	}
	return s.changeTx(ctx, tx, "out", m.From, w.ID, func(t *Transfer) error {
		what := "refused"
		if *w.Agreed {
			what = "agreed_screen"
		}
		t.Steps = append(t.Steps, Step{What: what, By: m.From, At: s.now().UTC().Format(time.RFC3339), Agreement: &a})
		if t.State == Asked || t.State == Refused {
			t.State, t.Agreement = Refused, &a
			if *w.Agreed {
				t.State = Agreed
			}
		}
		return nil
	})
}

func (s *Service) onConfirmed(ctx context.Context, tx *sql.Tx, m queue.Incoming) error {
	w, err := decode(m)
	if err != nil || !strings.HasPrefix(w.FileID, "f-") || len(w.FileID) > 64 {
		return fmt.Errorf("%w: a transfer confirmation", ErrInvalid)
	}
	return s.changeTx(ctx, tx, "in", m.From, w.ID, func(t *Transfer) error {
		t.Steps = append(t.Steps, Step{What: "confirmed", By: m.From, At: s.now().UTC().Format(time.RFC3339)})
		if t.State == Agreed || t.State == Asked {
			t.State, t.FileID = Confirmed, w.FileID
		}
		return nil
	})
}

func (s *Service) onArrived(ctx context.Context, tx *sql.Tx, m queue.Incoming) error {
	w, err := decode(m)
	if err != nil || w.Matched == nil {
		return fmt.Errorf("%w: a transfer arrival", ErrInvalid)
	}
	note, err := text("note", w.Note, 500, false)
	if err != nil {
		return err
	}
	at := s.now().UTC().Format(time.RFC3339)
	if parsed, err := time.Parse(time.RFC3339, w.At); err == nil {
		at = parsed.UTC().Format(time.RFC3339)
	}
	return s.changeTx(ctx, tx, "out", m.From, w.ID, func(t *Transfer) error {
		state := Arrived
		if !*w.Matched {
			state = ToCheck
		}
		t.Steps = append(t.Steps, Step{What: state, By: m.From, At: at, Note: note})
		if t.State == Confirmed {
			t.State = state
		}
		return nil
	})
}

// --- storage -------------------------------------------------------------

// save writes a new transfer and, in the same transaction, its message.
func (s *Service) save(ctx context.Context, t *Transfer, also func(tx *sql.Tx) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.insert(ctx, tx, t); err != nil {
		return err
	}
	if err := also(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) insert(ctx context.Context, tx *sql.Tx, t *Transfer) error {
	t.UpdatedAt = s.now().UTC().Format(time.RFC3339)
	req, _ := json.Marshal(t.Request)
	steps, _ := json.Marshal(t.Steps)
	_, err := tx.ExecContext(ctx, `INSERT INTO transfers (direction, peer, id, patient, file_id, state, request, steps, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		t.Direction, t.Peer, t.ID, nullable(t.Patient), nullable(t.FileID), t.State, string(req), string(steps), t.UpdatedAt)
	return err
}

func nullable(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// change applies one step to a transfer, in its own transaction. peer may
// be empty: our own action, on the transfer with this ID.
func (s *Service) change(ctx context.Context, direction, peer, id string, step func(*Transfer, *sql.Tx) error) (Transfer, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Transfer{}, err
	}
	defer tx.Rollback()
	var out Transfer
	if err := s.changeTx(ctx, tx, direction, peer, id, func(t *Transfer) error {
		if err := step(t, tx); err != nil {
			return err
		}
		out = *t
		return nil
	}); err != nil {
		return Transfer{}, err
	}
	return out, tx.Commit()
}

// changeTx loads, changes and saves a transfer inside tx. A message about
// a transfer this hospital does not have, or has with another hospital,
// changes nothing.
func (s *Service) changeTx(ctx context.Context, tx *sql.Tx, direction, peer, id string, step func(*Transfer) error) error {
	t, err := load(ctx, tx, direction, peer, id)
	if errors.Is(err, ErrNotFound) && peer != "" {
		return nil
	}
	if err != nil {
		return err
	}
	if err := step(&t); err != nil {
		return err
	}
	t.UpdatedAt = s.now().UTC().Format(time.RFC3339)
	steps, _ := json.Marshal(t.Steps)
	_, err = tx.ExecContext(ctx, `UPDATE transfers SET patient = ?, file_id = ?, state = ?, steps = ?, updated_at = ?
		WHERE direction = ? AND peer = ? AND id = ?`,
		nullable(t.Patient), nullable(t.FileID), t.State, string(steps), t.UpdatedAt, t.Direction, t.Peer, t.ID)
	return err
}

type querier interface {
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
}

func load(ctx context.Context, q querier, direction, peer, id string) (Transfer, error) {
	where, args := `direction = ? AND id = ?`, []any{direction, id}
	if peer != "" {
		where, args = where+` AND peer = ?`, append(args, peer)
	}
	list, err := scan(ctx, q, where, args...)
	if err != nil {
		return Transfer{}, err
	}
	if len(list) != 1 {
		return Transfer{}, ErrNotFound
	}
	return list[0], nil
}

func scan(ctx context.Context, q querier, where string, args ...any) ([]Transfer, error) {
	rows, err := q.QueryContext(ctx, `SELECT direction, peer, id, COALESCE(patient, ''), COALESCE(file_id, ''), state, request, steps, updated_at
		FROM transfers WHERE `+where+` ORDER BY updated_at DESC, id DESC LIMIT 200`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Transfer{}
	for rows.Next() {
		var t Transfer
		var req, steps string
		if err := rows.Scan(&t.Direction, &t.Peer, &t.ID, &t.Patient, &t.FileID, &t.State, &req, &steps, &t.UpdatedAt); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(req), &t.Request) != nil || json.Unmarshal([]byte(steps), &t.Steps) != nil {
			return nil, errors.New("transfer: a stored transfer cannot be read")
		}
		for _, st := range t.Steps {
			if st.Agreement != nil {
				t.Agreement = st.Agreement
			}
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Get gives one transfer of this hospital.
func (s *Service) Get(ctx context.Context, direction, id string) (Transfer, error) {
	return load(ctx, s.DB, direction, "", id)
}

// List gives the register of transfers sent and received, newest first.
func (s *Service) List(ctx context.Context, patient string) ([]Transfer, error) {
	if patient != "" {
		return scan(ctx, s.DB, `patient = ?`, patient)
	}
	return scan(ctx, s.DB, `1`)
}

func (s *Service) record(ctx context.Context, by, patient, action, what, to string) {
	if s.Audit == nil {
		return
	}
	r := audit.Record{Who: by, Patient: patient, Action: action, Decision: audit.Allowed, Reason: what}
	if to != "" {
		r.Recipients = []string{to}
	}
	s.Audit.Append(ctx, r)
}
