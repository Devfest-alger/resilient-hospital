package access

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
)

// records is what A holds. The note must never leave in an emergency.
type records struct{ err error }

var aminaSummary = Summary{
	Allergies:  Items{true, []string{"penicillin"}},
	BloodGroup: "O-",
	Medicines:  Items{true, []string{"insulin"}},
	Conditions: Items{true, []string{"diabetes"}},
}

func (r records) EmergencySummary(_ context.Context, id string) (Summary, bool, error) {
	if id != amina {
		return Summary{}, false, r.err
	}
	return aminaSummary, true, r.err
}

func newEmergency(t *testing.T) (*Emergency, holder) {
	t.Helper()
	h := newHolder(t, rulesText)
	e, err := OpenEmergency(filepath.Join(t.TempDir(), "emergency.db"), h.Checker, records{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e, h
}

func urgent(requester string) EmergencyRequest {
	return EmergencyRequest{Requester: requester, FileID: amina, Who: "staff-017", Role: "doctor", Doctor: "Dr Invented", Reason: "unconscious"}
}

func alerts(t *testing.T, e *Emergency) []Alert {
	t.Helper()
	a, err := e.Alerts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestEmergencyWithAReason(t *testing.T) {
	e, h := newEmergency(t)
	got, err := e.Ask(ctx, urgent("D")) // D has no permission
	if err != nil || !got.Known || got.Summary.Allergies.Items[0] != "penicillin" || got.Summary.BloodGroup != "O-" {
		t.Fatalf("%+v, %v", got, err)
	}
	a := alerts(t, e)
	if len(a) != 1 || a[0].Hospital != "D" || a[0].FileID != amina || a[0].Doctor != "Dr Invented" || a[0].Reason != "unconscious" || !a[0].Due.Equal(now.Add(24*time.Hour)) {
		t.Fatalf("alerts = %+v", a)
	}
	want := line{"D/staff-017", amina, audit.Allowed, "unconscious", `["D"]`}
	if l := h.lines(t); len(l) != 1 || l[0] != want {
		t.Fatalf("log = %+v", l)
	}
	// It opens nothing else.
	if err := h.Read(ctx, ask("D", nil)); err != ErrDenied {
		t.Fatalf("the full file after an emergency: %v", err)
	}
}

func TestEmergencyRefused(t *testing.T) {
	e, h := newEmergency(t)
	for name, change := range map[string]func(*EmergencyRequest){
		"no reason":       func(r *EmergencyRequest) { r.Reason = "" },
		"blank reason":    func(r *EmergencyRequest) { r.Reason = " \t" },
		"no doctor":       func(r *EmergencyRequest) { r.Doctor = " " },
		"no staff number": func(r *EmergencyRequest) { r.Who = "" },
		"a clerk":         func(r *EmergencyRequest) { r.Role = "clerk" },
		"a pharmacy":      func(r *EmergencyRequest) { r.Requester = "PH" },
		"a laboratory":    func(r *EmergencyRequest) { r.Requester = "LAB" },
		"a stranger":      func(r *EmergencyRequest) { r.Requester = "Z" },
		"a bad file":      func(r *EmergencyRequest) { r.FileID = "../x" },
	} {
		before := len(h.lines(t))
		req := urgent("D")
		change(&req)
		got, err := e.Ask(ctx, req)
		if err != ErrDenied || got.Known || got.Summary.BloodGroup != "" {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
		if l := h.lines(t); len(l) != before+1 || l[before].decision != audit.Denied {
			t.Errorf("%s: not logged as denied", name)
		}
	}
	if a := alerts(t, e); len(a) != 0 {
		t.Errorf("refusals made alerts: %+v", a)
	}
}

// If this fails, the summary grew. Only these four may leave in an emergency.
func TestOnlyTheSummaryCanLeave(t *testing.T) {
	e, _ := newEmergency(t)
	got, err := e.Ask(ctx, urgent("D"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	var s map[string]any
	if json.Unmarshal(raw, &m) != nil || json.Unmarshal(m["summary"], &s) != nil {
		t.Fatal("not JSON")
	}
	var keys []string
	for k := range s {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if len(m) != 2 || !slices.Equal(keys, []string{"allergies", "blood_group", "conditions", "disputed", "medicines"}) {
		t.Fatalf("answer = %s", raw)
	}
}

func TestEmergencyLimit(t *testing.T) {
	e, h := newEmergency(t)
	nth := func(i int) EmergencyRequest {
		r := urgent("D")
		r.FileID = fmt.Sprintf("file-%d", i) // unknown files count too
		return r
	}
	for i := range EmergencyLimit {
		if _, err := e.Ask(ctx, nth(i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.Ask(ctx, nth(99)); err != ErrTooMany {
		t.Fatalf("over the limit: %v", err)
	}
	if l := h.lines(t); !strings.Contains(l[len(l)-1].reason, "too many") {
		t.Errorf("not logged: %+v", l[len(l)-1])
	}
	if _, err := e.Ask(ctx, nth(0)); err != nil {
		t.Errorf("asking again for the same patient: %v", err)
	}
	if _, err := e.Ask(ctx, urgent("B")); err != nil {
		t.Errorf("another hospital pays for D: %v", err)
	}
	if n := len(alerts(t, e)); n != EmergencyLimit+1 {
		t.Errorf("%d alerts", n)
	}
	h.now = func() time.Time { return now.Add(time.Hour) }
	if _, err := e.Ask(ctx, nth(99)); err != nil {
		t.Errorf("an hour later: %v", err)
	}
}

func TestEmergencyLimitTogether(t *testing.T) {
	e, _ := newEmergency(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	passed := 0
	for i := range 3 * EmergencyLimit {
		wg.Go(func() {
			r := urgent("D")
			r.FileID = fmt.Sprintf("file-%d", i)
			if _, err := e.Ask(ctx, r); err == nil {
				mu.Lock()
				passed++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if passed != EmergencyLimit {
		t.Fatalf("%d passed, the limit is %d", passed, EmergencyLimit)
	}
}

func TestReview(t *testing.T) {
	e, h := newEmergency(t)
	if _, err := e.Ask(ctx, urgent("D")); err != nil {
		t.Fatal(err)
	}
	id := alerts(t, e)[0].ID

	h.now = func() time.Time { return now.Add(24 * time.Hour) }
	if alerts(t, e)[0].Overdue {
		t.Error("late too early")
	}
	h.now = func() time.Time { return now.Add(24*time.Hour + time.Second) }
	if !alerts(t, e)[0].Overdue {
		t.Error("not late after 24 hours")
	}

	if e.Review(ctx, id, "", "doctor", true, "") == nil {
		t.Error("reviewed by nobody")
	}
	if e.Review(ctx, id, "staff-001", "doctor", false, " ") == nil {
		t.Error("not justified, without saying why")
	}
	log := h.audit
	h.audit = brokenLog{}
	if e.Review(ctx, id, "staff-001", "doctor", true, "") == nil || len(alerts(t, e)) != 1 {
		t.Error("reviewed without a log")
	}
	h.audit = log

	if err := e.Review(ctx, id, "staff-001", "doctor", false, "patient was awake"); err != nil {
		t.Fatal(err)
	}
	if l := h.lines(t); l[len(l)-1].who != "staff-001" || !strings.Contains(l[len(l)-1].reason, "not justified, asked by D: patient was awake") {
		t.Errorf("log = %+v", l)
	}
	if len(alerts(t, e)) != 0 {
		t.Error("still waiting")
	}
	if err := e.Review(ctx, id, "staff-002", "doctor", true, ""); err != ErrNoAlert {
		t.Errorf("reviewed twice: %v", err)
	}
}

func TestEmergencyNeedsItsAlertAndLog(t *testing.T) {
	e, h := newEmergency(t)
	log := h.audit
	h.audit = brokenLog{}
	if got, err := e.Ask(ctx, urgent("D")); err != ErrDenied || got.Known {
		t.Errorf("without a log: %+v, %v", got, err)
	}
	h.audit = log
	e.db.Close()
	if got, err := e.Ask(ctx, urgent("D")); err != ErrDenied || got.Known {
		t.Errorf("without an alert: %+v, %v", got, err)
	}
}

func TestRecordsUnreadable(t *testing.T) {
	e, _ := newEmergency(t)
	e.summaries = records{errors.New("disk")}
	if got, err := e.Ask(ctx, urgent("D")); err != ErrUnavailable || got.Known {
		t.Fatalf("%+v, %v", got, err)
	}
}

// A rule that fails while running must not open the emergency door either.
func TestEmergencyRuleWithAnError(t *testing.T) {
	e, h := newEmergency(t)
	r, err := loadRules([]byte("permit (principal, action, resource);\n" +
		`forbid (principal, action == Action::"read", resource) when { context.now + 9223372036854775807 > 0 };` + "\n" +
		`forbid (principal, action == Action::"emergency", resource) when { 9223372036854775807 + 1 > 0 };`))
	if err != nil {
		t.Fatal(err)
	}
	h.rules = r
	if _, err := e.Ask(ctx, urgent("D")); err != ErrDenied {
		t.Fatal(err)
	}
}

// --- what the doctor sees

func render(t *testing.T, r Result, lang string) string {
	t.Helper()
	var b strings.Builder
	if err := r.Show(&b, lang); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func threeHospitals(t *testing.T) *directory.List {
	t.Helper()
	l := members(t)
	if got := l.Hospitals(); !slices.Equal(got, []string{"A", "B", "C", "D"}) {
		t.Fatalf("hospitals = %v", got) // no pharmacy, laboratory or clinic
	}
	return l
}

func TestOneHospitalDoesNotAnswer(t *testing.T) {
	list := threeHospitals(t)
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		release := make(chan struct{})
		r, err := AskAll(ctx, list, func(_ context.Context, name string) (EmergencyAnswer, error) {
			switch name {
			case "A":
				return EmergencyAnswer{Known: true, Summary: aminaSummary}, nil
			case "C":
				<-release // hangs, and ignores the time limit
			}
			return EmergencyAnswer{}, nil
		})
		if err != nil || time.Since(start) != AnswerWithin {
			t.Fatalf("%v after %s", err, time.Since(start))
		}
		close(release)
		if r.Answered() != 3 || r.Hospitals[2].Status != Unanswered {
			t.Fatalf("%+v", r)
		}
		html := render(t, r, "fr")
		for _, want := range []string{"3 hôpitaux sur 4 ont répondu", "C: N&#39;A PAS RÉPONDU", "Des allergies peuvent manquer", "penicillin", "O-", "insulin", "diabetes"} {
			if !strings.Contains(html, want) {
				t.Errorf("not on the screen: %q\n%s", want, html)
			}
		}
		html = render(t, r, "ar")
		// Without its own direction, "O-" shows as "-O" in Arabic.
		for _, want := range []string{"3 من 4", "C: لم يجب", `dir="rtl"`, "penicillin", `<bdi dir="ltr">O-</bdi>`} {
			if !strings.Contains(html, want) {
				t.Errorf("not on the Arabic screen: %q", want)
			}
		}
	})
}

func TestEveryKindOfSilenceIsShown(t *testing.T) {
	r, err := AskAll(ctx, threeHospitals(t), func(_ context.Context, name string) (EmergencyAnswer, error) {
		return EmergencyAnswer{}, map[string]error{"A": errors.New("connection refused"), "B": ErrDenied, "C": ErrTooMany, "D": ErrUnavailable}[name]
	})
	if err != nil || r.Answered() != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	html := render(t, r, "fr")
	for _, want := range []string{"0 hôpitaux sur 4", "A: N&#39;A PAS", "B: a refusé", "C: limite", "D: N&#39;A PAS", "impossible"} {
		if !strings.Contains(html, want) {
			t.Errorf("not on the screen: %q\n%s", want, html)
		}
	}
	if _, err := AskAll(ctx, nil, nil); err == nil {
		t.Error("no list of members, and no error")
	}
}

// Nothing found, or nothing written, is never shown as "no allergies".
func TestNeverSaysNoAllergies(t *testing.T) {
	known := func(s Summary) HospitalAnswer { return HospitalAnswer{"A", Known, s} }
	for name, tt := range map[string]struct {
		r    Result
		want string
	}{
		"only holder silent": {Result{[]HospitalAnswer{{Hospital: "A", Status: Unanswered}, {Hospital: "B", Status: Unknown}}}, "impossible"},
		"nobody holds it":    {Result{[]HospitalAnswer{{Hospital: "A", Status: Unknown}}}, "rien n&#39;est connu"},
		"not recorded":       {Result{[]HospitalAnswer{known(Summary{})}}, "Non renseigné"},
		"empty list":         {Result{[]HospitalAnswer{known(Summary{Allergies: Items{Recorded: true}})}}, "Liste vide : à confirmer"},
		"disputed":           {Result{[]HospitalAnswer{known(Summary{Disputed: true})}}, "deux versions"},
		"unknown status":     {Result{[]HospitalAnswer{{Hospital: "A", Status: "?"}}}, "PAS RÉPONDU"},
	} {
		html := render(t, tt.r, "fr")
		if !strings.Contains(html, tt.want) {
			t.Errorf("%s: not on the screen: %q\n%s", name, tt.want, html)
		}
		low := strings.ToLower(html + render(t, tt.r, "ar"))
		for _, never := range []string{"aucune allergie", "pas d'allergie", "pas d&#39;allergie", "sans allergie", "لا توجد حساسية", "بدون حساسية"} {
			if strings.Contains(low, never) {
				t.Errorf("%s: says %q", name, never)
			}
		}
	}
}

func TestAnotherHospitalsTextRunsNothing(t *testing.T) {
	const attack = "<script>alert(1)</script>"
	s := Summary{Allergies: Items{true, []string{attack}}, BloodGroup: attack}
	html := render(t, Result{[]HospitalAnswer{{attack, Known, s}}}, "fr")
	if strings.Contains(html, "<script") || !strings.Contains(html, "&lt;script&gt;") {
		t.Fatal(html)
	}
	if (Result{}).Show(&strings.Builder{}, "xx") == nil {
		t.Error("an unknown language was accepted")
	}
}
