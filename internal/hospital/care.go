package hospital

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

// Care event types, from the shared contracts. They are written by a care
// department; a birth only by maternity.
const (
	careVitals   = "care.vitals" // the arrival record
	careGiven    = "care.medicine_given"
	careBirth    = "care.birth"
	stockMoved   = "stock.moved"
	stockCorrect = "stock.corrected"
)

// careDepartments are the teams that care for patients in a bed.
var careDepartments = []string{"maternity", "surgery"}

// Allergy statuses. "Not known" is not "none" (M2-01).
const (
	AllergiesUnknown = "unknown"
	AllergiesNone    = "none"
	AllergiesKnown   = "known"
)

// Allergies as recorded.
type Allergies struct {
	Status string   `json:"status"`
	Items  []string `json:"items,omitempty"`
}

// AllergyState is the latest recorded, with who and when.
type AllergyState struct {
	Allergies
	By string `json:"by,omitempty"`
	At string `json:"at,omitempty"`
}

// ArrivalIn is the one screen of an urgent arrival. Vital signs are optional:
// staff write what they have. No value is interpreted.
type ArrivalIn struct {
	Reason    string    `json:"reason"`
	Systolic  *int      `json:"systolic,omitempty"`  // mmHg
	Diastolic *int      `json:"diastolic,omitempty"` // mmHg
	Pulse     *int      `json:"pulse,omitempty"`     // per minute
	Urgency   string    `json:"urgency"`             // normal, urgent, very_urgent
	Allergies Allergies `json:"allergies"`
}

// Given is medicine given from a department's own cupboard.
type Given struct {
	Medicine string      `json:"medicine"`
	Quantity int         `json:"quantity"`
	Batches  []StockLine `json:"batches"`
}

// BirthIn is one newborn.
type BirthIn struct {
	BornAt      string `json:"born_at"` // RFC 3339
	Sex         string `json:"sex"`     // F or M
	WeightGrams int    `json:"weight_grams"`
}

// Child is a newborn linked to its mother.
type Child struct {
	Patient string `json:"patient"`
	BirthIn
}

// CareEntry is one recorded fact, never changed afterwards.
type CareEntry struct {
	Type       string     `json:"type"`
	Department string     `json:"department"`
	At         string     `json:"at"`
	By         string     `json:"by"`
	Arrival    *ArrivalIn `json:"arrival,omitempty"`
	Medicine   *Given     `json:"medicine,omitempty"`
	Birth      []Child    `json:"birth,omitempty"`
}

// CareView is a patient's care record.
type CareView struct {
	Patient   string       `json:"patient"`
	Allergies AllergyState `json:"allergies"`
	Entries   []CareEntry  `json:"entries"`
	Mother    string       `json:"mother,omitempty"`
	Children  []Child      `json:"children"`
}

type careData struct {
	Department string `json:"department"`
	*ArrivalIn
	Medicine *Given  `json:"medicine,omitempty"`
	Children []Child `json:"children,omitempty"`
}

func (a ArrivalIn) check() (ArrivalIn, error) {
	var ok bool
	if a.Reason, ok = cleanText(a.Reason, maxReason); !ok || a.Reason == "" {
		return a, invalid("give a reason, at most 1000 letters")
	}
	if !slices.Contains([]string{"normal", "urgent", "very_urgent"}, a.Urgency) {
		return a, invalid("urgency is normal, urgent or very_urgent")
	}
	in := func(v *int, lo, hi int) bool { return v == nil || (*v >= lo && *v <= hi) }
	if !in(a.Systolic, 30, 300) || !in(a.Diastolic, 10, 200) || !in(a.Pulse, 10, 300) {
		return a, invalid("a vital sign is outside what can be measured")
	}
	if a.Systolic != nil && a.Diastolic != nil && *a.Diastolic >= *a.Systolic {
		return a, invalid("the low pressure is below the high one")
	}
	al := &a.Allergies
	switch {
	case al.Status == AllergiesKnown && len(al.Items) > 0 && len(al.Items) <= 20:
		for i := range al.Items {
			if al.Items[i], ok = cleanText(al.Items[i], 100); !ok || al.Items[i] == "" {
				return a, invalid("an allergy is 1 to 100 letters")
			}
		}
	case (al.Status == AllergiesUnknown || al.Status == AllergiesNone) && len(al.Items) == 0:
	default:
		return a, invalid("allergies are unknown, none, or known with up to 20 items")
	}
	return a, nil
}

func (s *Service) careDepartment(dept string) error {
	if !slices.Contains(s.here, dept) || !slices.Contains(careDepartments, dept) {
		return ErrNotHere
	}
	return nil
}

// Arrival records an urgent arrival on one record.
func (s *Service) Arrival(ctx context.Context, by, patient, dept string, in ArrivalIn) (CareEntry, error) {
	if err := s.careDepartment(dept); err != nil {
		return CareEntry{}, err
	}
	in, err := in.check()
	if err != nil {
		return CareEntry{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return CareEntry{}, err
	}
	defer tx.Rollback()
	if _, err := s.patient(ctx, tx, patient); err != nil {
		return CareEntry{}, err
	}
	if err := s.appendApply(ctx, tx, config.Departments, by, careVitals, patient, careData{Department: dept, ArrivalIn: &in}); err != nil {
		return CareEntry{}, err
	}
	if err := tx.Commit(); err != nil {
		return CareEntry{}, err
	}
	c, err := s.Care(ctx, patient)
	if err != nil {
		return CareEntry{}, err
	}
	return c.Entries[len(c.Entries)-1], nil
}

// Take gives medicine to a patient from the department's own cupboard, from
// the batches that expire first, never an expired one. It works with the
// pharmacy stopped: the pharmacy sees it when it is back.
func (s *Service) Take(ctx context.Context, by, patient, dept, medicine string, quantity int) (Given, error) {
	if err := s.careDepartment(dept); err != nil {
		return Given{}, err
	}
	if !medicineName.MatchString(medicine) || quantity < 1 || quantity > maxQuantity {
		return Given{}, invalid("a medicine and a quantity of 1 to %d", maxQuantity)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Given{}, err
	}
	defer tx.Rollback()
	if _, err := s.patient(ctx, tx, patient); err != nil {
		return Given{}, err
	}
	batches, err := s.allocate(ctx, tx, dept, medicine, quantity)
	if err != nil {
		return Given{}, err
	}
	if total(batches) < quantity {
		return Given{}, invalid("only %d usable in the cupboard", total(batches))
	}
	for _, b := range batches {
		if err := s.appendApply(ctx, tx, []string{dept, "pharmacy"}, by, stockMoved, medicine,
			stockData{Department: dept, From: dept, Medicine: medicine, Batch: b.Batch, Expiry: b.Expiry, Quantity: b.Quantity, Patient: patient}); err != nil {
			return Given{}, err
		}
	}
	g := Given{Medicine: medicine, Quantity: quantity, Batches: batches}
	if err := s.appendApply(ctx, tx, config.Departments, by, careGiven, patient, careData{Department: dept, Medicine: &g}); err != nil {
		return Given{}, err
	}
	return g, tx.Commit()
}

// Birth records a birth: one newborn patient per child, linked to the mother.
func (s *Service) Birth(ctx context.Context, by, mother, dept string, kids []BirthIn) ([]string, error) {
	if dept != "maternity" {
		return nil, ErrNotHere
	}
	if err := s.careDepartment(dept); err != nil {
		return nil, err
	}
	if len(kids) < 1 || len(kids) > 8 {
		return nil, invalid("one to eight newborns")
	}
	now := s.now()
	var children []Child
	for _, k := range kids {
		at, err := time.Parse(time.RFC3339, k.BornAt)
		if err != nil || at.After(now.Add(time.Hour)) || now.Sub(at) > 31*24*time.Hour {
			return nil, invalid("the time of birth is RFC 3339, in the last month")
		}
		if k.Sex != "F" && k.Sex != "M" {
			return nil, invalid("sex is F or M")
		}
		if k.WeightGrams < 200 || k.WeightGrams > 7000 {
			return nil, invalid("the weight is 200 to 7000 grams")
		}
		children = append(children, Child{Patient: "P" + ulid.Make().String(), BirthIn: k})
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := s.patient(ctx, tx, mother); err != nil {
		return nil, err
	}
	var ids []string
	for _, c := range children {
		at, _ := time.Parse(time.RFC3339, c.BornAt)
		id := Identity{Sex: c.Sex, BirthDate: at.Format(time.DateOnly), BirthYear: at.Year()}
		if err := s.appendApply(ctx, tx, config.Departments, by, eventProvisional, c.Patient, patientEvent{id, dept}); err != nil {
			return nil, err
		}
		ids = append(ids, c.Patient)
	}
	if err := s.appendApply(ctx, tx, config.Departments, by, careBirth, mother, careData{Department: dept, Children: children}); err != nil {
		return nil, err
	}
	return ids, tx.Commit()
}

// applyCare stores a care fact from a care department.
func applyCare(ctx context.Context, tx *sql.Tx, from []string, e feed.Event) error {
	var d careData
	if err := strict(e.Data, &d); err != nil {
		return invalid("%v", err)
	}
	if !slices.Contains(from, d.Department) || !slices.Contains(careDepartments, d.Department) {
		return invalid("%v may not write care for %s", from, d.Department)
	}
	switch e.Type {
	case careVitals:
		if d.ArrivalIn == nil || d.Medicine != nil || d.Children != nil {
			return invalid("bad arrival")
		}
		if _, err := d.ArrivalIn.check(); err != nil {
			return err
		}
	case careGiven:
		if d.Medicine == nil || d.ArrivalIn != nil || d.Medicine.Quantity < 1 {
			return invalid("bad medicine given")
		}
	case careBirth:
		if d.Department != "maternity" || len(d.Children) == 0 || d.ArrivalIn != nil {
			return invalid("bad birth")
		}
		for _, c := range d.Children {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO newborns (child, mother, born_at, sex, weight_grams) VALUES (?, ?, ?, ?, ?) ON CONFLICT (child) DO NOTHING`,
				c.Patient, e.Subject, c.BornAt, c.Sex, c.WeightGrams); err != nil {
				return err
			}
		}
	default:
		return invalid("unknown event %q", e.Type)
	}
	_, err := tx.ExecContext(ctx,
		`INSERT INTO care_entries (id, patient, type, department, at, by, data) VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
		e.ID, e.Subject, e.Type, d.Department, e.At, e.By, string(e.Data))
	return err
}

// Care gives a patient's care record, oldest first.
func (s *Service) Care(ctx context.Context, patient string) (CareView, error) {
	if _, err := s.patient(ctx, s.db, patient); err != nil {
		return CareView{}, err
	}
	v := CareView{Patient: patient, Allergies: AllergyState{Allergies: Allergies{Status: AllergiesUnknown}}, Entries: []CareEntry{}, Children: []Child{}}
	rows, err := s.db.QueryContext(ctx, `SELECT type, department, at, by, data FROM care_entries WHERE patient = ? ORDER BY at, id LIMIT 1000`, patient)
	if err != nil {
		return v, err
	}
	for rows.Next() {
		var e CareEntry
		var raw string
		if err := rows.Scan(&e.Type, &e.Department, &e.At, &e.By, &raw); err != nil {
			rows.Close()
			return v, err
		}
		var d careData
		if err := json.Unmarshal([]byte(raw), &d); err != nil {
			rows.Close()
			return v, err
		}
		e.Arrival, e.Medicine, e.Birth = d.ArrivalIn, d.Medicine, d.Children
		if e.Arrival != nil {
			v.Allergies = AllergyState{Allergies: e.Arrival.Allergies, By: e.By, At: e.At}
		}
		v.Entries = append(v.Entries, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return v, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT mother FROM newborns WHERE child = ?`, patient).Scan(&v.Mother); err != nil && err != sql.ErrNoRows {
		return v, err
	}
	kids, err := s.db.QueryContext(ctx, `SELECT child, born_at, sex, weight_grams FROM newborns WHERE mother = ? ORDER BY born_at, child`, patient)
	if err != nil {
		return v, err
	}
	defer kids.Close()
	for kids.Next() {
		var c Child
		if err := kids.Scan(&c.Patient, &c.BornAt, &c.Sex, &c.WeightGrams); err != nil {
			return v, err
		}
		v.Children = append(v.Children, c)
	}
	return v, kids.Err()
}

// allergySummary is shown beside a patient's name, for example on a request.
func (s *Service) allergySummary(ctx context.Context, patient string) (Allergies, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT data FROM care_entries WHERE patient = ? AND type = ? ORDER BY at DESC, id DESC LIMIT 1`,
		patient, careVitals).Scan(&raw)
	if err == sql.ErrNoRows {
		return Allergies{Status: AllergiesUnknown}, nil
	}
	if err != nil {
		return Allergies{}, err
	}
	var d careData
	if err := json.Unmarshal([]byte(raw), &d); err != nil || d.ArrivalIn == nil {
		return Allergies{}, err
	}
	return d.Allergies, nil
}

// --- HTTP ---

func (s *Service) careRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/patients/{id}/care", s.staff.Require(staff.ReadClinical, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v, err := s.Care(r.Context(), r.PathValue("id"))
		if err == nil {
			err = s.viewed(r, r.PathValue("id"), "care")
		}
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, v)
	})))
	mux.Handle("POST /api/patients/{id}/care", s.staff.Require(staff.WriteCare, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Kind string `json:"kind"` // arrival, medicine, birth
			ArrivalIn
			Medicine string    `json:"medicine"`
			Quantity int       `json:"quantity"`
			Children []BirthIn `json:"children"`
		}
		if !read(w, r, &in) {
			return
		}
		p, _ := staff.Signed(r.Context())
		id := r.PathValue("id")
		right := staff.WriteCare
		if in.Kind == "medicine" {
			right = staff.GiveMedicine
		}
		dept, ok := s.where(p, right, "")
		if !ok {
			s.deny(w, r, p, right)
			return
		}
		var got any
		var err error
		switch in.Kind {
		case "arrival":
			got, err = s.Arrival(r.Context(), p.ID, id, dept, in.ArrivalIn)
		case "medicine":
			got, err = s.Take(r.Context(), p.ID, id, dept, in.Medicine, in.Quantity)
		case "birth":
			got, err = s.Birth(r.Context(), p.ID, id, dept, in.Children)
		default:
			err = invalid("kind is arrival, medicine or birth")
		}
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	})))
}
