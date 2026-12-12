package hospital

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

// Room states (M2-11).
const (
	RoomFree     = "free"
	RoomReserved = "reserved"
	RoomInUse    = "in_use"
	RoomToClean  = "to_clean"

	roomAdded   = "room.added"
	roomCleaned = "room.cleaned"
)

// ReadinessItems is the readiness list before an operation (M2-12). It is an
// assumption until an Algerian operating team has seen it.
var ReadinessItems = []string{"identity_checked", "consent", "allergies_read", "blood_available", "team_present", "room_ready"}

// Readiness is what was checked before an operation. Missing is worked out
// by every node from Checked; it is never taken from a peer.
type Readiness struct {
	Checked []string `json:"checked"`
	Missing []string `json:"missing,omitempty"`
}

func (rd *Readiness) valid() bool {
	if rd.Missing != nil {
		return false
	}
	for i, c := range rd.Checked {
		if !slices.Contains(ReadinessItems, c) || slices.Contains(rd.Checked[:i], c) {
			return false
		}
	}
	return true
}

// missing is what an operation would start without.
func missing(r Request) []string {
	var checked []string
	if r.Readiness != nil {
		checked = r.Readiness.Checked
	}
	var out []string
	for _, item := range ReadinessItems {
		if !slices.Contains(checked, item) {
			out = append(out, item)
		}
	}
	return out
}

// HandoverNote is what a handover after an operation tells the next team
// (M2-13).
type HandoverNote struct {
	Done      string `json:"done"`
	Watch     string `json:"watch"`
	Medicines string `json:"medicines"`
	NextCheck string `json:"next_check"` // RFC 3339
}

func (h HandoverNote) check() (HandoverNote, error) {
	var a, b, c bool
	h.Done, a = cleanText(h.Done, maxReason)
	h.Watch, b = cleanText(h.Watch, maxReason)
	h.Medicines, c = cleanText(h.Medicines, maxReason)
	_, err := time.Parse(time.RFC3339, h.NextCheck)
	if !a || !b || !c || h.Done == "" || h.Watch == "" || err != nil {
		return h, invalid("a handover note says what was done, what to watch, the medicines given and the next check time")
	}
	return h, nil
}

// Ready records the readiness list of an operation.
func (s *Service) Ready(ctx context.Context, by, id string, checked []string) (Request, error) {
	rd := Readiness{Checked: checked}
	if !rd.valid() {
		return Request{}, invalid("the readiness list holds %s, each once", strings.Join(ReadinessItems, ", "))
	}
	return s.work(ctx, by, id, reqStep, &requestData{Step: "ready", Readiness: &rd}, surgeryOnly)
}

// StartOperation starts an operation. With an item of the readiness list
// missing, it needs a reason, which is recorded with who started it.
func (s *Service) StartOperation(ctx context.Context, by, id, reason string) (Request, error) {
	reason, ok := cleanText(reason, maxReason)
	if !ok {
		return Request{}, invalid("the reason is at most 1000 letters")
	}
	return s.work(ctx, by, id, reqStep, &requestData{Step: "started", Reason: reason}, func(tx *sql.Tx, r Request) error {
		if err := surgeryOnly(tx, r); err != nil {
			return err
		}
		if m := missing(r); len(m) > 0 && reason == "" {
			return invalid("missing: %s. Starting needs a reason", strings.Join(m, ", "))
		}
		return nil
	})
}

func surgeryOnly(_ *sql.Tx, r Request) error {
	if r.Kind != "surgery" {
		return invalid("not an operation")
	}
	return nil
}

// --- rooms ---

// Room is one room of a department, with its state now.
type Room struct {
	Department string `json:"department"`
	Label      string `json:"label"`
	State      string `json:"state"`
	Request    string `json:"request,omitempty"` // the operation using or holding it
}

type roomData struct {
	Department string `json:"department"`
	Label      string `json:"label"`
}

// AddRoom adds a room to one of this node's departments.
func (s *Service) AddRoom(ctx context.Context, by, department, label string) (Room, error) {
	if !slices.Contains(s.here, department) {
		return Room{}, ErrNotHere
	}
	if !roomName.MatchString(label) {
		return Room{}, invalid("a room is 1 to 32 small letters, digits and -")
	}
	_, err := s.writeTo(ctx, []string{department}, by, roomAdded, department+"-"+label, roomData{department, label}, func(tx *sql.Tx) error {
		ok, err := roomExists(ctx, tx, department, label)
		if err == nil && ok {
			return invalid("room %s exists", label)
		}
		return err
	})
	if err != nil {
		return Room{}, err
	}
	return Room{Department: department, Label: label, State: RoomFree}, nil
}

// CleanRoom records that a room was cleaned.
func (s *Service) CleanRoom(ctx context.Context, by, department, label string) (Room, error) {
	if !slices.Contains(s.here, department) {
		return Room{}, ErrNotHere
	}
	_, err := s.writeTo(ctx, []string{department}, by, roomCleaned, department+"-"+label, roomData{department, label}, func(tx *sql.Tx) error {
		ok, err := roomExists(ctx, tx, department, label)
		if err == nil && !ok {
			return ErrNotFound
		}
		return err
	})
	if err != nil {
		return Room{}, err
	}
	return s.room(ctx, s.db, department, label)
}

func roomExists(ctx context.Context, q querier, department, label string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM rooms WHERE department = ? AND label = ?`, department, label).Scan(&n)
	return n > 0, err
}

// applyRoom keeps rooms and cleanings, only from the room's department.
func applyRoom(ctx context.Context, tx *sql.Tx, from []string, e feed.Event) error {
	var d roomData
	if err := strict(e.Data, &d); err != nil {
		return invalid("%v", err)
	}
	if !slices.Contains(from, d.Department) || !slices.Contains(config.Departments, d.Department) ||
		!roomName.MatchString(d.Label) || e.Subject != d.Department+"-"+d.Label {
		return invalid("%v may not write room %s", from, e.Subject)
	}
	var err error
	switch e.Type {
	case roomAdded:
		_, err = tx.ExecContext(ctx, `INSERT INTO rooms (department, label, at, by) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			d.Department, d.Label, e.At, e.By)
	case roomCleaned:
		_, err = tx.ExecContext(ctx, `INSERT INTO room_cleanings (id, department, label, at, by) VALUES (?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
			e.ID, d.Department, d.Label, e.At, e.By)
	default:
		return invalid("unknown event %q", e.Type)
	}
	return err
}

// Rooms gives a department's rooms with their state now.
func (s *Service) Rooms(ctx context.Context, department string) ([]Room, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT label FROM rooms WHERE department = ? ORDER BY label`, department)
	if err != nil {
		return nil, err
	}
	var labels []string
	for rows.Next() {
		var l string
		if err := rows.Scan(&l); err != nil {
			rows.Close()
			return nil, err
		}
		labels = append(labels, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []Room{}
	for _, l := range labels {
		r, err := s.room(ctx, s.db, department, l)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// room works out a room's state: in use while an operation in it is
// started; to clean once one finished after the last cleaning; reserved by a
// slot not over yet; otherwise free.
func (s *Service) room(ctx context.Context, q querier, department, label string) (Room, error) {
	room := Room{Department: department, Label: label, State: RoomFree}
	rows, err := q.QueryContext(ctx, `SELECT `+requestColumns+` WHERE r.to_dept = ? AND r.state NOT IN ('cancelled', 'declined')
		AND json_extract(r.details, '$.slot.room') = ?`, department, label)
	if err != nil {
		return room, err
	}
	var list []Request
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			rows.Close()
			return room, err
		}
		list = append(list, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return room, err
	}
	finished, err := lastFinished(ctx, q, department, list)
	if err != nil {
		return room, err
	}
	var cleaned string
	if err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(at), '') FROM room_cleanings WHERE department = ? AND label = ?`,
		department, label).Scan(&cleaned); err != nil {
		return room, err
	}
	now := s.now()
	for _, r := range list {
		if r.State == InProgress && r.Step == "started" {
			return Room{department, label, RoomInUse, r.ID}, nil
		}
	}
	if finished.id != "" && later(finished.at, cleaned) {
		return Room{department, label, RoomToClean, finished.id}, nil
	}
	for _, r := range list {
		_, end, ok := r.Slot.times()
		if (r.Step == "scheduled" || r.Step == "ready") && ok && end.After(now) {
			return Room{department, label, RoomReserved, r.ID}, nil
		}
	}
	return room, nil
}

type finish struct{ id, at string }

// lastFinished is the operation that finished last among list.
func lastFinished(ctx context.Context, q querier, department string, list []Request) (finish, error) {
	var last finish
	for _, r := range list {
		var at sql.NullString
		err := q.QueryRowContext(ctx, `SELECT MAX(at) FROM request_events WHERE request = ? AND type = ? AND department = ?
			AND json_extract(data, '$.step') = 'finished'`, r.ID, reqStep, department).Scan(&at)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return last, err
		}
		if at.Valid && (last.id == "" || later(at.String, last.at)) {
			last = finish{r.ID, at.String}
		}
	}
	return last, nil
}

// later: a is after b. An empty b is before everything.
func later(a, b string) bool {
	ta, err := time.Parse(time.RFC3339, a)
	if err != nil {
		return false
	}
	tb, err := time.Parse(time.RFC3339, b)
	return err != nil || !ta.Before(tb)
}

// --- HTTP ---

func (s *Service) surgeryRoutes(mux *http.ServeMux) {
	// The person must give care in that department.
	carer := func(w http.ResponseWriter, r *http.Request, p staff.Person, department string) bool {
		if !p.CanIn(staff.WriteCare, department) {
			s.deny(w, r, p, staff.WriteCare)
			return false
		}
		return true
	}
	mux.Handle("POST /api/rooms", s.staff.Require(staff.ReadIdentity, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in roomData
		if !read(w, r, &in) {
			return
		}
		p, _ := staff.Signed(r.Context())
		if !carer(w, r, p, in.Department) {
			return
		}
		got, err := s.AddRoom(r.Context(), p.ID, in.Department, in.Label)
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	})))
	mux.Handle("GET /api/rooms", s.staff.Require(staff.ReadIdentity, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := staff.Signed(r.Context())
		dept := r.URL.Query().Get("department")
		if !p.WorksIn(dept) {
			s.deny(w, r, p, staff.ReadIdentity)
			return
		}
		got, err := s.Rooms(r.Context(), dept)
		if err == nil {
			err = s.viewed(r, "", fmt.Sprintf("rooms of %s, %d listed", dept, len(got)))
		}
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	})))
	mux.Handle("POST /api/rooms/{label}/clean", s.staff.Require(staff.ReadIdentity, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Department string `json:"department"`
		}
		if !read(w, r, &in) {
			return
		}
		p, _ := staff.Signed(r.Context())
		if !carer(w, r, p, in.Department) {
			return
		}
		got, err := s.CleanRoom(r.Context(), p.ID, in.Department, r.PathValue("label"))
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	})))
	// operation names the call and gives its result.
	operation := func(path string, call func(ctx context.Context, by, id string, body readinessBody) (Request, error)) {
		mux.Handle("POST /api/requests/{id}/"+path, s.staff.Require(staff.ReadIdentity, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var in readinessBody
			if !read(w, r, &in) {
				return
			}
			p, _ := staff.Signed(r.Context())
			req, err := loadRequest(r.Context(), s.db, r.PathValue("id"))
			if err != nil {
				s.fail(w, err)
				return
			}
			if !carer(w, r, p, req.To) {
				return
			}
			got, err := call(r.Context(), p.ID, req.ID, in)
			if err != nil {
				s.fail(w, err)
				return
			}
			answer(w, got)
		})))
	}
	operation("readiness", func(ctx context.Context, by, id string, in readinessBody) (Request, error) {
		return s.Ready(ctx, by, id, in.Checked)
	})
	operation("start", func(ctx context.Context, by, id string, in readinessBody) (Request, error) {
		return s.StartOperation(ctx, by, id, in.Reason)
	})
}

type readinessBody struct {
	Checked []string `json:"checked"`
	Reason  string   `json:"reason"`
}
