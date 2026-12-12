package hospital

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/oklog/ulid/v2"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

// Request states, from the shared contracts.
const (
	Requested  = "requested"
	Accepted   = "accepted"
	InProgress = "in_progress"
	DoneState  = "done"
	Declined   = "declined"
	Cancelled  = "cancelled"
)

// What the department doing the work may do.
type Action string

const (
	Accept  Action = "accept"
	Decline Action = "decline"
	Step    Action = "step"
	Done    Action = "done"
)

// Boxes of the work lists.
const (
	In  = "in"  // work for a department
	Out = "out" // what a department sent
)

// Request event types. The requester writes created and cancel_asked; the
// department doing the work writes the rest.
const (
	reqCreated     = "request.created"
	reqCancelAsked = "request.cancel_asked"
	reqAccepted    = "request.accepted"
	reqDeclined    = "request.declined"
	reqStep        = "request.step"
	reqDone        = "request.done"
	reqCancelled   = "request.cancelled"
)

var byRequester = map[string]bool{reqCreated: true, reqCancelAsked: true}
var byWorker = map[string]bool{reqAccepted: true, reqDeclined: true, reqStep: true, reqDone: true, reqCancelled: true}

// kinds says where each kind of request goes, and its steps in order. A
// handover goes to the team named in it.
var kinds = map[string]struct {
	to    string
	steps []string
}{
	"lab":      {"laboratory", []string{"collected", "received", "entered", "released"}},
	"medicine": {"pharmacy", []string{"prepared", "dispensed"}},
	"imaging":  {"radiology", []string{"scheduled", "arrived", "performed", "released"}},
	"surgery":  {"surgery", []string{"scheduled", "ready", "started", "finished"}},
	"handover": {"", nil},
}

// callAfter is how long an urgent request may wait to be received before
// the screen says to phone (M1-12).
const callAfter = time.Minute

const (
	maxReason  = 1000
	maxListed  = 200
	callThemAt = "Not received. Call them."
)

// RequestIn is what a requester sends.
type RequestIn struct {
	Patient  string `json:"patient"`
	Kind     string `json:"kind"`
	From     string `json:"from,omitempty"` // needed only when the person works in several departments here
	To       string `json:"to,omitempty"`   // only for a handover
	Priority string `json:"priority"`       // urgent or normal
	Reason   string `json:"reason"`
	// Medicine requests may name the medicine and how much (both or neither).
	Medicine string `json:"medicine,omitempty"`
	Quantity int    `json:"quantity,omitempty"`
	// A handover from surgery tells the next team what to watch.
	Handover *HandoverNote `json:"handover,omitempty"`
}

// Request is one request as this node knows it.
type Request struct {
	ID            string `json:"id"`
	Patient       string `json:"patient"`
	PatientName   string `json:"patient_name"`
	Confirmed     bool   `json:"identity_confirmed"`
	Kind          string `json:"kind"`
	From          string `json:"from"`
	To            string `json:"to"`
	Priority      string `json:"priority"`
	Reason        string `json:"reason"`
	CreatedAt     string `json:"created_at"`
	CreatedBy     string `json:"created_by"`
	State         string `json:"state"`
	Step          string `json:"step"`
	CancelAsked   bool   `json:"cancel_asked"`
	WorkerBy      string `json:"worker_by"`
	WorkerAt      string `json:"worker_at"`
	DeclineReason string `json:"decline_reason"`
	// Received: the department doing the work has stored it.
	Received bool `json:"received"`
	// CallThem: urgent, and still not received after one minute.
	CallThem bool   `json:"call_them"`
	Message  string `json:"message,omitempty"`

	// Laboratory: the specimen, and the result once released (never before).
	Specimen *Specimen  `json:"specimen,omitempty"`
	Result   *LabResult `json:"result,omitempty"`

	// Pharmacy: what was asked, how much was given ("3 of 4"), and the
	// patient's allergies as this node knows them.
	Medicine  string     `json:"medicine,omitempty"`
	Quantity  int        `json:"quantity,omitempty"`
	Dispensed *int       `json:"dispensed,omitempty"`
	Allergies *Allergies `json:"allergies,omitempty"`

	// Imaging and surgery: the room and time. Imaging: the report once
	// released (never before).
	Slot   *Slot          `json:"slot,omitempty"`
	Report *ImagingReport `json:"report,omitempty"`

	// Surgery: the readiness list, and why it started with an item missing.
	Readiness   *Readiness    `json:"readiness,omitempty"`
	StartReason string        `json:"start_reason,omitempty"`
	Handover    *HandoverNote `json:"handover,omitempty"`

	source string // feed and number of the created event
	seq    int64
}

// requestData is the data of every request event.
type requestData struct {
	Department string `json:"department"` // who writes it
	// created only:
	Patient  string        `json:"patient,omitempty"`
	Kind     string        `json:"kind,omitempty"`
	To       string        `json:"to,omitempty"`
	Priority string        `json:"priority,omitempty"`
	Reason   string        `json:"reason,omitempty"`
	Medicine string        `json:"medicine,omitempty"`
	Quantity int           `json:"quantity,omitempty"`
	Handover *HandoverNote `json:"handover,omitempty"`
	// step only:
	Step string `json:"step,omitempty"`
	// lab steps: the specimen with collected, the verified values with
	// released. Nothing else carries them.
	Specimen *Specimen  `json:"specimen,omitempty"`
	Result   *LabResult `json:"result,omitempty"`
	// medicine: how much was given, with the dispensed step.
	Dispensed int `json:"dispensed,omitempty"`
	// imaging and surgery: the room and time, with scheduled.
	Slot *Slot `json:"slot,omitempty"`
	// imaging: the report, with released.
	Report *ImagingReport `json:"report,omitempty"`
	// surgery: the readiness list, with ready.
	Readiness *Readiness `json:"readiness,omitempty"`
}

func cleanText(s string, max int) (string, bool) {
	s = strings.TrimSpace(s)
	ok := len(s) <= max && !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' })
	return s, ok
}

func (in RequestIn) check() (RequestIn, error) {
	k, ok := kinds[in.Kind]
	if !ok {
		return in, invalid("kind is lab, medicine, imaging, surgery or handover")
	}
	if in.Kind == "handover" {
		if in.To == "" || in.To == in.From || !slices.Contains(config.Departments, in.To) {
			return in, invalid("a handover names another department")
		}
	} else {
		if in.To != "" && in.To != k.to {
			return in, invalid("a %s request goes to %s", in.Kind, k.to)
		}
		in.To = k.to
	}
	switch {
	case in.Medicine == "" && in.Quantity == 0:
	case in.Kind != "medicine":
		return in, invalid("only a medicine request names a medicine")
	case !medicineName.MatchString(in.Medicine) || in.Quantity < 1 || in.Quantity > maxQuantity:
		return in, invalid("name the medicine and a quantity of 1 to %d", maxQuantity)
	}
	switch {
	case in.Handover != nil && in.Kind != "handover":
		return in, invalid("only a handover carries a handover note")
	case in.Handover == nil && in.Kind == "handover" && in.From == "surgery":
		return in, invalid("a handover after an operation needs its note")
	case in.Handover != nil:
		h, err := in.Handover.check()
		if err != nil {
			return in, err
		}
		in.Handover = &h
	}
	if in.Priority != "urgent" && in.Priority != "normal" {
		return in, invalid("priority is urgent or normal")
	}
	var good bool
	if in.Reason, good = cleanText(in.Reason, maxReason); !good || in.Reason == "" {
		return in, invalid("give a reason, at most 1000 letters")
	}
	return in, nil
}

// Send records a request from one of this node's departments. It is saved
// here at once, whatever the state of the other department.
func (s *Service) Send(ctx context.Context, by string, in RequestIn) (Request, error) {
	if !slices.Contains(s.here, in.From) {
		return Request{}, ErrNotHere
	}
	in, err := in.check()
	if err != nil {
		return Request{}, err
	}
	id := "R" + ulid.Make().String()
	d := requestData{Department: in.From, Patient: in.Patient, Kind: in.Kind, To: in.To, Priority: in.Priority, Reason: in.Reason,
		Medicine: in.Medicine, Quantity: in.Quantity, Handover: in.Handover}
	if _, err := s.writeTo(ctx, recipientsOf(in.Kind, in.From, in.To), by, reqCreated, id, d, func(tx *sql.Tx) error {
		_, err := s.patient(ctx, tx, in.Patient)
		return err
	}); err != nil {
		return Request{}, err
	}
	return s.Request(ctx, id)
}

// Act is a step of the department doing the work. step is the step's name,
// reason is needed to decline.
func (s *Service) Act(ctx context.Context, by, id string, a Action, step, reason string) (Request, error) {
	var typ string
	switch a {
	case Accept:
		typ = reqAccepted
	case Decline:
		typ = reqDeclined
	case Step:
		typ = reqStep
	case Done:
		typ = reqDone
	default:
		return Request{}, invalid("unknown action")
	}
	reason, ok := cleanText(reason, maxReason)
	if !ok {
		return Request{}, invalid("the reason is at most 1000 letters")
	}
	if a == Decline && reason == "" {
		return Request{}, invalid("declining needs a reason")
	}
	d := requestData{Step: step, Reason: reason}
	return s.work(ctx, by, id, typ, &d, func(_ *sql.Tx, r Request) error {
		if typ == reqStep && dataStep(r, step) {
			return invalid("the %s step has its own call", step)
		}
		return nil
	})
}

// work writes an event of the department doing the work. prepare may check
// more, fill in d, or write events of its own first, in the same transaction.
func (s *Service) work(ctx context.Context, by, id, typ string, d *requestData, prepare func(tx *sql.Tx, r Request) error) (Request, error) {
	var r Request
	_, err := s.writeLater(ctx, by, id, typ, d, func(tx *sql.Tx) error {
		var err error
		if r, err = loadRequest(ctx, tx, id); err != nil {
			return err
		}
		if !slices.Contains(s.here, r.To) {
			return ErrNotHere
		}
		d.Department = r.To
		if err := prepare(tx, r); err != nil {
			return err
		}
		if _, ok := next(r, typ, *d); !ok {
			return invalid("not possible from %s", r.State)
		}
		return nil
	}, func() []string { return recipientsOf(r.Kind, r.From, r.To) })
	if err != nil {
		return Request{}, err
	}
	return s.Request(ctx, id)
}

// Cancel asks the department doing the work to cancel. If it has not
// started, it is cancelled as soon as that department receives the demand.
func (s *Service) Cancel(ctx context.Context, by, id string) (Request, error) {
	var r Request
	d := requestData{}
	_, err := s.writeLater(ctx, by, id, reqCancelAsked, &d, func(tx *sql.Tx) error {
		var err error
		if r, err = loadRequest(ctx, tx, id); err != nil {
			return err
		}
		if !slices.Contains(s.here, r.From) {
			return ErrNotHere
		}
		d.Department = r.From
		if r.CancelAsked || (r.State != Requested && r.State != Accepted && r.State != InProgress) {
			return invalid("not possible from %s", r.State)
		}
		return nil
	}, func() []string { return recipientsOf(r.Kind, r.From, r.To) })
	if err != nil {
		return Request{}, err
	}
	return s.Request(ctx, id)
}

// writeLater is writeTo for an event whose data and recipients are known
// only once check has read the request.
func (s *Service) writeLater(ctx context.Context, by, id, typ string, d *requestData, check func(tx *sql.Tx) error, to func() []string) (feed.Event, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return feed.Event{}, err
	}
	defer tx.Rollback()
	if err := check(tx); err != nil {
		return feed.Event{}, err
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return feed.Event{}, err
	}
	e, err := s.log.Append(ctx, tx, feed.Draft{Type: typ, By: by, To: to(), Subject: id, Data: raw})
	if err != nil {
		return feed.Event{}, err
	}
	if err := s.apply(ctx, tx, s.here, e); err != nil {
		return feed.Event{}, err
	}
	return e, tx.Commit()
}

// recipientsOf: a request goes to its two departments (and the gateway). A
// handover goes everywhere, because it changes who is responsible for the
// patient, which every department shows.
func recipientsOf(kind, from, to string) []string {
	if kind == "handover" {
		return config.Departments
	}
	return []string{from, to}
}

// next is the state after a worker event, and whether it is allowed.
// Everyone runs the same rules, so everyone reaches the same state.
func next(r Request, typ string, d requestData) (Request, bool) {
	step := d.Step
	if typ != reqStep && d.carried() != "" {
		return r, false
	}
	switch {
	case typ == reqAccepted && r.State == Requested:
		r.State = Accepted
	case typ == reqDeclined && (r.State == Requested || rejectable(r)):
		r.State = Declined
	case typ == reqStep && (r.State == Accepted || r.State == InProgress):
		steps := kinds[r.Kind].steps
		i := slices.Index(steps, step)
		if i < 0 || i <= slices.Index(steps, r.Step) || !stepData(r, step, d) {
			return r, false
		}
		r.State, r.Step = InProgress, step
	case typ == reqDone && (r.State == Accepted || r.State == InProgress):
		r.State = DoneState
	case typ == reqCancelled && (r.State == Requested || r.State == Accepted) && r.CancelAsked:
		r.State = Cancelled
	default:
		return r, false
	}
	return r, true
}

// applyRequest keeps every request event, then works the request out again
// from them. So events may arrive in any order, or twice, and every node
// still reaches the same state.
func (s *Service) applyRequest(ctx context.Context, tx *sql.Tx, from []string, e feed.Event) error {
	if !byRequester[e.Type] && !byWorker[e.Type] {
		return invalid("unknown event %q", e.Type)
	}
	var d requestData
	if err := strict(e.Data, &d); err != nil {
		return invalid("%v", err)
	}
	if !slices.Contains(from, d.Department) {
		return invalid("%v may not write for %s", from, d.Department)
	}
	_, _, life, err := feed.ParseSource(e.Source)
	if err != nil {
		return invalid("%v", err)
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO request_events (id, request, type, department, life, seq, source, at, by, data)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
		e.ID, e.Subject, e.Type, d.Department, life, e.Seq, e.Source, e.At, e.By, string(e.Data))
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err // already known
	}
	r, ok, err := rebuild(ctx, tx, e.Subject)
	if err != nil || !ok {
		return err
	}
	if r.Kind == "handover" {
		// Who is responsible for the patient may have changed.
		if err := rebuildStaysOf(ctx, tx, r.Patient); err != nil {
			return err
		}
	}
	// The demand reached the department doing the work, which has not
	// started: cancel at once.
	if e.Type == reqCancelAsked && slices.Contains(s.here, r.To) && (r.State == Requested || r.State == Accepted) {
		raw, err := json.Marshal(requestData{Department: r.To})
		if err != nil {
			return err
		}
		c, err := s.log.Append(ctx, tx, feed.Draft{Type: reqCancelled, By: "system", To: recipientsOf(r.Kind, r.From, r.To), Subject: r.ID, Data: raw})
		if err != nil {
			return err
		}
		return s.applyRequest(ctx, tx, []string{r.To}, c)
	}
	return nil
}

// rebuild works a request out from its events. Without its created event
// yet, there is nothing to show.
func rebuild(ctx context.Context, tx *sql.Tx, id string) (Request, bool, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT type, department, source, seq, at, by, data FROM request_events WHERE request = ? ORDER BY life, seq, id`, id)
	if err != nil {
		return Request{}, false, err
	}
	type ev struct {
		typ, dept, source, at, by string
		seq                       int64
		d                         requestData
	}
	var all []ev
	for rows.Next() {
		var e ev
		var raw string
		if err := rows.Scan(&e.typ, &e.dept, &e.source, &e.seq, &e.at, &e.by, &raw); err != nil {
			rows.Close()
			return Request{}, false, err
		}
		if strict([]byte(raw), &e.d) == nil {
			all = append(all, e)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Request{}, false, err
	}
	i := slices.IndexFunc(all, func(e ev) bool { return e.typ == reqCreated })
	if i < 0 {
		return Request{}, false, nil
	}
	c := all[i]
	in, err := (RequestIn{Patient: c.d.Patient, Kind: c.d.Kind, From: c.dept, To: c.d.To, Priority: c.d.Priority, Reason: c.d.Reason,
		Medicine: c.d.Medicine, Quantity: c.d.Quantity, Handover: c.d.Handover}).check()
	if err != nil || in.Patient == "" {
		return Request{}, false, nil // a bad request is never shown
	}
	r := Request{ID: id, Patient: in.Patient, Kind: in.Kind, From: in.From, To: in.To, Priority: in.Priority, Reason: in.Reason,
		Medicine: in.Medicine, Quantity: in.Quantity, Handover: in.Handover, CreatedAt: c.at, CreatedBy: c.by, State: Requested, source: c.source, seq: c.seq}
	for _, e := range all {
		switch {
		case e.typ == reqCancelAsked && e.dept == r.From:
			r.CancelAsked = true
		case byWorker[e.typ] && e.dept == r.To:
			// Worker events are in the order the worker wrote them.
			n, ok := next(r, e.typ, e.d)
			if !ok {
				continue
			}
			r = n
			if e.d.Specimen != nil {
				r.Specimen = e.d.Specimen
			}
			if e.d.Result != nil {
				r.Result = e.d.Result
			}
			if e.d.Slot != nil {
				r.Slot = e.d.Slot
			}
			if e.d.Report != nil {
				r.Report = e.d.Report
			}
			if e.d.Readiness != nil {
				r.Readiness = &Readiness{Checked: e.d.Readiness.Checked}
				r.Readiness.Missing = missing(r)
			}
			if e.typ == reqStep && e.d.Step == "started" {
				r.StartReason = e.d.Reason
			}
			if e.d.Dispensed != 0 {
				given := e.d.Dispensed
				r.Dispensed = &given
			}
			if e.by != "system" {
				r.WorkerBy, r.WorkerAt = e.by, e.at
			}
			if e.typ == reqDeclined {
				r.DeclineReason = e.d.Reason
			}
		}
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO requests (id, patient, kind, from_dept, to_dept, priority, reason, created_at, created_by,
			created_source, created_seq, state, step, cancel_asked, worker_by, worker_at, decline_reason, details)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (id) DO UPDATE SET state = excluded.state, step = excluded.step, cancel_asked = excluded.cancel_asked,
			worker_by = excluded.worker_by, worker_at = excluded.worker_at, decline_reason = excluded.decline_reason,
			details = excluded.details`,
		r.ID, r.Patient, r.Kind, r.From, r.To, r.Priority, r.Reason, r.CreatedAt, r.CreatedBy,
		r.source, r.seq, r.State, r.Step, r.CancelAsked, r.WorkerBy, r.WorkerAt, r.DeclineReason, details(r))
	return r, err == nil, err
}

const requestColumns = `r.id, r.patient, COALESCE(NULLIF(p.name_fr, ''), p.name_ar, ''), COALESCE(p.confirmed, 0), r.kind,
	r.from_dept, r.to_dept, r.priority, r.reason, r.created_at, r.created_by, r.created_source, r.created_seq,
	r.state, r.step, r.cancel_asked, r.worker_by, r.worker_at, r.decline_reason, r.details
	FROM requests r LEFT JOIN patients p ON p.id = r.patient`

func scanRequest(row interface{ Scan(...any) error }) (Request, error) {
	var r Request
	var extra string
	err := row.Scan(&r.ID, &r.Patient, &r.PatientName, &r.Confirmed, &r.Kind, &r.From, &r.To, &r.Priority, &r.Reason,
		&r.CreatedAt, &r.CreatedBy, &r.source, &r.seq, &r.State, &r.Step, &r.CancelAsked, &r.WorkerBy, &r.WorkerAt, &r.DeclineReason, &extra)
	if err != nil {
		return r, err
	}
	var x requestDetails
	if err := json.Unmarshal([]byte(extra), &x); err != nil {
		return r, err
	}
	r.Specimen, r.Result, r.Medicine, r.Quantity, r.Dispensed = x.Specimen, x.Result, x.Medicine, x.Quantity, x.Dispensed
	r.Slot, r.Report, r.Readiness, r.StartReason, r.Handover = x.Slot, x.Report, x.Readiness, x.StartReason, x.Handover
	return r, nil
}

// requestDetails are the parts of a request that depend on its kind.
type requestDetails struct {
	Specimen    *Specimen      `json:"specimen,omitempty"`
	Result      *LabResult     `json:"result,omitempty"`
	Medicine    string         `json:"medicine,omitempty"`
	Quantity    int            `json:"quantity,omitempty"`
	Dispensed   *int           `json:"dispensed,omitempty"`
	Slot        *Slot          `json:"slot,omitempty"`
	Report      *ImagingReport `json:"report,omitempty"`
	Readiness   *Readiness     `json:"readiness,omitempty"`
	StartReason string         `json:"start_reason,omitempty"`
	Handover    *HandoverNote  `json:"handover,omitempty"`
}

func details(r Request) string {
	raw, _ := json.Marshal(requestDetails{r.Specimen, r.Result, r.Medicine, r.Quantity, r.Dispensed, r.Slot, r.Report,
		r.Readiness, r.StartReason, r.Handover}) // plain structs: cannot fail
	return string(raw)
}

func loadRequest(ctx context.Context, q querier, id string) (Request, error) {
	r, err := scanRequest(q.QueryRowContext(ctx, `SELECT `+requestColumns+` WHERE r.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Request{}, ErrNotFound
	}
	return r, err
}

// Request gives one request, with whether it was received.
func (s *Service) Request(ctx context.Context, id string) (Request, error) {
	r, err := loadRequest(ctx, s.db, id)
	if err != nil {
		return Request{}, err
	}
	return r, s.follow(ctx, []*Request{&r})
}

// follow fills in Received and CallThem. A request is received once the
// department doing the work has confirmed storing the event that created it.
func (s *Service) follow(ctx context.Context, list []*Request) error {
	acked := map[string]int64{}
	now := s.now()
	for _, r := range list {
		switch {
		case slices.Contains(s.here, r.To) || r.State != Requested:
			r.Received = true
		case r.source == s.log.Source():
			n, ok := acked[r.To]
			if !ok {
				var err error
				if n, err = s.log.Acked(ctx, r.To); err != nil {
					return err
				}
				acked[r.To] = n
			}
			r.Received = n >= r.seq
		}
		at, err := time.Parse(time.RFC3339, r.CreatedAt)
		r.CallThem = !r.Received && r.Priority == "urgent" && err == nil && now.Sub(at) >= callAfter
		if r.CallThem {
			r.Message = callThemAt
		}
		if r.Kind == "medicine" {
			a, err := s.allergySummary(ctx, r.Patient)
			if err != nil {
				return err
			}
			r.Allergies = &a
		}
	}
	return nil
}

// Box is a department's work list (In: urgent first, then oldest; only what
// is still to do) or what it sent (Out: newest first). At most 200.
func (s *Service) Box(ctx context.Context, department, box string) ([]Request, error) {
	var q string
	switch box {
	case In:
		q = `SELECT ` + requestColumns + ` WHERE r.to_dept = ? AND r.state IN ('requested', 'accepted', 'in_progress')
			ORDER BY r.priority = 'urgent' DESC, r.created_at, r.id LIMIT ?`
	case Out:
		q = `SELECT ` + requestColumns + ` WHERE r.from_dept = ? ORDER BY r.created_at DESC, r.id DESC LIMIT ?`
	default:
		return nil, invalid("box is in or out")
	}
	rows, err := s.db.QueryContext(ctx, q, department, maxListed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Request{}
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ptrs := make([]*Request, len(out))
	for i := range out {
		ptrs[i] = &out[i]
	}
	return out, s.follow(ctx, ptrs)
}

// --- HTTP ---

// where is the department, run here, in which the person acts with action a.
// want names one when the person has several.
func (s *Service) where(p staff.Person, a staff.Action, want string) (string, bool) {
	var found []string
	for _, d := range s.here {
		if (a == "" && p.WorksIn(d)) || (a != "" && p.CanIn(a, d)) {
			found = append(found, d)
		}
	}
	if want != "" {
		return want, slices.Contains(found, want)
	}
	if len(found) == 1 {
		return found[0], true
	}
	return "", false
}

func (s *Service) requestRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/requests", s.staff.Require(staff.MakeRequest, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in RequestIn
		if !read(w, r, &in) {
			return
		}
		p, _ := staff.Signed(r.Context())
		from, ok := s.where(p, staff.MakeRequest, in.From)
		if !ok {
			s.deny(w, r, p, staff.MakeRequest)
			return
		}
		in.From = from
		got, err := s.Send(r.Context(), p.ID, in)
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	})))
	mux.Handle("GET /api/requests", s.staff.Require(staff.ReadIdentity, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := staff.Signed(r.Context())
		dept, ok := s.where(p, "", r.URL.Query().Get("department"))
		if !ok {
			s.deny(w, r, p, staff.ReadIdentity)
			return
		}
		list, err := s.Box(r.Context(), dept, r.URL.Query().Get("box"))
		if err == nil {
			err = s.viewed(r, "", fmt.Sprintf("requests of %s, %d listed", dept, len(list)))
		}
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, list)
	})))
	mux.Handle("GET /api/requests/{id}", s.staff.Require(staff.ReadIdentity, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := staff.Signed(r.Context())
		got, err := s.Request(r.Context(), r.PathValue("id"))
		if err != nil {
			s.fail(w, err)
			return
		}
		if !p.WorksIn(got.From) && !p.WorksIn(got.To) {
			s.deny(w, r, p, staff.ReadIdentity)
			return
		}
		if err := s.viewed(r, got.Patient, "request "+got.ID); err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	})))
	for _, a := range []Action{Accept, Decline, Step, Done} {
		mux.Handle("POST /api/requests/{id}/"+string(a), s.staff.Require(staff.ReadIdentity, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				Step   string `json:"step"`
				Reason string `json:"reason"`
			}
			if !read(w, r, &in) {
				return
			}
			p, _ := staff.Signed(r.Context())
			req, err := s.Request(r.Context(), r.PathValue("id"))
			if err != nil {
				s.fail(w, err)
				return
			}
			if !p.WorksIn(req.To) {
				s.deny(w, r, p, staff.Action("request."+string(a)))
				return
			}
			got, err := s.Act(r.Context(), p.ID, req.ID, a, in.Step, in.Reason)
			if err != nil {
				s.fail(w, err)
				return
			}
			answer(w, got)
		})))
	}
	mux.Handle("POST /api/requests/{id}/cancel", s.staff.Require(staff.MakeRequest, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !read(w, r, &struct{}{}) {
			return
		}
		p, _ := staff.Signed(r.Context())
		req, err := s.Request(r.Context(), r.PathValue("id"))
		if err != nil {
			s.fail(w, err)
			return
		}
		if !p.CanIn(staff.MakeRequest, req.From) {
			s.deny(w, r, p, staff.MakeRequest)
			return
		}
		got, err := s.Cancel(r.Context(), p.ID, req.ID)
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	})))
}
