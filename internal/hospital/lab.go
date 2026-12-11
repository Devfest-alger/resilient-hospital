package hospital

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

// labEntered keeps the values typed in the laboratory. It goes only to the
// laboratory (and the gateway's copy): the values reach the ward with the
// released step, after a second person verified them.
const labEntered = "lab.result_entered"

const maxValues = 30

var specimenNumber = regexp.MustCompile(`^[A-Za-z0-9-]{1,32}$`)

// Specimen is the label on the tube.
type Specimen struct {
	Number      string `json:"number"`
	CollectedAt string `json:"collected_at"` // RFC 3339
	Collector   string `json:"collector"`
}

// LabValue is one typed value. Nothing interprets it.
type LabValue struct {
	Test  string `json:"test"`
	Value string `json:"value"`
	Unit  string `json:"unit"`
}

// LabResult is a released result.
type LabResult struct {
	Values     []LabValue `json:"values"`
	EnteredBy  string     `json:"entered_by"`
	EnteredAt  string     `json:"entered_at"`
	VerifiedBy string     `json:"verified_by"`
	VerifiedAt string     `json:"verified_at"`
	// OnePerson: entered and verified by the same person, alone on duty.
	OnePerson       bool   `json:"verified_by_one_person"`
	OnePersonReason string `json:"one_person_reason,omitempty"`
}

// LabDraft is a result entered and not yet released.
type LabDraft struct {
	Values []LabValue `json:"values"`
	By     string     `json:"entered_by"`
	At     string     `json:"entered_at"`
}

// ResultView is what a person may read of a result.
type ResultView struct {
	Released *LabResult `json:"released"`
	Draft    *LabDraft  `json:"draft,omitempty"` // only for the laboratory
}

type labData struct {
	Department string     `json:"department"`
	Values     []LabValue `json:"values"`
}

func (sp Specimen) valid() bool {
	_, err := time.Parse(time.RFC3339, sp.CollectedAt)
	c, ok := cleanText(sp.Collector, 100)
	return specimenNumber.MatchString(sp.Number) && err == nil && ok && c != ""
}

func checkValues(values []LabValue) ([]LabValue, error) {
	if len(values) < 1 || len(values) > maxValues {
		return nil, invalid("one to %d values", maxValues)
	}
	out := make([]LabValue, len(values))
	for i, v := range values {
		var a, b, c bool
		v.Test, a = cleanText(v.Test, 100)
		v.Value, b = cleanText(v.Value, 100)
		v.Unit, c = cleanText(v.Unit, 30)
		if !a || !b || !c || v.Test == "" || v.Value == "" {
			return nil, invalid("each value has a test and a value")
		}
		out[i] = v
	}
	return out, nil
}

func (res LabResult) valid() bool {
	if _, err := checkValues(res.Values); err != nil || res.EnteredBy == "" || res.VerifiedBy == "" {
		return false
	}
	if res.OnePerson && res.OnePersonReason == "" {
		return false
	}
	// A second person, or one person alone who said why.
	return res.VerifiedBy != res.EnteredBy || res.OnePerson
}

// dataStep: a step that carries data, so it has its own call. A medicine
// request that names its medicine is dispensed through Dispense.
func dataStep(r Request, step string) bool {
	return (r.Kind == "lab" && slices.Contains([]string{"collected", "entered", "released"}, step)) ||
		(r.Kind == "medicine" && r.Medicine != "" && step == "dispensed")
}

// stepData checks the data a step carries: a specimen with collected, a
// verified result with released, and nothing with any other step.
func stepData(r Request, step string, d requestData) bool {
	switch {
	case r.Kind == "lab" && step == "collected":
		return d.Specimen != nil && d.Specimen.valid() && d.Result == nil && d.Dispensed == 0
	case r.Kind == "lab" && step == "released":
		return d.Result != nil && d.Result.valid() && d.Specimen == nil && d.Dispensed == 0
	case r.Kind == "medicine" && step == "dispensed" && r.Medicine != "":
		// Between one unit and what was asked.
		return d.Dispensed >= 1 && d.Dispensed <= r.Quantity && d.Specimen == nil && d.Result == nil
	default:
		return d.Specimen == nil && d.Result == nil && d.Dispensed == 0
	}
}

// rejectable: a lab specimen may be rejected until a result is entered.
func rejectable(r Request) bool {
	if r.Kind != "lab" {
		return false
	}
	steps := kinds["lab"].steps
	return r.State == Accepted || (r.State == InProgress && slices.Index(steps, r.Step) < slices.Index(steps, "entered"))
}

// Collected records the specimen.
func (s *Service) Collected(ctx context.Context, by, id string, sp Specimen) (Request, error) {
	sp.Collector, _ = cleanText(sp.Collector, 100)
	at, err := time.Parse(time.RFC3339, sp.CollectedAt)
	if !sp.valid() || err != nil || at.After(s.now().Add(5*time.Minute)) {
		return Request{}, invalid("a specimen has a number, a collection time not in the future, and a collector")
	}
	return s.work(ctx, by, id, reqStep, &requestData{Step: "collected", Specimen: &sp}, labOnly)
}

func labOnly(_ *sql.Tx, r Request) error {
	if r.Kind != "lab" {
		return invalid("not a laboratory request")
	}
	return nil
}

// EnterResult keeps the typed values inside the laboratory. The ward only
// learns that a result was entered.
func (s *Service) EnterResult(ctx context.Context, by, id string, values []LabValue) (Request, error) {
	values, err := checkValues(values)
	if err != nil {
		return Request{}, err
	}
	return s.work(ctx, by, id, reqStep, &requestData{Step: "entered"}, func(tx *sql.Tx, r Request) error {
		if err := labOnly(tx, r); err != nil {
			return err
		}
		return s.appendApply(ctx, tx, []string{"laboratory"}, by, labEntered, id, labData{Department: "laboratory", Values: values})
	})
}

// Release verifies the entered result and sends it to the ward. The person
// who entered it may not verify it, unless alone on duty with a reason; the
// result then says so.
func (s *Service) Release(ctx context.Context, by, id string, onePerson bool, reason string) (Request, error) {
	reason, ok := cleanText(reason, maxReason)
	if !ok {
		return Request{}, invalid("the reason is at most 1000 letters")
	}
	d := requestData{Step: "released"}
	return s.work(ctx, by, id, reqStep, &d, func(tx *sql.Tx, r Request) error {
		if err := labOnly(tx, r); err != nil {
			return err
		}
		draft, err := latestDraft(ctx, tx, id)
		if errors.Is(err, ErrNotFound) {
			return invalid("no result was entered")
		}
		if err != nil {
			return err
		}
		switch {
		case onePerson && reason == "":
			return invalid("releasing alone needs a reason")
		case draft.By == by && !onePerson:
			return invalid("the person who entered a result cannot verify it")
		}
		d.Result = &LabResult{Values: draft.Values, EnteredBy: draft.By, EnteredAt: draft.At,
			VerifiedBy: by, VerifiedAt: s.now().Format(time.RFC3339), OnePerson: onePerson}
		if onePerson {
			d.Result.OnePersonReason = reason
		}
		return nil
	})
}

func latestDraft(ctx context.Context, q querier, id string) (LabDraft, error) {
	var d LabDraft
	var raw string
	err := q.QueryRowContext(ctx, `SELECT data, by, at FROM lab_drafts WHERE request = ? ORDER BY at DESC, id DESC LIMIT 1`, id).Scan(&raw, &d.By, &d.At)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	if err != nil {
		return d, err
	}
	var ld labData
	if err := json.Unmarshal([]byte(raw), &ld); err != nil {
		return d, err
	}
	d.Values = ld.Values
	return d, nil
}

// applyLab keeps an entered result, only from the laboratory.
func applyLab(ctx context.Context, tx *sql.Tx, from []string, e feed.Event) error {
	if e.Type != labEntered {
		return invalid("unknown event %q", e.Type)
	}
	var d labData
	if err := strict(e.Data, &d); err != nil {
		return invalid("%v", err)
	}
	if d.Department != "laboratory" || !slices.Contains(from, d.Department) {
		return invalid("%v may not enter results", from)
	}
	if _, err := checkValues(d.Values); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO lab_drafts (id, request, data, at, by) VALUES (?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
		e.ID, e.Subject, string(e.Data), e.At, e.By)
	return err
}

// Result gives the released result, and the draft only to the laboratory.
func (s *Service) Result(ctx context.Context, id string, laboratory bool) (ResultView, error) {
	r, err := loadRequest(ctx, s.db, id)
	if err != nil {
		return ResultView{}, err
	}
	v := ResultView{Released: r.Result}
	if laboratory && r.Result == nil {
		d, err := latestDraft(ctx, s.db, id)
		if err == nil {
			v.Draft = &d
		} else if !errors.Is(err, ErrNotFound) {
			return v, err
		}
	}
	return v, nil
}

// --- HTTP ---

func (s *Service) labRoutes(mux *http.ServeMux) {
	// The person must work in the laboratory with this right.
	lab := func(a staff.Action, h func(w http.ResponseWriter, r *http.Request, p staff.Person)) http.Handler {
		return s.staff.Require(a, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, _ := staff.Signed(r.Context())
			if !p.CanIn(a, "laboratory") {
				s.deny(w, r, p, a)
				return
			}
			h(w, r, p)
		}))
	}
	mux.Handle("POST /api/requests/{id}/specimen", lab(staff.ReceiveSpecimen, func(w http.ResponseWriter, r *http.Request, p staff.Person) {
		var in Specimen
		if !read(w, r, &in) {
			return
		}
		got, err := s.Collected(r.Context(), p.ID, r.PathValue("id"), in)
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	}))
	mux.Handle("POST /api/requests/{id}/result", lab(staff.EnterResult, func(w http.ResponseWriter, r *http.Request, p staff.Person) {
		var in struct {
			Values []LabValue `json:"values"`
		}
		if !read(w, r, &in) {
			return
		}
		got, err := s.EnterResult(r.Context(), p.ID, r.PathValue("id"), in.Values)
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	}))
	mux.Handle("POST /api/requests/{id}/release", lab(staff.ReleaseResult, func(w http.ResponseWriter, r *http.Request, p staff.Person) {
		var in struct {
			OnePerson bool   `json:"one_person"`
			Reason    string `json:"reason"`
		}
		if !read(w, r, &in) {
			return
		}
		if !in.OnePerson && !p.CanIn(staff.VerifyResult, "laboratory") {
			s.deny(w, r, p, staff.VerifyResult)
			return
		}
		got, err := s.Release(r.Context(), p.ID, r.PathValue("id"), in.OnePerson, in.Reason)
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	}))
	mux.Handle("GET /api/requests/{id}/result", s.staff.Require(staff.ReadIdentity, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := staff.Signed(r.Context())
		req, err := loadRequest(r.Context(), s.db, r.PathValue("id"))
		if err != nil {
			s.fail(w, err)
			return
		}
		if !p.WorksIn(req.From) && !p.WorksIn(req.To) {
			s.deny(w, r, p, staff.ReadClinical)
			return
		}
		v, err := s.Result(r.Context(), req.ID, p.WorksIn("laboratory"))
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, v)
	})))
}
