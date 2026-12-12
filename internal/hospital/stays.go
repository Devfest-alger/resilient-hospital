package hospital

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/oklog/ulid/v2"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

// Stay and bed event types, from the shared contracts.
const (
	stayOpened  = "stay.opened"
	stayClosed  = "stay.closed"
	bedState    = "bed.state" // also creates the bed
	bedAssigned = "bed.assigned"
	bedReleased = "bed.released"
)

// Bed states.
const (
	BedFree    = "free"
	BedUsed    = "used"
	BedToClean = "to_clean"
	BedClosed  = "closed"
)

var bedLabel = regexp.MustCompile(`^[A-Za-z0-9]{1,16}$`)

// StayIn opens a stay.
type StayIn struct {
	Patient    string `json:"patient"`
	Reason     string `json:"reason"`
	Department string `json:"department"` // the responsible team
	By         string `json:"-"`          // the department opening it
}

// Stay is one stay, with the team responsible now.
type Stay struct {
	ID          string `json:"id"`
	Patient     string `json:"patient"`
	PatientName string `json:"patient_name"`
	Reason      string `json:"reason"`
	OpenedIn    string `json:"opened_in"`
	Responsible string `json:"responsible"`
	OpenedAt    string `json:"opened_at"`
	OpenedBy    string `json:"opened_by"`
	Open        bool   `json:"open"`
	ClosedAt    string `json:"closed_at"`
	ClosedBy    string `json:"closed_by"`
}

// Bed is one bed of one department.
type Bed struct {
	ID         string `json:"id"`
	Department string `json:"department"`
	Label      string `json:"label"`
	State      string `json:"state"`
	Patient    string `json:"patient"`
	Stay       string `json:"stay"`
	At         string `json:"at"`
}

// DepartmentHeard says when the beds of a department were last confirmed.
type DepartmentHeard struct {
	Name      string  `json:"name"`
	Here      bool    `json:"here"`       // this machine runs it: always current
	LastHeard *string `json:"last_heard"` // nil: never heard since this node started
}

// BedOverview is every bed this node knows of.
type BedOverview struct {
	Beds        []Bed             `json:"beds"`
	Departments []DepartmentHeard `json:"departments"`
}

// OpenRequestsError lists requests that need a decision before discharge.
type OpenRequestsError struct{ Requests []Request }

func (e *OpenRequestsError) Error() string {
	return "Decide, for each open request, to cancel or keep it."
}

type stayData struct {
	Department  string `json:"department"` // who writes it
	Patient     string `json:"patient,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Responsible string `json:"responsible,omitempty"`
}

type bedData struct {
	Department string `json:"department"` // who writes it: the owner
	State      string `json:"state,omitempty"`
	Patient    string `json:"patient,omitempty"`
	Stay       string `json:"stay,omitempty"`
}

// Admit opens a stay. Admission may name any team; another department only
// itself, as the emergency does.
func (s *Service) Admit(ctx context.Context, by string, in StayIn) (Stay, error) {
	if !slices.Contains(s.here, in.By) {
		return Stay{}, ErrNotHere
	}
	reason, ok := cleanText(in.Reason, maxReason)
	if !ok || reason == "" {
		return Stay{}, invalid("give a reason, at most 1000 letters")
	}
	if !slices.Contains(config.Departments, in.Department) || in.Department == "admission" {
		return Stay{}, invalid("the responsible team is a care department")
	}
	if in.By != "admission" && in.By != in.Department {
		return Stay{}, invalid("only admission opens a stay for another team")
	}
	id := "S" + ulid.Make().String()
	d := stayData{Department: in.By, Patient: in.Patient, Reason: reason, Responsible: in.Department}
	if _, err := s.write(ctx, by, stayOpened, id, d, func(tx *sql.Tx) error {
		if _, err := s.patient(ctx, tx, in.Patient); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM stays WHERE patient = ? AND open`, in.Patient).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return invalid("this patient already has an open stay")
		}
		return nil
	}); err != nil {
		return Stay{}, err
	}
	return s.Stay(ctx, id)
}

// Discharge closes a stay, from its responsible team. Every open request
// for the patient needs a decision first: "cancel" or "keep". The patient's
// beds here become "to clean".
func (s *Service) Discharge(ctx context.Context, by, id string, decisions map[string]string) (Stay, error) {
	st, err := s.Stay(ctx, id)
	if err != nil {
		return Stay{}, err
	}
	if !st.Open {
		return Stay{}, invalid("this stay is already closed")
	}
	if !slices.Contains(s.here, st.Responsible) {
		return Stay{}, ErrNotHere
	}
	open, err := s.openRequests(ctx, st.Patient)
	if err != nil {
		return Stay{}, err
	}
	var missing []Request
	for _, r := range open {
		switch decisions[r.ID] {
		case "keep":
		case "cancel":
			if !slices.Contains(s.here, r.From) {
				return Stay{}, invalid("request %s was sent by %s: only it can cancel", r.ID, r.From)
			}
		case "":
			missing = append(missing, r)
		default:
			return Stay{}, invalid("a decision is cancel or keep")
		}
	}
	if len(missing) > 0 {
		return Stay{}, &OpenRequestsError{missing}
	}
	for _, r := range open {
		if decisions[r.ID] == "cancel" && !r.CancelAsked {
			if _, err := s.Cancel(ctx, by, r.ID); err != nil {
				return Stay{}, err
			}
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Stay{}, err
	}
	defer tx.Rollback()
	if err := s.appendApply(ctx, tx, config.Departments, by, stayClosed, id, stayData{Department: st.Responsible}); err != nil {
		return Stay{}, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, department FROM beds WHERE stay = ? AND state = 'used'`, id)
	if err != nil {
		return Stay{}, err
	}
	var beds [][2]string
	for rows.Next() {
		var b [2]string
		if err := rows.Scan(&b[0], &b[1]); err != nil {
			rows.Close()
			return Stay{}, err
		}
		beds = append(beds, b)
	}
	rows.Close()
	for _, b := range beds {
		if slices.Contains(s.here, b[1]) {
			if err := s.appendApply(ctx, tx, config.Departments, by, bedReleased, b[0], bedData{Department: b[1]}); err != nil {
				return Stay{}, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return Stay{}, err
	}
	return s.Stay(ctx, id)
}

func (s *Service) appendApply(ctx context.Context, tx *sql.Tx, to []string, by, typ, subject string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	e, err := s.log.Append(ctx, tx, feed.Draft{Type: typ, By: by, To: to, Subject: subject, Data: raw})
	if err != nil {
		return err
	}
	return s.apply(ctx, tx, s.here, e)
}

func (s *Service) openRequests(ctx context.Context, patient string) ([]Request, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+requestColumns+`
		WHERE r.patient = ? AND r.state IN ('requested', 'accepted', 'in_progress') ORDER BY r.created_at, r.id`, patient)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Request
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

// AddBed adds a free bed to a department this node runs.
func (s *Service) AddBed(ctx context.Context, by, department, label string) (Bed, error) {
	if !slices.Contains(s.here, department) {
		return Bed{}, ErrNotHere
	}
	if !bedLabel.MatchString(label) {
		return Bed{}, invalid("a bed label is 1 to 16 letters and digits")
	}
	id := department + "-" + label
	_, err := s.write(ctx, by, bedState, id, bedData{Department: department, State: BedFree}, func(tx *sql.Tx) error {
		if _, err := loadBed(ctx, tx, id); err == nil {
			return invalid("bed %s exists", id)
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		return nil
	})
	if err != nil {
		return Bed{}, err
	}
	return loadBed(ctx, s.db, id)
}

// Assign puts the patient of an open stay in a free bed of the team
// responsible for the stay. Only the bed's own department does it.
func (s *Service) Assign(ctx context.Context, by, id, stay string) (Bed, error) {
	var b Bed
	st, err := s.Stay(ctx, stay)
	if err != nil {
		return Bed{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Bed{}, err
	}
	defer tx.Rollback()
	if b, err = loadBed(ctx, tx, id); err != nil {
		return Bed{}, err
	}
	if !slices.Contains(s.here, b.Department) {
		return Bed{}, ErrNotHere
	}
	switch {
	case b.State != BedFree:
		return Bed{}, invalid("bed %s is %s", id, b.State)
	case !st.Open:
		return Bed{}, invalid("this stay is closed")
	case st.Responsible != b.Department:
		return Bed{}, invalid("%s is responsible for this patient, not %s", st.Responsible, b.Department)
	}
	if err := s.appendApply(ctx, tx, config.Departments, by, bedAssigned, id, bedData{Department: b.Department, Patient: st.Patient, Stay: st.ID}); err != nil {
		return Bed{}, err
	}
	if err := tx.Commit(); err != nil {
		return Bed{}, err
	}
	return loadBed(ctx, s.db, id)
}

// SetBed changes a bed that is not used: release goes through discharge.
func (s *Service) SetBed(ctx context.Context, by, id, state string) (Bed, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Bed{}, err
	}
	defer tx.Rollback()
	b, err := loadBed(ctx, tx, id)
	if err != nil {
		return Bed{}, err
	}
	if !slices.Contains(s.here, b.Department) {
		return Bed{}, ErrNotHere
	}
	typ, data := bedState, bedData{Department: b.Department, State: state}
	switch {
	case state == BedToClean && b.State == BedUsed:
		typ, data = bedReleased, bedData{Department: b.Department} // the patient left the bed
	case b.State == BedUsed:
		return Bed{}, invalid("bed %s is used: release it first", id)
	case state == BedFree || state == BedClosed || state == BedToClean:
	default:
		return Bed{}, invalid("a bed is free, to_clean or closed")
	}
	if err := s.appendApply(ctx, tx, config.Departments, by, typ, id, data); err != nil {
		return Bed{}, err
	}
	if err := tx.Commit(); err != nil {
		return Bed{}, err
	}
	return loadBed(ctx, s.db, id)
}

// applyStay keeps every stay event, then works the stay out again.
func (s *Service) applyStay(ctx context.Context, tx *sql.Tx, from []string, e feed.Event) error {
	if e.Type != stayOpened && e.Type != stayClosed {
		return invalid("unknown event %q", e.Type)
	}
	var d stayData
	if err := strict(e.Data, &d); err != nil {
		return invalid("%v", err)
	}
	if !slices.Contains(from, d.Department) {
		return invalid("%v may not write for %s", from, d.Department)
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO stay_events (id, stay, type, department, at, by, data) VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
		e.ID, e.Subject, e.Type, d.Department, e.At, e.By, string(e.Data))
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	return rebuildStay(ctx, tx, e.Subject)
}

// rebuildStay works a stay out from its events and the accepted handovers of
// its patient, in the order the receiving teams accepted them. A handover
// counts only from the team responsible at that point. A discharge counts
// only from a team that was responsible.
func rebuildStay(ctx context.Context, tx *sql.Tx, id string) error {
	rows, err := tx.QueryContext(ctx, `SELECT type, department, at, by, data FROM stay_events WHERE stay = ? ORDER BY at, id`, id)
	if err != nil {
		return err
	}
	var st Stay
	var closers []Stay
	found := false
	for rows.Next() {
		var typ, dept, at, by, raw string
		if err := rows.Scan(&typ, &dept, &at, &by, &raw); err != nil {
			rows.Close()
			return err
		}
		var d stayData
		if strict([]byte(raw), &d) != nil {
			continue
		}
		switch {
		case typ == stayOpened && !found && (dept == "admission" || dept == d.Responsible) && d.Patient != "" &&
			slices.Contains(config.Departments, d.Responsible):
			found = true
			st = Stay{ID: id, Patient: d.Patient, Reason: d.Reason, OpenedIn: dept, Responsible: d.Responsible, OpenedAt: at, OpenedBy: by, Open: true}
		case typ == stayClosed:
			closers = append(closers, Stay{ClosedAt: at, ClosedBy: by, Responsible: dept})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil || !found {
		return err
	}
	hrows, err := tx.QueryContext(ctx, `SELECT from_dept, to_dept FROM requests
		WHERE patient = ? AND kind = 'handover' AND state IN ('accepted', 'done') AND created_at >= ?
		ORDER BY worker_at, id`, st.Patient, st.OpenedAt)
	if err != nil {
		return err
	}
	teams := []string{st.Responsible}
	for hrows.Next() {
		var from, to string
		if err := hrows.Scan(&from, &to); err != nil {
			hrows.Close()
			return err
		}
		if from == st.Responsible {
			st.Responsible = to
			teams = append(teams, to)
		}
	}
	hrows.Close()
	if err := hrows.Err(); err != nil {
		return err
	}
	for _, c := range closers {
		if slices.Contains(teams, c.Responsible) {
			st.Open, st.ClosedAt, st.ClosedBy = false, c.ClosedAt, c.ClosedBy
			break
		}
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO stays (id, patient, reason, opened_in, responsible, opened_at, opened_by, open, closed_at, closed_by)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (id) DO UPDATE SET responsible = excluded.responsible, open = excluded.open,
			closed_at = excluded.closed_at, closed_by = excluded.closed_by`,
		st.ID, st.Patient, st.Reason, st.OpenedIn, st.Responsible, st.OpenedAt, st.OpenedBy, st.Open, st.ClosedAt, st.ClosedBy)
	return err
}

// rebuildStaysOf works again every stay of a patient, after a handover moved.
func rebuildStaysOf(ctx context.Context, tx *sql.Tx, patient string) error {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM stays WHERE patient = ?`, patient)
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
	for _, id := range ids {
		if err := rebuildStay(ctx, tx, id); err != nil {
			return err
		}
	}
	return rows.Err()
}

// applyBed makes a bed change. Every bed event comes from the bed's own
// department, whose name starts the bed's ID, so they arrive in order.
func applyBed(ctx context.Context, tx *sql.Tx, from []string, e feed.Event) error {
	var d bedData
	if err := strict(e.Data, &d); err != nil {
		return invalid("%v", err)
	}
	if !slices.Contains(from, d.Department) || !strings.HasPrefix(e.Subject, d.Department+"-") {
		return invalid("%v may not write bed %s", from, e.Subject)
	}
	label := strings.TrimPrefix(e.Subject, d.Department+"-")
	if !bedLabel.MatchString(label) {
		return invalid("bad bed %q", e.Subject)
	}
	var err error
	switch e.Type {
	case bedState:
		if d.State != BedFree && d.State != BedToClean && d.State != BedClosed {
			return invalid("bad bed state")
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO beds (id, department, label, state, patient, stay, at) VALUES (?, ?, ?, ?, '', '', ?)
			 ON CONFLICT (id) DO UPDATE SET state = excluded.state, patient = '', stay = '', at = excluded.at`,
			e.Subject, d.Department, label, d.State, e.At)
	case bedAssigned:
		if d.Patient == "" || d.Stay == "" {
			return invalid("an assignment names a patient and a stay")
		}
		_, err = tx.ExecContext(ctx, `UPDATE beds SET state = 'used', patient = ?, stay = ?, at = ? WHERE id = ?`,
			d.Patient, d.Stay, e.At, e.Subject)
	case bedReleased:
		_, err = tx.ExecContext(ctx, `UPDATE beds SET state = 'to_clean', patient = '', stay = '', at = ? WHERE id = ?`, e.At, e.Subject)
	default:
		return invalid("unknown event %q", e.Type)
	}
	return err
}

const stayColumns = `s.id, s.patient, COALESCE(NULLIF(p.name_fr, ''), p.name_ar, ''), s.reason, s.opened_in, s.responsible,
	s.opened_at, s.opened_by, s.open, s.closed_at, s.closed_by FROM stays s LEFT JOIN patients p ON p.id = s.patient`

func scanStay(row interface{ Scan(...any) error }) (Stay, error) {
	var st Stay
	err := row.Scan(&st.ID, &st.Patient, &st.PatientName, &st.Reason, &st.OpenedIn, &st.Responsible,
		&st.OpenedAt, &st.OpenedBy, &st.Open, &st.ClosedAt, &st.ClosedBy)
	return st, err
}

// Stay gives one stay.
func (s *Service) Stay(ctx context.Context, id string) (Stay, error) {
	st, err := scanStay(s.db.QueryRowContext(ctx, `SELECT `+stayColumns+` WHERE s.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Stay{}, ErrNotFound
	}
	return st, err
}

// Stays gives the open stays a team is responsible for, oldest first, at
// most 200.
func (s *Service) Stays(ctx context.Context, department string) ([]Stay, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+stayColumns+` WHERE s.responsible = ? AND s.open ORDER BY s.opened_at, s.id LIMIT ?`,
		department, maxListed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Stay{}
	for rows.Next() {
		st, err := scanStay(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

func loadBed(ctx context.Context, q querier, id string) (Bed, error) {
	var b Bed
	err := q.QueryRowContext(ctx, `SELECT id, department, label, state, patient, stay, at FROM beds WHERE id = ?`, id).
		Scan(&b.ID, &b.Department, &b.Label, &b.State, &b.Patient, &b.Stay, &b.At)
	if errors.Is(err, sql.ErrNoRows) {
		return Bed{}, ErrNotFound
	}
	return b, err
}

// Beds gives every bed known here, and when each department was last heard.
func (s *Service) Beds(ctx context.Context) (BedOverview, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, department, label, state, patient, stay, at FROM beds ORDER BY department, label`)
	if err != nil {
		return BedOverview{}, err
	}
	defer rows.Close()
	out := BedOverview{Beds: []Bed{}, Departments: []DepartmentHeard{}}
	for rows.Next() {
		var b Bed
		if err := rows.Scan(&b.ID, &b.Department, &b.Label, &b.State, &b.Patient, &b.Stay, &b.At); err != nil {
			return BedOverview{}, err
		}
		out.Beds = append(out.Beds, b)
	}
	if err := rows.Err(); err != nil {
		return BedOverview{}, err
	}
	heard := map[string]*string{}
	if s.Heard != nil {
		for _, h := range s.Heard() {
			if h.LastHeard != nil {
				at := h.LastHeard.Format("2006-01-02T15:04:05Z07:00")
				heard[h.Name] = &at
			}
		}
	}
	for _, d := range config.Departments {
		out.Departments = append(out.Departments, DepartmentHeard{Name: d, Here: slices.Contains(s.here, d), LastHeard: heard[d]})
	}
	return out, nil
}

// --- HTTP ---

func (s *Service) stayRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/stays", s.staff.Require(staff.ReadIdentity, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in StayIn
		if !read(w, r, &in) {
			return
		}
		p, _ := staff.Signed(r.Context())
		// Admission with the right to write stays, or a care team opening
		// its own emergency stay.
		switch {
		case p.CanIn(staff.WriteStay, "admission") && slices.Contains(s.here, "admission"):
			in.By = "admission"
		default:
			by, ok := s.where(p, staff.WriteCare, "")
			if !ok {
				s.deny(w, r, p, staff.WriteStay)
				return
			}
			in.By = by
		}
		got, err := s.Admit(r.Context(), p.ID, in)
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	})))
	mux.Handle("GET /api/stays", s.staff.Require(staff.ReadIdentity, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := staff.Signed(r.Context())
		dept, ok := s.where(p, "", r.URL.Query().Get("department"))
		if !ok {
			s.deny(w, r, p, staff.ReadIdentity)
			return
		}
		list, err := s.Stays(r.Context(), dept)
		if err == nil {
			err = s.viewed(r, "", fmt.Sprintf("stays of %s, %d listed", dept, len(list)))
		}
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, list)
	})))
	mux.Handle("POST /api/stays/{id}/discharge", s.staff.Require(staff.Discharge, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Decisions map[string]string `json:"decisions"`
		}
		if !read(w, r, &in) {
			return
		}
		p, _ := staff.Signed(r.Context())
		st, err := s.Stay(r.Context(), r.PathValue("id"))
		if err != nil {
			s.fail(w, err)
			return
		}
		if !p.CanIn(staff.Discharge, st.Responsible) {
			s.deny(w, r, p, staff.Discharge)
			return
		}
		got, err := s.Discharge(r.Context(), p.ID, st.ID, in.Decisions)
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	})))
	mux.Handle("GET /api/beds", s.staff.Require(staff.ReadIdentity, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, err := s.Beds(r.Context())
		if err == nil {
			err = s.viewed(r, "", "beds, with the patients in them")
		}
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	})))
	// Beds are changed by their own department: a person with the right to
	// write beds or care there.
	bedRight := func(p staff.Person, dept string) bool {
		return p.CanIn(staff.WriteBeds, dept) || p.CanIn(staff.WriteCare, dept)
	}
	mux.Handle("POST /api/beds", s.staff.Require(staff.ReadIdentity, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Department string `json:"department"`
			Label      string `json:"label"`
		}
		if !read(w, r, &in) {
			return
		}
		p, _ := staff.Signed(r.Context())
		if !bedRight(p, in.Department) {
			s.deny(w, r, p, staff.WriteBeds)
			return
		}
		got, err := s.AddBed(r.Context(), p.ID, in.Department, in.Label)
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	})))
	bed := func(name string, do func(r *http.Request, p staff.Person, id string, body map[string]string) (Bed, error)) {
		mux.Handle("POST /api/beds/{id}/"+name, s.staff.Require(staff.ReadIdentity, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var in map[string]string
			if !read(w, r, &in) {
				return
			}
			p, _ := staff.Signed(r.Context())
			b, err := loadBed(r.Context(), s.db, r.PathValue("id"))
			if err != nil {
				s.fail(w, err)
				return
			}
			if !bedRight(p, b.Department) {
				s.deny(w, r, p, staff.WriteBeds)
				return
			}
			got, err := do(r, p, b.ID, in)
			if err != nil {
				s.fail(w, err)
				return
			}
			answer(w, got)
		})))
	}
	bed("assign", func(r *http.Request, p staff.Person, id string, in map[string]string) (Bed, error) {
		return s.Assign(r.Context(), p.ID, id, in["stay"])
	})
	bed("state", func(r *http.Request, p staff.Person, id string, in map[string]string) (Bed, error) {
		return s.SetBed(r.Context(), p.ID, id, in["state"])
	})
}
