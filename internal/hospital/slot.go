package hospital

import (
	"context"
	"database/sql"
	"net/http"
	"regexp"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

const maxSlot = 12 * time.Hour

var roomName = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

// Slot is a room and a time, for an examination or an operation.
type Slot struct {
	Room  string `json:"room"`
	Start string `json:"start"` // RFC 3339
	End   string `json:"end"`
}

func (sl Slot) times() (time.Time, time.Time, bool) {
	a, err1 := time.Parse(time.RFC3339, sl.Start)
	b, err2 := time.Parse(time.RFC3339, sl.End)
	return a, b, err1 == nil && err2 == nil
}

func (sl Slot) valid() bool {
	a, b, ok := sl.times()
	return ok && roomName.MatchString(sl.Room) && b.After(a) && b.Sub(a) <= maxSlot
}

// overlaps: the two use the same room at the same time. One ending when the
// other starts does not overlap.
func (sl Slot) overlaps(o Slot) bool {
	a1, b1, ok1 := sl.times()
	a2, b2, ok2 := o.times()
	return sl.Room == o.Room && ok1 && ok2 && a1.Before(b2) && a2.Before(b1)
}

// Schedule gives an examination or an operation a room and a time. The
// department doing it is the only one writing its rooms, so it checks here,
// in the same transaction, that no other one uses the room then.
func (s *Service) Schedule(ctx context.Context, by, id string, sl Slot) (Request, error) {
	if !sl.valid() {
		return Request{}, invalid("a room (small letters, digits, -) and a time of at most 12 hours")
	}
	return s.work(ctx, by, id, reqStep, &requestData{Step: "scheduled", Slot: &sl}, func(tx *sql.Tx, r Request) error {
		if r.Kind != "imaging" && r.Kind != "surgery" {
			return invalid("only an examination or an operation has a room")
		}
		if r.Kind == "surgery" {
			ok, err := roomExists(ctx, tx, r.To, sl.Room)
			if err != nil {
				return err
			}
			if !ok {
				return invalid("no room %s in %s", sl.Room, r.To)
			}
		}
		taken, err := roomTaken(ctx, tx, r, sl)
		if err != nil {
			return err
		}
		if taken != "" {
			return invalid("room %s is taken then, by %s", sl.Room, taken)
		}
		return nil
	})
}

// roomTaken is the request already using the room at that time, if any.
// Cancelled and declined requests free their room.
func roomTaken(ctx context.Context, q querier, r Request, sl Slot) (string, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+requestColumns+` WHERE r.kind = ? AND r.to_dept = ? AND r.id != ?
		AND r.state NOT IN ('cancelled', 'declined') AND json_extract(r.details, '$.slot.room') = ?`, r.Kind, r.To, r.ID, sl.Room)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		o, err := scanRequest(rows)
		if err != nil {
			return "", err
		}
		if o.Slot != nil && o.Slot.overlaps(sl) {
			return o.ID, nil
		}
	}
	return "", rows.Err()
}

// scheduleRight is the right needed to give a room, by kind.
var scheduleRight = map[string]staff.Action{"imaging": staff.ScheduleImaging, "surgery": staff.WriteCare}

func (s *Service) slotRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/requests/{id}/schedule", s.staff.Require(staff.ReadIdentity, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in Slot
		if !read(w, r, &in) {
			return
		}
		p, _ := staff.Signed(r.Context())
		req, err := s.Request(r.Context(), r.PathValue("id"))
		if err != nil {
			s.fail(w, err)
			return
		}
		a, ok := scheduleRight[req.Kind]
		if !ok || !p.CanIn(a, req.To) {
			s.deny(w, r, p, staff.ScheduleImaging)
			return
		}
		got, err := s.Schedule(r.Context(), p.ID, req.ID, in)
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	})))
}
