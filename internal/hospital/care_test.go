package hospital

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

func intp(n int) *int { return &n }

func arrival(allergies Allergies) ArrivalIn {
	return ArrivalIn{Reason: "invented: bleeding after 38 weeks", Systolic: intp(90), Diastolic: intp(55), Pulse: intp(118), Urgency: "very_urgent", Allergies: allergies}
}

func TestArrivalOnOneRecordWithWhoAndWhen(t *testing.T) {
	n := department(t, "maternity")
	ctx := context.Background()
	p := patientOn(t, n)
	if _, err := n.Arrival(ctx, "midwife-1", p, "maternity", arrival(Allergies{Status: AllergiesKnown, Items: []string{"penicillin"}})); err != nil {
		t.Fatal(err)
	}
	c, err := n.Care(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Entries) != 1 {
		t.Fatalf("%d entries", len(c.Entries))
	}
	e := c.Entries[0]
	if e.By != "midwife-1" || e.At == "" || e.Department != "maternity" || e.Arrival == nil || *e.Arrival.Pulse != 118 {
		t.Fatalf("entry %+v", e)
	}
	if c.Allergies.Status != AllergiesKnown || c.Allergies.Items[0] != "penicillin" || c.Allergies.By != "midwife-1" {
		t.Fatalf("allergies %+v", c.Allergies)
	}
}

// "Allergies not known" differs from "no allergy".
func TestUnknownAllergiesDifferFromNone(t *testing.T) {
	n := department(t, "maternity")
	ctx := context.Background()
	p, q, r := patientOn(t, n), patientOn(t, n), patientOn(t, n)
	n.Arrival(ctx, "midwife-1", p, "maternity", arrival(Allergies{Status: AllergiesUnknown}))
	n.Arrival(ctx, "midwife-1", q, "maternity", arrival(Allergies{Status: AllergiesNone}))
	cp, _ := n.Care(ctx, p)
	cq, _ := n.Care(ctx, q)
	cr, _ := n.Care(ctx, r)
	if cp.Allergies.Status != AllergiesUnknown || cq.Allergies.Status != AllergiesNone || cr.Allergies.Status != AllergiesUnknown {
		t.Fatalf("got %q, %q, nothing recorded %q", cp.Allergies.Status, cq.Allergies.Status, cr.Allergies.Status)
	}
	for name, a := range map[string]Allergies{
		"no status":          {},
		"none with items":    {Status: AllergiesNone, Items: []string{"x"}},
		"known without item": {Status: AllergiesKnown},
		"unknown with items": {Status: AllergiesUnknown, Items: []string{"x"}},
	} {
		if _, err := n.Arrival(ctx, "midwife-1", p, "maternity", arrival(a)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestArrivalRules(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	p := patientOn(t, n)
	bad := func(f func(*ArrivalIn)) ArrivalIn { a := arrival(Allergies{Status: AllergiesNone}); f(&a); return a }
	for name, a := range map[string]ArrivalIn{
		"no reason":      bad(func(a *ArrivalIn) { a.Reason = "" }),
		"pulse of 900":   bad(func(a *ArrivalIn) { a.Pulse = intp(900) }),
		"pressure 0":     bad(func(a *ArrivalIn) { a.Systolic = intp(0) }),
		"low above high": bad(func(a *ArrivalIn) { a.Diastolic = intp(120) }),
		"odd urgency":    bad(func(a *ArrivalIn) { a.Urgency = "whenever" }),
	} {
		if _, err := n.Arrival(ctx, "midwife-1", p, "maternity", a); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := n.Arrival(ctx, "x", p, "pharmacy", arrival(Allergies{Status: AllergiesNone})); !errors.Is(err, ErrNotHere) {
		t.Errorf("the pharmacy records care: %v", err)
	}
	if _, err := n.Arrival(ctx, "x", "nobody", "maternity", arrival(Allergies{Status: AllergiesNone})); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown patient: %v", err)
	}
	// Values are optional: a midwife writes what she has.
	if _, err := n.Arrival(ctx, "midwife-1", p, "maternity", ArrivalIn{Reason: "invented", Urgency: "urgent", Allergies: Allergies{Status: AllergiesUnknown}}); err != nil {
		t.Errorf("without vital signs: %v", err)
	}
}

func stock(t *testing.T, n *tnode, loc, med string) int {
	t.Helper()
	s, err := n.Stock(context.Background(), loc)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, l := range s.Lines {
		if l.Medicine == med {
			total += l.Quantity
		}
	}
	return total
}

func TestTakingFromTheCupboardNeverGoesBelowZero(t *testing.T) {
	n := department(t, "maternity")
	ctx := context.Background()
	p := patientOn(t, n)
	if _, err := n.Correct(ctx, "midwife-1", "maternity", StockLine{Medicine: "oxytocin-5iu", Batch: "B1", Expiry: "2099-01-01"}, 3, "invented: first count"); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Take(ctx, "midwife-1", p, "maternity", "oxytocin-5iu", 2); err != nil {
		t.Fatal(err)
	}
	if got := stock(t, n, "maternity", "oxytocin-5iu"); got != 1 {
		t.Fatalf("count %d, want 1", got)
	}
	if _, err := n.Take(ctx, "midwife-1", p, "maternity", "oxytocin-5iu", 2); !errors.Is(err, ErrInvalid) {
		t.Fatalf("took 2 of 1: %v", err)
	}
	if _, err := n.Correct(ctx, "midwife-1", "maternity", StockLine{Medicine: "oxytocin-5iu", Batch: "B1", Expiry: "2099-01-01"}, -2, "invented"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("corrected below zero: %v", err)
	}
	if _, err := n.Correct(ctx, "midwife-1", "maternity", StockLine{Medicine: "oxytocin-5iu", Batch: "B1", Expiry: "2099-01-01"}, -1, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("corrected with no reason: %v", err)
	}
	if got := stock(t, n, "maternity", "oxytocin-5iu"); got != 1 {
		t.Fatalf("count %d after refusals, want 1", got)
	}
	c, _ := n.Care(ctx, p)
	if len(c.Entries) != 1 || c.Entries[0].Medicine == nil || c.Entries[0].Medicine.Quantity != 2 {
		t.Fatalf("the record does not show the 2 units: %+v", c.Entries)
	}
}

func TestExpiredBatchesAreNotTaken(t *testing.T) {
	n := department(t, "maternity")
	ctx := context.Background()
	p := patientOn(t, n)
	n.Correct(ctx, "midwife-1", "maternity", StockLine{Medicine: "oxytocin-5iu", Batch: "OLD", Expiry: "2001-01-01"}, 5, "invented")
	n.Correct(ctx, "midwife-1", "maternity", StockLine{Medicine: "oxytocin-5iu", Batch: "LATE", Expiry: "2099-06-01"}, 1, "invented")
	n.Correct(ctx, "midwife-1", "maternity", StockLine{Medicine: "oxytocin-5iu", Batch: "SOON", Expiry: "2098-01-01"}, 1, "invented")
	if _, err := n.Take(ctx, "midwife-1", p, "maternity", "oxytocin-5iu", 3); !errors.Is(err, ErrInvalid) {
		t.Fatalf("took from an expired batch: %v", err)
	}
	given, err := n.Take(ctx, "midwife-1", p, "maternity", "oxytocin-5iu", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(given.Batches) != 1 || given.Batches[0].Batch != "SOON" {
		t.Fatalf("not the batch expiring first: %+v", given.Batches)
	}
}

// Only the owner changes its stock, wherever the event comes from.
func TestOnlyTheOwnerChangesItsStock(t *testing.T) {
	ctx := context.Background()
	maternity, surgery, gateway := department(t, "maternity"), department(t, "surgery"), whole(t)
	maternity.Correct(ctx, "midwife-1", "maternity", StockLine{Medicine: "oxytocin-5iu", Batch: "B1", Expiry: "2099-01-01"}, 3, "invented")
	if _, err := surgery.Correct(ctx, "x", "maternity", StockLine{Medicine: "oxytocin-5iu", Batch: "B1", Expiry: "2099-01-01"}, 10, "x"); !errors.Is(err, ErrNotHere) {
		t.Fatalf("surgery corrected maternity's cupboard: %v", err)
	}
	for _, claim := range []string{"surgery", "maternity"} {
		raw, _ := json.Marshal(map[string]any{"department": claim, "from": "maternity", "medicine": "oxytocin-5iu", "batch": "B1", "expiry": "2099-01-01", "quantity": 3})
		if _, err := surgery.log.Write(ctx, feed.Draft{Type: "stock.moved", By: "x", To: []string{"maternity"}, Subject: "oxytocin-5iu", Data: raw}); err != nil {
			t.Fatal(err)
		}
		raw, _ = json.Marshal(map[string]any{"department": claim, "location": "maternity", "medicine": "oxytocin-5iu", "batch": "B1", "expiry": "2099-01-01", "delta": 50, "reason": "x"})
		if _, err := surgery.log.Write(ctx, feed.Draft{Type: "stock.corrected", By: "x", To: []string{"maternity"}, Subject: "oxytocin-5iu", Data: raw}); err != nil {
			t.Fatal(err)
		}
	}
	copyEvents(t, maternity, gateway)
	copyEvents(t, surgery, gateway)
	copyEvents(t, maternity, gateway) // twice changes nothing
	if got := stock(t, gateway, "maternity", "oxytocin-5iu"); got != 3 {
		t.Fatalf("the gateway counts %d, want 3", got)
	}
}

// M2-02: a birth makes newborn patients linked to the mother. Twins make two.
func TestTwinsAreTwoNewbornsLinkedToTheMother(t *testing.T) {
	n := department(t, "maternity")
	ctx := context.Background()
	mother := patientOn(t, n)
	kids, err := n.Birth(ctx, "midwife-1", mother, "maternity", []BirthIn{
		{BornAt: "2026-12-01T01:40:00+01:00", Sex: "F", WeightGrams: 2900},
		{BornAt: "2026-12-01T01:52:00+01:00", Sex: "M", WeightGrams: 2650},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(kids) != 2 {
		t.Fatalf("%d newborns", len(kids))
	}
	for _, k := range kids {
		p, err := n.Get(ctx, k)
		if err != nil {
			t.Fatal(err)
		}
		if p.BirthDate != "2026-12-01" || p.Confirmed {
			t.Errorf("newborn %+v", p.Patient)
		}
		c, _ := n.Care(ctx, k)
		if c.Mother != mother {
			t.Errorf("%s has mother %q", k, c.Mother)
		}
	}
	c, _ := n.Care(ctx, mother)
	if len(c.Children) != 2 || c.Children[1].WeightGrams != 2650 {
		t.Fatalf("children %+v", c.Children)
	}
	for name, b := range map[string]BirthIn{
		"no weight":  {BornAt: "2026-12-01T01:40:00+01:00", Sex: "F"},
		"bad time":   {BornAt: "tonight", Sex: "F", WeightGrams: 3000},
		"odd sex":    {BornAt: "2026-12-01T01:40:00+01:00", Sex: "Q", WeightGrams: 3000},
		"20 kg baby": {BornAt: "2026-12-01T01:40:00+01:00", Sex: "F", WeightGrams: 20000},
	} {
		if _, err := n.Birth(ctx, "midwife-1", mother, "maternity", []BirthIn{b}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	sur := department(t, "surgery")
	copyEvents(t, n, sur) // the mother is known in surgery too
	if _, err := sur.Birth(ctx, "x", mother, "surgery", []BirthIn{{BornAt: "2026-12-01T01:40:00+01:00", Sex: "F", WeightGrams: 3000}}); !errors.Is(err, ErrNotHere) {
		t.Errorf("surgery recorded a birth: %v", err)
	}
}

func TestHTTPCareAndCupboard(t *testing.T) {
	n := whole(t)
	midwife := signIn(t, n, "midwife-1", staff.RoleIn{Role: "nurse", Department: "maternity"})
	pharmacist := signIn(t, n, "pharma-1", staff.RoleIn{Role: "pharmacist", Department: "pharmacy"})
	clerk := signIn(t, n, "clerk-1", staff.RoleIn{Role: "admission_clerk", Department: "admission"})
	p := patientOn(t, n)
	body := `{"kind":"arrival","reason":"invented","pulse":118,"urgency":"very_urgent","allergies":{"status":"unknown"}}`
	if code, _ := pharmacist.do("POST", "/api/patients/"+p+"/care", body); code != 403 {
		t.Errorf("pharmacist records care: %d", code)
	}
	if code, out := midwife.do("POST", "/api/patients/"+p+"/care", body); code != 200 {
		t.Fatalf("midwife records the arrival: %d %s", code, out)
	}
	if code, _ := clerk.do("GET", "/api/patients/"+p+"/care", ""); code != 403 {
		t.Errorf("a clerk reads clinical data: %d", code)
	}
	if code, out := midwife.do("GET", "/api/patients/"+p+"/care", ""); code != 200 || !strings.Contains(out, `"status":"unknown"`) {
		t.Errorf("midwife reads care: %d %s", code, out)
	}
	if code, _ := midwife.do("POST", "/api/stock/corrections", `{"location":"maternity","medicine":"oxytocin-5iu","batch":"B1","expiry":"2099-01-01","delta":3,"reason":"invented"}`); code != 200 {
		t.Fatalf("midwife counts the cupboard: %d", code)
	}
	if code, _ := midwife.do("POST", "/api/stock/corrections", `{"location":"pharmacy","medicine":"oxytocin-5iu","batch":"B1","expiry":"2099-01-01","delta":3,"reason":"x"}`); code != 403 {
		t.Errorf("midwife corrects the pharmacy: %d", code)
	}
	if code, out := midwife.do("POST", "/api/patients/"+p+"/care", `{"kind":"medicine","medicine":"oxytocin-5iu","quantity":2}`); code != 200 || !strings.Contains(out, `"quantity":2`) {
		t.Fatalf("midwife takes two: %d %s", code, out)
	}
	if code, out := pharmacist.do("GET", "/api/stock?location=maternity", ""); code != 200 || !strings.Contains(out, `"quantity":1`) || !strings.Contains(out, `"used":2`) {
		t.Errorf("the pharmacy sees what was used: %d %s", code, out)
	}
}
