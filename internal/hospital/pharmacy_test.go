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

func pharmacyStock(t *testing.T, n *tnode, batch, expiry string, q int) {
	t.Helper()
	if _, err := n.Correct(context.Background(), "ph-1", "pharmacy", StockLine{Medicine: "amoxicillin-500", Batch: batch, Expiry: expiry}, q, "invented: delivery"); err != nil {
		t.Fatal(err)
	}
}

func medicineRequest(t *testing.T, n *tnode, q int) Request {
	t.Helper()
	p := patientOn(t, n)
	r, err := n.Send(context.Background(), "doctor-1", RequestIn{Patient: p, Kind: "medicine", From: "maternity", Priority: "normal",
		Reason: "invented", Medicine: "amoxicillin-500", Quantity: q})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func held(t *testing.T, n *tnode, loc string) int {
	t.Helper()
	s, err := n.Stock(context.Background(), loc)
	if err != nil {
		t.Fatal(err)
	}
	sum := 0
	for _, l := range s.Lines {
		sum += l.Quantity
	}
	return sum
}

// Done when: a request for 4 with stock 3 shows "3 of 4".
func TestARequestForFourWithThreeShowsThreeOfFour(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	pharmacyStock(t, n, "A1", "2099-01-01", 3)
	r := medicineRequest(t, n, 4)
	if r.Medicine != "amoxicillin-500" || r.Quantity != 4 {
		t.Fatalf("request %+v", r)
	}
	n.Act(ctx, "ph-1", r.ID, Accept, "", "")
	got, err := n.Dispense(ctx, "ph-1", r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Step != "dispensed" || got.Dispensed == nil || *got.Dispensed != 3 || got.Quantity != 4 {
		t.Fatalf("got step %s dispensed %v of %d", got.Step, got.Dispensed, got.Quantity)
	}
	if h := held(t, n, "pharmacy"); h != 0 {
		t.Errorf("pharmacy holds %d", h)
	}
	s, _ := n.Stock(ctx, "pharmacy")
	if len(s.Used) != 1 || s.Used[0].Used != 3 {
		t.Errorf("used %+v", s.Used)
	}
	// Nothing at all to give: refused, nothing written.
	q := medicineRequest(t, n, 2)
	n.Act(ctx, "ph-1", q.ID, Accept, "", "")
	if _, err := n.Dispense(ctx, "ph-1", q.ID); !errors.Is(err, ErrInvalid) {
		t.Errorf("dispensed nothing: %v", err)
	}
}

// Done when: the same request received twice lowers stock once.
func TestTheSameRequestReceivedTwiceLowersStockOnce(t *testing.T) {
	ctx := context.Background()
	maternity, ph, gateway := department(t, "maternity"), department(t, "pharmacy"), whole(t)
	pharmacyStock(t, ph, "A1", "2099-01-01", 10)
	r := medicineRequest(t, maternity, 4)
	copyEvents(t, maternity, ph)
	copyEvents(t, maternity, ph) // received twice
	ph.Act(ctx, "ph-1", r.ID, Accept, "", "")
	if _, err := ph.Dispense(ctx, "ph-1", r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := ph.Dispense(ctx, "ph-1", r.ID); !errors.Is(err, ErrInvalid) {
		t.Errorf("dispensed twice: %v", err)
	}
	if h := held(t, ph, "pharmacy"); h != 6 {
		t.Fatalf("pharmacy holds %d, want 6", h)
	}
	copyEvents(t, ph, gateway)
	copyEvents(t, ph, gateway) // the gateway receives the dispensing twice
	if h := held(t, gateway, "pharmacy"); h != 6 {
		t.Fatalf("the gateway counts %d, want 6", h)
	}
	copyFiltered(t, ph, maternity)
	if got, _ := maternity.Request(ctx, r.ID); got.Dispensed == nil || *got.Dispensed != 4 {
		t.Fatalf("maternity sees %+v", got.Dispensed)
	}
}

// Done when: stock never goes below zero, an expired batch is refused.
func TestExpiredPharmacyBatchesAreRefused(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	if _, err := n.Correct(ctx, "ph-1", "pharmacy", StockLine{Medicine: "amoxicillin-500", Batch: "OLD", Expiry: "2020-01-01"}, 5, "invented: delivery"); !errors.Is(err, ErrInvalid) {
		t.Errorf("an expired batch was taken into stock: %v", err)
	}
	pharmacyStock(t, n, "SOON", "2099-01-01", 2)
	pharmacyStock(t, n, "LATER", "2099-06-01", 5)
	// A batch that expired while on the shelf: written straight, as if from an old day.
	old := *n.clock
	*n.clock = old.AddDate(-10, 0, 0)
	pharmacyStock(t, n, "EXP", "2020-06-01", 9)
	*n.clock = old
	r := medicineRequest(t, n, 3)
	n.Act(ctx, "ph-1", r.ID, Accept, "", "")
	if _, err := n.Dispense(ctx, "ph-1", r.ID); err != nil {
		t.Fatal(err)
	}
	s, _ := n.Stock(ctx, "pharmacy")
	want := map[string]int{"EXP": 9, "SOON": 0, "LATER": 4}
	got := map[string]int{"SOON": 0}
	for _, l := range s.Lines {
		got[l.Batch] = l.Quantity
	}
	for b, q := range want {
		if got[b] != q {
			t.Errorf("batch %s holds %d, want %d (%+v)", b, got[b], q, s.Lines)
		}
	}
	// Refill: never more than the pharmacy holds, never below zero.
	if _, err := n.Refill(ctx, "ph-1", "maternity", "amoxicillin-500", 5); !errors.Is(err, ErrInvalid) {
		t.Errorf("refilled 5 of 4 usable: %v", err)
	}
	if h := held(t, n, "pharmacy"); h != 13 {
		t.Errorf("pharmacy holds %d after a refused refill", h)
	}
}

// Refilling moves stock; it creates none.
func TestRefillMovesStockFromThePharmacy(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	pharmacyStock(t, n, "A1", "2099-01-01", 10)
	if _, err := n.Refill(ctx, "ph-1", "maternity", "amoxicillin-500", 4); err != nil {
		t.Fatal(err)
	}
	if p, m := held(t, n, "pharmacy"), held(t, n, "maternity"); p != 6 || m != 4 {
		t.Fatalf("pharmacy %d, maternity %d", p, m)
	}
	for _, to := range []string{"pharmacy", "nowhere"} {
		if _, err := n.Refill(ctx, "ph-1", to, "amoxicillin-500", 1); !errors.Is(err, ErrInvalid) {
			t.Errorf("refill to %s: %v", to, err)
		}
	}
	if _, err := department(t, "maternity").Refill(ctx, "x", "surgery", "amoxicillin-500", 1); !errors.Is(err, ErrNotHere) {
		t.Errorf("maternity refilled: %v", err)
	}
}

// A dispensed step forged by another department, or claiming more than was
// asked, counts nowhere.
func TestAForgedDispensingIsIgnored(t *testing.T) {
	ctx := context.Background()
	maternity, ph, gateway := department(t, "maternity"), department(t, "pharmacy"), whole(t)
	r := medicineRequest(t, maternity, 4)
	copyEvents(t, maternity, ph)
	ph.Act(ctx, "ph-1", r.ID, Accept, "", "")
	write := func(n *tnode, dept string, q int) {
		raw, _ := json.Marshal(map[string]any{"department": dept, "step": "dispensed", "dispensed": q})
		if _, err := n.log.Write(ctx, feed.Draft{Type: "request.step", By: "x", To: []string{"pharmacy"}, Subject: r.ID, Data: raw}); err != nil {
			t.Fatal(err)
		}
	}
	write(maternity, "pharmacy", 4)
	write(ph, "pharmacy", 5)
	write(ph, "pharmacy", 0)
	copyEvents(t, maternity, gateway)
	copyEvents(t, ph, gateway)
	if got, _ := gateway.Request(ctx, r.ID); got.Dispensed != nil || got.Step == "dispensed" {
		t.Fatalf("a forged dispensing counted: %s %v", got.Step, got.Dispensed)
	}
}

func TestMedicineRequestRules(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	p := patientOn(t, n)
	for name, in := range map[string]RequestIn{
		"medicine without quantity": {Medicine: "amoxicillin-500"},
		"quantity without medicine": {Quantity: 2},
		"too many":                  {Medicine: "amoxicillin-500", Quantity: maxQuantity + 1},
		"odd name":                  {Medicine: "Amox 500;", Quantity: 1},
	} {
		in.Patient, in.Kind, in.From, in.Priority, in.Reason = p, "medicine", "maternity", "normal", "invented"
		if _, err := n.Send(ctx, "doctor-1", in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := n.Send(ctx, "doctor-1", RequestIn{Patient: p, Kind: "lab", From: "maternity", Priority: "normal", Reason: "invented", Medicine: "amoxicillin-500", Quantity: 1}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a lab request named a medicine: %v", err)
	}
	// A request naming a medicine is dispensed only through Dispense.
	r := medicineRequest(t, n, 1)
	n.Act(ctx, "ph-1", r.ID, Accept, "", "")
	if _, err := n.Act(ctx, "ph-1", r.ID, Step, "dispensed", ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("plain dispensed step: %v", err)
	}
	// One that names none still works as before.
	q := send1(t, n, RequestIn{Patient: p, Kind: "medicine", From: "maternity", Priority: "normal", Reason: "invented"})
	n.Act(ctx, "ph-1", q.ID, Accept, "", "")
	if _, err := n.Act(ctx, "ph-1", q.ID, Step, "dispensed", ""); err != nil {
		t.Errorf("plain request: %v", err)
	}
}

// The pharmacy sees the patient's allergies on the request.
func TestMedicineRequestsShowAllergies(t *testing.T) {
	n := whole(t)
	ctx := context.Background()
	r := medicineRequest(t, n, 1)
	if got, _ := n.Request(ctx, r.ID); got.Allergies == nil || got.Allergies.Status != AllergiesUnknown {
		t.Fatalf("allergies %+v", got.Allergies)
	}
	if _, err := n.Arrival(ctx, "midwife-1", r.Patient, "maternity", ArrivalIn{Reason: "invented", Urgency: "urgent",
		Allergies: Allergies{Status: AllergiesKnown, Items: []string{"penicillin"}}}); err != nil {
		t.Fatal(err)
	}
	box, _ := n.Box(ctx, "pharmacy", In)
	if len(box) != 1 || box[0].Allergies == nil || box[0].Allergies.Status != AllergiesKnown || box[0].Allergies.Items[0] != "penicillin" {
		t.Fatalf("box %+v", box)
	}
}

func TestHTTPPharmacy(t *testing.T) {
	n := whole(t)
	ph := signIn(t, n, "ph-1", staff.RoleIn{Role: "pharmacist", Department: "pharmacy"})
	doctor := signIn(t, n, "doctor-1", staff.RoleIn{Role: "doctor", Department: "maternity"})
	pharmacyStock(t, n, "A1", "2099-01-01", 10)
	p := patientOn(t, n)
	code, out := doctor.do("POST", "/api/requests", `{"patient":"`+p+`","kind":"medicine","priority":"normal","reason":"invented","medicine":"amoxicillin-500","quantity":4}`)
	if code != 200 {
		t.Fatalf("send: %d %s", code, out)
	}
	var env struct {
		Data Request `json:"data"`
	}
	json.Unmarshal([]byte(out), &env)
	id := env.Data.ID
	ph.do("POST", "/api/requests/"+id+"/accept", `{}`)
	if code, _ := doctor.do("POST", "/api/requests/"+id+"/dispense", `{}`); code != 403 {
		t.Errorf("a doctor dispenses: %d", code)
	}
	if code, out := ph.do("POST", "/api/requests/"+id+"/dispense", `{}`); code != 200 || !strings.Contains(out, `"dispensed":4`) {
		t.Fatalf("dispense: %d %s", code, out)
	}
	if code, _ := doctor.do("POST", "/api/stock/moves", `{"to":"maternity","medicine":"amoxicillin-500","quantity":2}`); code != 403 {
		t.Errorf("a doctor refills: %d", code)
	}
	if code, out := ph.do("POST", "/api/stock/moves", `{"to":"maternity","medicine":"amoxicillin-500","quantity":2}`); code != 200 {
		t.Fatalf("refill: %d %s", code, out)
	}
	if code, out := doctor.do("GET", "/api/stock?location=maternity", ""); code != 200 || !strings.Contains(out, `"quantity":2`) {
		t.Errorf("cupboard: %d %s", code, out)
	}
}
