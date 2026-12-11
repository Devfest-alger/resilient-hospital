package hospital

import (
	"context"
	"database/sql"
	"net/http"
	"slices"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

// Dispense gives a medicine request what the pharmacy can: the batches
// expiring first, never an expired one, at most what was asked. The stock
// moves and the dispensed step, with how much was given, are written in one
// transaction, so the ward sees "3 of 4" and the stock is lowered once.
func (s *Service) Dispense(ctx context.Context, by, id string) (Request, error) {
	d := requestData{Step: "dispensed"}
	return s.work(ctx, by, id, reqStep, &d, func(tx *sql.Tx, r Request) error {
		if r.Kind != "medicine" || r.Medicine == "" {
			return invalid("not a request naming a medicine")
		}
		if _, ok := next(r, reqStep, requestData{Step: "dispensed", Dispensed: 1}); !ok {
			return invalid("not possible from %s", r.State)
		}
		batches, err := s.allocate(ctx, tx, "pharmacy", r.Medicine, r.Quantity)
		if err != nil {
			return err
		}
		if total(batches) == 0 {
			return invalid("none usable in the pharmacy")
		}
		for _, b := range batches {
			if err := s.appendApply(ctx, tx, stockRecipients("pharmacy", r.From), by, stockMoved, r.Medicine,
				stockData{Department: "pharmacy", From: "pharmacy", Medicine: r.Medicine, Batch: b.Batch, Expiry: b.Expiry,
					Quantity: b.Quantity, Patient: r.Patient, Request: r.ID}); err != nil {
				return err
			}
		}
		d.Dispensed = total(batches)
		return nil
	})
}

// Refill moves pharmacy stock into a department's cupboard, the batches
// expiring first. It creates no stock, and refuses more than the pharmacy
// can give.
func (s *Service) Refill(ctx context.Context, by, to, medicine string, quantity int) ([]StockLine, error) {
	if !slices.Contains(s.here, "pharmacy") {
		return nil, ErrNotHere
	}
	if to == "pharmacy" || !slices.Contains(config.Departments, to) {
		return nil, invalid("refill another department")
	}
	if !medicineName.MatchString(medicine) || quantity < 1 || quantity > maxQuantity {
		return nil, invalid("a medicine and a quantity of 1 to %d", maxQuantity)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	batches, err := s.allocate(ctx, tx, "pharmacy", medicine, quantity)
	if err != nil {
		return nil, err
	}
	if total(batches) < quantity {
		return nil, invalid("only %d usable in the pharmacy", total(batches))
	}
	for _, b := range batches {
		if err := s.appendApply(ctx, tx, stockRecipients("pharmacy", to), by, stockMoved, medicine,
			stockData{Department: "pharmacy", From: "pharmacy", To: to, Medicine: medicine, Batch: b.Batch, Expiry: b.Expiry, Quantity: b.Quantity}); err != nil {
			return nil, err
		}
	}
	return batches, tx.Commit()
}

// --- HTTP ---

func (s *Service) pharmacyRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/requests/{id}/dispense", s.staff.Require(staff.Dispense, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := staff.Signed(r.Context())
		if !p.CanIn(staff.Dispense, "pharmacy") {
			s.deny(w, r, p, staff.Dispense)
			return
		}
		var in struct{}
		if !read(w, r, &in) {
			return
		}
		got, err := s.Dispense(r.Context(), p.ID, r.PathValue("id"))
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	})))
	mux.Handle("POST /api/stock/moves", s.staff.Require(staff.WriteStock, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := staff.Signed(r.Context())
		if !p.CanIn(staff.WriteStock, "pharmacy") {
			s.deny(w, r, p, staff.WriteStock)
			return
		}
		var in struct {
			To       string `json:"to"`
			Medicine string `json:"medicine"`
			Quantity int    `json:"quantity"`
		}
		if !read(w, r, &in) {
			return
		}
		got, err := s.Refill(r.Context(), p.ID, in.To, in.Medicine, in.Quantity)
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	})))
}
