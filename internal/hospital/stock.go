package hospital

import (
	"context"
	"database/sql"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

// Stock belongs to one department: the pharmacy's shelves, or a care
// department's emergency cupboard. Only the owner lowers it or corrects it,
// so the owner's own count is always complete and never goes below zero.
// Others only add to it, by moving their own stock in.

const maxQuantity = 10000

var (
	medicineName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	batchName    = regexp.MustCompile(`^[A-Za-z0-9-]{1,32}$`)
)

// StockLine is one batch of one medicine in one place.
type StockLine struct {
	Medicine string `json:"medicine"`
	Batch    string `json:"batch"`
	Expiry   string `json:"expiry"` // YYYY-MM-DD
	Quantity int    `json:"quantity"`
	Expired  bool   `json:"expired"`
}

// Used is how much of a medicine left a place to patients.
type Used struct {
	Medicine string `json:"medicine"`
	Used     int    `json:"used"`
}

// StockView is the stock of one place.
type StockView struct {
	Location string      `json:"location"`
	Lines    []StockLine `json:"lines"`
	Used     []Used      `json:"used"` // given to patients, to refill
}

// stockData is the data of stock.moved and stock.corrected.
type stockData struct {
	Department string `json:"department"` // who writes it: always the owner of what goes down
	From       string `json:"from,omitempty"`
	To         string `json:"to,omitempty"` // empty: to a patient
	Location   string `json:"location,omitempty"`
	Medicine   string `json:"medicine"`
	Batch      string `json:"batch"`
	Expiry     string `json:"expiry"`
	Quantity   int    `json:"quantity,omitempty"`
	Delta      int    `json:"delta,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Patient    string `json:"patient,omitempty"`
	Request    string `json:"request,omitempty"`
}

func total(lines []StockLine) int {
	n := 0
	for _, l := range lines {
		n += l.Quantity
	}
	return n
}

func (l StockLine) check() error {
	if !medicineName.MatchString(l.Medicine) || !batchName.MatchString(l.Batch) {
		return invalid("a medicine is small letters, digits and . _ -; a batch letters, digits and -")
	}
	if _, err := time.Parse(time.DateOnly, l.Expiry); err != nil {
		return invalid("the expiry date is YYYY-MM-DD")
	}
	return nil
}

// balance is how much of one batch a place holds.
func balance(ctx context.Context, q querier, loc string, l StockLine) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COALESCE(SUM(CASE WHEN to_loc = ?1 THEN quantity ELSE -quantity END), 0)
		FROM stock_moves WHERE (to_loc = ?1 OR from_loc = ?1) AND medicine = ?2 AND batch = ?3 AND expiry = ?4`,
		loc, l.Medicine, l.Batch, l.Expiry).Scan(&n)
	return n, err
}

// allocate picks up to quantity from the usable batches of a place, those
// expiring first first. Expired batches are never picked.
func (s *Service) allocate(ctx context.Context, q querier, loc, medicine string, quantity int) ([]StockLine, error) {
	lines, err := lines(ctx, q, loc, medicine)
	if err != nil {
		return nil, err
	}
	today := s.now().Format(time.DateOnly)
	var out []StockLine
	for _, l := range lines {
		if quantity == 0 {
			break
		}
		if l.Expiry < today || l.Quantity <= 0 {
			continue
		}
		l.Quantity = min(l.Quantity, quantity)
		quantity -= l.Quantity
		out = append(out, l)
	}
	return out, nil
}

func lines(ctx context.Context, q querier, loc, medicine string) ([]StockLine, error) {
	query := `SELECT medicine, batch, expiry, SUM(CASE WHEN to_loc = ?1 THEN quantity ELSE -quantity END) AS n
		FROM stock_moves WHERE (to_loc = ?1 OR from_loc = ?1)`
	args := []any{loc}
	if medicine != "" {
		query += ` AND medicine = ?2`
		args = append(args, medicine)
	}
	rows, err := q.QueryContext(ctx, query+` GROUP BY medicine, batch, expiry HAVING n > 0 ORDER BY expiry, medicine, batch`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StockLine{}
	for rows.Next() {
		var l StockLine
		if err := rows.Scan(&l.Medicine, &l.Batch, &l.Expiry, &l.Quantity); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// Correct changes the count of one batch, with a reason: a first count, a
// delivery, a loss. Only the owner does it, and never below zero.
func (s *Service) Correct(ctx context.Context, by, loc string, l StockLine, delta int, reason string) (StockLine, error) {
	if !slices.Contains(s.here, loc) {
		return StockLine{}, ErrNotHere
	}
	if err := l.check(); err != nil {
		return StockLine{}, err
	}
	reason, ok := cleanText(reason, maxReason)
	if !ok || reason == "" {
		return StockLine{}, invalid("a correction needs a reason")
	}
	if delta == 0 || delta > maxQuantity || delta < -maxQuantity {
		return StockLine{}, invalid("the change is 1 to %d, up or down", maxQuantity)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return StockLine{}, err
	}
	defer tx.Rollback()
	n, err := balance(ctx, tx, loc, l)
	if err != nil {
		return StockLine{}, err
	}
	if n+delta < 0 {
		return StockLine{}, invalid("only %d in this batch", n)
	}
	if delta > 0 && l.Expiry < s.now().Format(time.DateOnly) {
		return StockLine{}, invalid("this batch has expired")
	}
	if err := s.appendApply(ctx, tx, stockRecipients(loc, ""), by, stockCorrect, l.Medicine,
		stockData{Department: loc, Location: loc, Medicine: l.Medicine, Batch: l.Batch, Expiry: l.Expiry, Delta: delta, Reason: reason}); err != nil {
		return StockLine{}, err
	}
	l.Quantity = n + delta
	return l, tx.Commit()
}

// stockRecipients: the owner, the pharmacy that refills it, and where it goes.
func stockRecipients(from, to string) []string {
	out := []string{from, "pharmacy"}
	if to != "" {
		out = append(out, to)
	}
	return out
}

// applyStock records a stock change from the owner of what goes down.
func applyStock(ctx context.Context, tx *sql.Tx, from []string, e feed.Event) error {
	var d stockData
	if err := strict(e.Data, &d); err != nil {
		return invalid("%v", err)
	}
	if !slices.Contains(from, d.Department) {
		return invalid("%v may not write for %s", from, d.Department)
	}
	l := StockLine{Medicine: d.Medicine, Batch: d.Batch, Expiry: d.Expiry}
	if err := l.check(); err != nil || d.Medicine != e.Subject {
		return invalid("bad stock line")
	}
	var src, dst, kind string
	var q int
	switch e.Type {
	case stockMoved:
		// Only the owner moves its stock out.
		if d.From != d.Department || d.Quantity < 1 || d.Quantity > maxQuantity || d.Delta != 0 ||
			(d.To != "" && (!slices.Contains(config.Departments, d.To) || d.To == d.From)) {
			return invalid("bad move")
		}
		src, dst, q, kind = d.From, d.To, d.Quantity, "move"
	case stockCorrect:
		if d.Location != d.Department || d.Delta == 0 || d.Delta > maxQuantity || d.Delta < -maxQuantity || d.Quantity != 0 {
			return invalid("bad correction")
		}
		kind = "correction"
		if d.Delta > 0 {
			dst, q = d.Location, d.Delta
		} else {
			src, q = d.Location, -d.Delta
		}
	default:
		return invalid("unknown event %q", e.Type)
	}
	_, err := tx.ExecContext(ctx,
		`INSERT INTO stock_moves (id, kind, from_loc, to_loc, medicine, batch, expiry, quantity, patient, request, reason, at, by)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
		e.ID, kind, src, dst, d.Medicine, d.Batch, d.Expiry, q, d.Patient, d.Request, d.Reason, e.At, e.By)
	return err
}

// Stock gives what a place holds, expiring first, and what it gave to
// patients.
func (s *Service) Stock(ctx context.Context, loc string) (StockView, error) {
	if !slices.Contains(config.Departments, loc) {
		return StockView{}, invalid("unknown place")
	}
	v := StockView{Location: loc, Used: []Used{}}
	var err error
	if v.Lines, err = lines(ctx, s.db, loc, ""); err != nil {
		return v, err
	}
	today := s.now().Format(time.DateOnly)
	for i := range v.Lines {
		v.Lines[i].Expired = v.Lines[i].Expiry < today
	}
	rows, err := s.db.QueryContext(ctx, `SELECT medicine, SUM(quantity) FROM stock_moves
		WHERE from_loc = ? AND to_loc = '' AND kind = 'move' GROUP BY medicine ORDER BY medicine`, loc)
	if err != nil {
		return v, err
	}
	defer rows.Close()
	for rows.Next() {
		var u Used
		if err := rows.Scan(&u.Medicine, &u.Used); err != nil {
			return v, err
		}
		v.Used = append(v.Used, u)
	}
	return v, rows.Err()
}

// --- HTTP ---

// stockRight: the pharmacy's stock by pharmacists; a cupboard by its own care
// team.
func stockRight(p staff.Person, loc string) bool {
	if loc == "pharmacy" {
		return p.CanIn(staff.WriteStock, loc)
	}
	return p.CanIn(staff.WriteCare, loc) || p.CanIn(staff.GiveMedicine, loc)
}

func (s *Service) stockRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/stock", s.staff.Require(staff.ReadIdentity, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := staff.Signed(r.Context())
		loc := r.URL.Query().Get("location")
		if !p.WorksIn(loc) && !p.CanIn(staff.WriteStock, "pharmacy") {
			s.deny(w, r, p, staff.WriteStock)
			return
		}
		v, err := s.Stock(r.Context(), loc)
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, v)
	})))
	mux.Handle("POST /api/stock/corrections", s.staff.Require(staff.ReadIdentity, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Location string `json:"location"`
			StockLine
			Delta  int    `json:"delta"`
			Reason string `json:"reason"`
		}
		if !read(w, r, &in) {
			return
		}
		p, _ := staff.Signed(r.Context())
		if !stockRight(p, in.Location) {
			s.deny(w, r, p, staff.WriteStock)
			return
		}
		in.StockLine.Quantity, in.StockLine.Expired = 0, false
		got, err := s.Correct(r.Context(), p.ID, in.Location, in.StockLine, in.Delta, in.Reason)
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	})))
}
