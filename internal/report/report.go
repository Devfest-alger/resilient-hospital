// Package report builds the resilience report of one scenario run (#123):
// what was cut, what kept working, what waited, recovery time, lost and
// duplicated entries, leader change time, each compared with the targets
// of spec.md section 9. Every number comes from the simulator's action log,
// its event stream or its agreed-list check; what none of them shows is
// reported "not measured" and never meets its target.
package report

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/scenario"
)

// Target statuses. Not measured counts as not met.
const (
	StatusMet           = "met"
	StatusNotMet        = "not met"
	StatusNotMeasured   = "not measured"
	StatusNotApplicable = "not applicable"
)

// Limits from spec.md section 9.
const (
	unreachableWithin = 30 * time.Second // "Stopped hospital shown as unreachable (#9): within 30 s"
	leaderWithin      = 10 * time.Second // "New leader after the leader stops: ... 6 to 10 s in the demo"
)

// Report is one run's report. Times in milliseconds count from Started.
type Report struct {
	Scenario     string         `json:"scenario"`
	Result       string         `json:"result"`
	Started      time.Time      `json:"started"`
	Ended        time.Time      `json:"ended"`
	DurationMS   int64          `json:"duration_ms"`
	Summary      Summary        `json:"summary"`
	Targets      []Target       `json:"targets"`
	Cut          []Change       `json:"cut"`
	Repaired     []Change       `json:"repaired"`
	KeptWorking  []Kept         `json:"kept_working"`
	WentDown     []Outage       `json:"went_down"`
	Waited       []Wait         `json:"waited"`
	Recovery     Figure         `json:"recovery_ms"`
	Unreachable  []Detection    `json:"unreachable"`
	Leader       []LeaderChange `json:"leader_changes"`
	Duplicates   Figure         `json:"duplicates"`
	Lost         Figure         `json:"lost"`
	StillWaiting Figure         `json:"still_waiting"`
	Agreed       []AgreedRow    `json:"agreed_lists"`
	Counts       Counts         `json:"counts"`
	Notes        []string       `json:"notes"`
}

// Summary counts the targets. AllMet needs every applicable target met.
type Summary struct {
	Met           int  `json:"met"`
	NotMet        int  `json:"not_met"`
	NotMeasured   int  `json:"not_measured"`
	NotApplicable int  `json:"not_applicable"`
	AllMet        bool `json:"all_met"`
}

// Target is one row of spec.md section 9 against this run.
type Target struct {
	Spec     string `json:"spec"`
	Wanted   string `json:"wanted"`
	Measured string `json:"measured"`
	Status   string `json:"status"`
}

// Figure is a number, or why it could not be measured.
type Figure struct {
	Value       *int64 `json:"value"`
	NotMeasured string `json:"not_measured,omitempty"`
}

func measured(v int64) Figure       { return Figure{Value: &v} }
func notMeasured(why string) Figure { return Figure{NotMeasured: why} }

// Change is one action of the action log during the run.
type Change struct {
	AtMS   int64  `json:"at_ms"`
	Action string `json:"action"`
	Target string `json:"target"`
	Detail string `json:"detail"`
	Error  string `json:"error"`
}

// Kept is something healthy before the first cut and at every frame after.
type Kept struct {
	Thing string `json:"thing"`
	State string `json:"state"`
}

// Outage is something seen unhealthy after the first cut.
type Outage struct {
	Thing    string `json:"thing"`
	Seen     string `json:"seen"`
	DownAtMS int64  `json:"down_at_ms"`
	BackAtMS *int64 `json:"back_at_ms"` // nil: not back by the end
}

// Wait is a queue of messages from one hospital to another that was not
// empty during the run.
type Wait struct {
	From        string `json:"from"`
	To          string `json:"to"`
	Most        int64  `json:"most"`
	FirstAtMS   int64  `json:"first_at_ms"`
	DrainedAtMS *int64 `json:"drained_at_ms"` // nil: still waiting at the end
	AtEnd       int64  `json:"at_end"`
}

// Detection is how long after a hospital stopped another showed it unreachable.
type Detection struct {
	Observer string `json:"observer"`
	Stopped  string `json:"stopped"`
	After    Figure `json:"after_ms"`
}

// LeaderChange is how long after the leader stopped the others named one
// same new leader.
type LeaderChange struct {
	Old   string `json:"old"`
	New   string `json:"new"`
	After Figure `json:"after_ms"`
}

// AgreedRow is one gateway's agreed list, before and after. Nil: no answer.
type AgreedRow struct {
	Hospital   string `json:"hospital"`
	Before     *int64 `json:"entries_before"`
	After      *int64 `json:"entries_after"`
	Duplicates *int64 `json:"duplicates"`
	Missing    *int64 `json:"missing"`
	Lost       *int64 `json:"lost"`
	Error      string `json:"error"`
}

// Counts cross-check the sources.
type Counts struct {
	ActionsInLog  int    `json:"actions_in_log"`
	ActionsSent   int    `json:"actions_sent"`
	Match         bool   `json:"match"`
	AuditLines    int    `json:"audit_lines_on_stream"`
	Messages      int    `json:"message_lines_on_stream"`
	Refusals      int    `json:"refusal_lines_on_stream"`
	IgnoredEvents int    `json:"ignored_frames"`
	AuditDatabase string `json:"audit_database"`
}

const auditDatabase = "not measured: the simulator has no audit-record listing API (docs/simulator.md); " +
	"its audit-related log lines on the stream are not the complete audit database"

var (
	hospitalName = regexp.MustCompile(`^[A-Z]$`)
	nodeName     = regexp.MustCompile(`^[a-z]{1,32}$`)
	stateText    = regexp.MustCompile(`^[a-z][a-z ]{0,19}$`)
	valueText    = regexp.MustCompile(`^[A-Za-z0-9]{1,32}$`)
	countText    = regexp.MustCompile(`^[0-9]{1,9}$`)
	eventTypes   = map[string]bool{"node": true, "department": true, "reachability": true, "queue": true, "leader": true,
		"agreement": true, "message": true, "refusal": true, "audit": true, "log": true, "action": true}
)

// validEvent: only frames whose every field has the shape the simulator
// sends are used; the rest are counted and ignored.
func validEvent(e scenario.Event) bool {
	ok := func(re *regexp.Regexp, s string, required bool) bool {
		return s == "" && !required || re.MatchString(s)
	}
	if !eventTypes[e.Type] || e.Time.IsZero() || !ok(hospitalName, e.Hospital, false) || !ok(nodeName, e.Node, false) ||
		!ok(hospitalName, e.Peer, false) || !ok(stateText, e.State, false) || !ok(valueText, e.Value, false) {
		return false
	}
	switch e.Type {
	case "node", "department":
		return ok(hospitalName, e.Hospital, true) && ok(nodeName, e.Node, true) && e.State != ""
	case "reachability":
		return ok(hospitalName, e.Hospital, true) && ok(hospitalName, e.Peer, true) && e.State != ""
	case "queue":
		return ok(hospitalName, e.Hospital, true) && ok(hospitalName, e.Peer, true) && countText.MatchString(e.Value)
	case "leader":
		return ok(hospitalName, e.Hospital, true) && (e.Value == "nobody" || hospitalName.MatchString(e.Value))
	}
	return true
}

func thing(e scenario.Event) string {
	switch e.Type {
	case "reachability", "queue":
		return e.Type + " " + e.Hospital + ">" + e.Peer
	case "node", "department":
		return e.Type + " " + e.Hospital + "/" + e.Node
	}
	return e.Type + " " + e.Hospital
}

func healthy(e scenario.Event) bool {
	if e.Type == "node" {
		return e.State == "running"
	}
	return e.State == "reachable"
}

// clean makes untrusted text safe to keep: valid UTF-8, no control or
// format characters (no line breaks, no direction overrides), bounded.
func clean(s string, max int) string {
	s = strings.ToValidUTF8(s, "?")
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n == max {
			b.WriteString("...")
			break
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == ' ' || r == ' ' || r == utf8.RuneError {
			r = ' '
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// stoppedHospital is the hospital an action takes off the network: a whole
// hospital stopped or deleted, or its gateway stopped or powered off.
func stoppedHospital(a Action) string {
	h, node, _ := strings.Cut(a.Target, "/")
	switch {
	case (a.Action == "stop" || a.Action == "delete") && node == "" && hospitalName.MatchString(h):
		return h
	case (a.Action == "stop" || a.Action == "power-cut") && node == config.Gateway:
		return h
	}
	return ""
}

func isRepair(a Action) bool {
	return a.Action == "start" || a.Action == "restore" || a.Action == "delay" && a.Detail == "0ms"
}

// timeline is the valid frames, by time, ties kept in received order.
type timeline []scenario.Event

// at is the latest frame of thing key at or before t.
func (tl timeline) at(key string, t time.Time) (scenario.Event, bool) {
	var got scenario.Event
	found := false
	for _, e := range tl {
		if e.Time.After(t) {
			break
		}
		if thing(e) == key {
			got, found = e, true
		}
	}
	return got, found
}

// Build makes the report of one run from what the runner recorded and the
// simulator's action log. It reads no clock: the same input gives the same
// report.
func Build(name, result string, rec *scenario.Record, log []Action) *Report {
	start, end := rec.Started.UTC(), rec.Ended.UTC()
	ms := func(t time.Time) int64 { return t.Sub(start).Milliseconds() }
	r := &Report{
		Scenario: clean(name, 64), Result: clean(result, 400), Started: start, Ended: end, DurationMS: ms(end),
		Targets: []Target{}, Cut: []Change{}, Repaired: []Change{}, KeptWorking: []Kept{}, WentDown: []Outage{},
		Waited: []Wait{}, Unreachable: []Detection{}, Leader: []LeaderChange{}, Agreed: []AgreedRow{},
		Notes: []string{
			"Synthetic demo data only. Times are when the simulator observed a change: it asks each gateway every 5 s by default, so a time can be late by up to that interval.",
			"The run window is from the runner's start to its end; an action by another client in that window is counted too.",
		},
	}

	// The action log during the run.
	var acts []Action
	for _, a := range log {
		if !a.Time.Before(start) && !a.Time.After(end) {
			acts = append(acts, a)
		}
	}
	slices.SortStableFunc(acts, func(a, b Action) int { return a.Time.Compare(b.Time) })
	var breaks []Action
	firstBreak := start
	for _, a := range acts {
		c := Change{AtMS: ms(a.Time), Action: a.Action, Target: a.Target, Detail: clean(a.Detail, 200), Error: clean(a.Error, 300)}
		if isRepair(a) {
			r.Repaired = append(r.Repaired, c)
			continue
		}
		if len(breaks) == 0 {
			firstBreak = a.Time
		}
		breaks = append(breaks, a)
		r.Cut = append(r.Cut, c)
	}

	// The stream during the run.
	var tl timeline
	for _, e := range rec.Events {
		if !validEvent(e) {
			r.Counts.IgnoredEvents++
			continue
		}
		e.Time = e.Time.UTC()
		if e.Time.After(end) {
			continue
		}
		tl = append(tl, e)
	}
	slices.SortStableFunc(tl, func(a, b scenario.Event) int { return a.Time.Compare(b.Time) })
	complete := rec.EventsDropped == 0
	dropped := fmt.Sprintf("the run kept at most its bound of stream frames and dropped %d", rec.EventsDropped)
	if !complete {
		r.Notes = append(r.Notes, "Timings are not measured: "+dropped+".")
	}
	if r.Counts.IgnoredEvents > 0 {
		r.Notes = append(r.Notes, fmt.Sprintf("%d stream frames had a malformed field and were ignored.", r.Counts.IgnoredEvents))
	}

	r.states(tl, firstBreak, end, ms)
	r.recovery(acts, firstBreak, complete, dropped, ms)
	r.waited(tl, start, end, ms)
	r.detections(breaks, tl, rec.Hospitals, end, complete, dropped)
	r.Targets = append(r.Targets, Target{
		Spec: "Message visible on the other hospital (#24)", Wanted: "within 5 s", Status: StatusNotMeasured,
		Measured: "not measured: no scenario step sends a message, and the stream's message log lines carry no id to pair a send with its arrival",
	})
	r.agreed(rec)
	r.stillWaiting(tl, rec.Hospitals, end)
	r.leaders(breaks, tl, rec.Hospitals, end, complete, dropped)

	for _, e := range tl {
		if e.Time.Before(start) {
			continue
		}
		switch e.Type {
		case "audit":
			r.Counts.AuditLines++
		case "message":
			r.Counts.Messages++
		case "refusal":
			r.Counts.Refusals++
		}
	}
	r.Counts.ActionsInLog, r.Counts.ActionsSent = len(acts), len(rec.Actions)
	r.Counts.Match = r.Counts.ActionsInLog == r.Counts.ActionsSent
	r.Counts.AuditDatabase = auditDatabase
	if !r.Counts.Match {
		r.Notes = append(r.Notes, fmt.Sprintf("The action log holds %d actions in the run window but the runner sent %d: another client acted, or the simulator refused an action before running it.",
			r.Counts.ActionsInLog, r.Counts.ActionsSent))
	}

	for _, t := range r.Targets {
		switch t.Status {
		case StatusMet:
			r.Summary.Met++
		case StatusNotMet:
			r.Summary.NotMet++
		case StatusNotMeasured:
			r.Summary.NotMeasured++
		default:
			r.Summary.NotApplicable++
		}
	}
	r.Summary.AllMet = r.Summary.Met > 0 && r.Summary.NotMet == 0 && r.Summary.NotMeasured == 0
	return r
}

// states sorts every node, department and reachability into kept working
// or went down, from the first cut to the end.
func (r *Report) states(tl timeline, firstBreak, end time.Time, ms func(time.Time) int64) {
	byThing := map[string][]scenario.Event{}
	for _, e := range tl {
		if e.Type == "node" || e.Type == "department" || e.Type == "reachability" {
			byThing[thing(e)] = append(byThing[thing(e)], e)
		}
	}
	keys := make([]string, 0, len(byThing))
	for k := range byThing {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		var before *scenario.Event
		var down *scenario.Event
		var back *int64
		for i, e := range byThing[k] {
			if !e.Time.After(firstBreak) {
				before = &byThing[k][i]
				continue
			}
			switch {
			case !healthy(e):
				if down == nil {
					down = &byThing[k][i]
				}
				back = nil
			case down != nil && back == nil:
				v := ms(e.Time)
				back = &v
			}
		}
		switch {
		case down != nil:
			r.WentDown = append(r.WentDown, Outage{Thing: k, Seen: down.State, DownAtMS: ms(down.Time), BackAtMS: back})
		case before != nil && healthy(*before):
			r.KeptWorking = append(r.KeptWorking, Kept{Thing: k, State: before.State})
		}
	}
}

func (r *Report) recovery(acts []Action, firstBreak time.Time, complete bool, dropped string, ms func(time.Time) int64) {
	var repair *Action
	for i, a := range acts {
		if isRepair(a) && !a.Time.Before(firstBreak) {
			repair = &acts[i]
			break
		}
	}
	switch {
	case !complete:
		r.Recovery = notMeasured(dropped)
		return
	case repair == nil:
		r.Recovery = notMeasured("no repair action (start or restore) in this run")
		return
	case len(r.WentDown) == 0:
		r.Recovery = notMeasured("nothing was seen going down")
		return
	}
	last := int64(0)
	for _, o := range r.WentDown {
		if o.BackAtMS == nil {
			r.Recovery = notMeasured(o.Thing + " was not back by the end of the run")
			return
		}
		last = max(last, *o.BackAtMS)
	}
	r.Recovery = measured(max(0, last-ms(repair.Time)))
}

func (r *Report) waited(tl timeline, start, end time.Time, ms func(time.Time) int64) {
	pairs := map[string][]scenario.Event{}
	for _, e := range tl {
		if e.Type == "queue" {
			pairs[e.Hospital+">"+e.Peer] = append(pairs[e.Hospital+">"+e.Peer], e)
		}
	}
	keys := make([]string, 0, len(pairs))
	for k := range pairs {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		var w *Wait
		for _, e := range pairs[k] {
			n, _ := strconv.ParseInt(e.Value, 10, 64)
			if e.Time.Before(start) {
				if n == 0 {
					continue
				}
				e.Time = start // waiting since before the run
			}
			if n > 0 {
				if w == nil {
					w = &Wait{From: e.Hospital, To: e.Peer, FirstAtMS: ms(e.Time)}
				}
				w.Most = max(w.Most, n)
				w.DrainedAtMS = nil
			} else if w != nil && w.DrainedAtMS == nil {
				v := ms(e.Time)
				w.DrainedAtMS = &v
			}
			if w != nil {
				w.AtEnd = n
			}
		}
		if w != nil {
			r.Waited = append(r.Waited, *w)
		}
	}
}

func seconds(ms int64) string { return fmt.Sprintf("%d.%03d s", ms/1000, ms%1000) }

func (r *Report) detections(breaks []Action, tl timeline, hospitals []string, end time.Time, complete bool, dropped string) {
	const spec = "Stopped hospital shown as unreachable (#9)"
	any := false
	for _, a := range breaks {
		x := stoppedHospital(a)
		if x == "" {
			continue
		}
		any = true
		for _, o := range hospitals {
			if o == x {
				continue
			}
			d := Detection{Observer: o, Stopped: x}
			key := "reachability " + o + ">" + x
			if prev, ok := tl.at(key, a.Time); !complete {
				d.After = notMeasured(dropped)
			} else if ok && prev.State == "unreachable" {
				d.After = notMeasured(o + " already showed " + x + " unreachable before the stop")
			} else {
				d.After = notMeasured(o + " did not show " + x + " unreachable before the run ended")
				for _, e := range tl {
					if e.Time.After(a.Time) && thing(e) == key && e.State == "unreachable" {
						d.After = measured(e.Time.Sub(a.Time).Milliseconds())
						break
					}
				}
			}
			r.Unreachable = append(r.Unreachable, d)
			t := Target{Spec: spec, Wanted: "within 30 s"}
			switch {
			case d.After.Value == nil:
				t.Status, t.Measured = StatusNotMeasured, o+" saw "+x+": not measured: "+d.After.NotMeasured
			case *d.After.Value <= unreachableWithin.Milliseconds():
				t.Status, t.Measured = StatusMet, o+" saw "+x+" unreachable after "+seconds(*d.After.Value)
			default:
				t.Status, t.Measured = StatusNotMet, o+" saw "+x+" unreachable after "+seconds(*d.After.Value)
			}
			r.Targets = append(r.Targets, t)
		}
	}
	if !any {
		r.Targets = append(r.Targets, Target{Spec: spec, Wanted: "within 30 s", Status: StatusNotApplicable,
			Measured: "no hospital or gateway was stopped in this run"})
	}
}

// leaderAt is the one leader every hospital that names one names at t.
func leaderAt(tl timeline, hospitals []string, t time.Time, except string) string {
	got := ""
	for _, h := range hospitals {
		if h == except {
			continue
		}
		e, ok := tl.at("leader "+h, t)
		if !ok {
			if except != "" {
				return "" // after the stop, every other hospital must name it
			}
			continue
		}
		if e.Value == "nobody" || got != "" && e.Value != got {
			return ""
		}
		got = e.Value
	}
	return got
}

func (r *Report) leaders(breaks []Action, tl timeline, hospitals []string, end time.Time, complete bool, dropped string) {
	const spec = "New leader after the leader stops (#39)"
	const wanted = "6 to 10 s in the demo: met at 10 s or less"
	any := false
	for _, a := range breaks {
		x := stoppedHospital(a)
		if x == "" {
			continue
		}
		any = true
		t := Target{Spec: spec, Wanted: wanted}
		old := leaderAt(tl, hospitals, a.Time, "")
		switch {
		case !complete:
			r.Leader = append(r.Leader, LeaderChange{Old: old, After: notMeasured(dropped)})
			t.Status, t.Measured = StatusNotMeasured, x+" stopped: not measured: "+dropped
		case old == "":
			lc := LeaderChange{After: notMeasured("the stream named no single leader before " + x + " stopped")}
			r.Leader = append(r.Leader, lc)
			t.Status, t.Measured = StatusNotMeasured, x+" stopped: not measured: "+lc.After.NotMeasured
		case old != x:
			t.Status, t.Measured = StatusNotApplicable, x+" stopped, but the leader was "+old
		default:
			lc := LeaderChange{Old: old, After: notMeasured("the other hospitals did not name one new leader before the run ended")}
			for _, e := range tl {
				if e.Type != "leader" || !e.Time.After(a.Time) {
					continue
				}
				if n := leaderAt(tl, hospitals, e.Time, x); n != "" && n != x {
					lc.New, lc.After = n, measured(e.Time.Sub(a.Time).Milliseconds())
					break
				}
			}
			r.Leader = append(r.Leader, lc)
			switch {
			case lc.After.Value == nil:
				t.Status, t.Measured = StatusNotMeasured, old+" stopped: not measured: "+lc.After.NotMeasured
			case *lc.After.Value <= leaderWithin.Milliseconds():
				t.Status, t.Measured = StatusMet, old+" stopped: new leader "+lc.New+" after "+seconds(*lc.After.Value)
			default:
				t.Status, t.Measured = StatusNotMet, old+" stopped: new leader "+lc.New+" after "+seconds(*lc.After.Value)
			}
		}
		r.Targets = append(r.Targets, t)
	}
	if !any {
		r.Targets = append(r.Targets, Target{Spec: spec, Wanted: wanted, Status: StatusNotApplicable,
			Measured: "no hospital or gateway was stopped in this run"})
	}
}

func i64(n int) *int64 { v := int64(n); return &v }

// agreed reads the agreed lists of every gateway (their databases, through
// "hospital agree list"), before and after.
func (r *Report) agreed(rec *scenario.Record) {
	var dupWhy, lostWhy string
	var dups, lost int64
	for _, h := range rec.Hospitals {
		row := AgreedRow{Hospital: h}
		b, bok := rec.Before.Hospitals[h]
		a, aok := rec.After.Hospitals[h]
		bok = bok && rec.Before.Err == "" && b.Error == ""
		aok = aok && rec.After.Err == "" && a.Error == ""
		if bok {
			row.Before = i64(b.Entries)
		}
		switch {
		case rec.After.Err != "":
			row.Error = "no answer after the run: " + clean(rec.After.Err, 200)
			dupWhy = cmp.Or(dupWhy, row.Error)
		case !aok:
			row.Error = "hospital " + h + " did not answer after the run"
			dupWhy = cmp.Or(dupWhy, row.Error)
		default:
			row.After, row.Duplicates = i64(a.Entries), i64(a.Duplicates)
			dups += int64(a.Duplicates)
			if a.Missing != nil {
				row.Missing = i64(*a.Missing)
			}
		}
		switch {
		case row.Error != "":
			lostWhy = cmp.Or(lostWhy, row.Error)
		case !bok:
			lostWhy = cmp.Or(lostWhy, "hospital "+h+"'s agreed list could not be read before the run")
		case row.Missing == nil:
			lostWhy = cmp.Or(lostWhy, "the simulator does not report missing entries for hospital "+h)
		default:
			l := max(*row.Missing, *row.Before-*row.After)
			row.Lost = &l
			lost += l
		}
		r.Agreed = append(r.Agreed, row)
	}
	if len(rec.Hospitals) == 0 {
		dupWhy, lostWhy = "the demo setup named no hospital", "the demo setup named no hospital"
	}
	r.Duplicates, r.Lost = measured(dups), measured(lost)
	if dupWhy != "" {
		r.Duplicates = notMeasured(dupWhy)
	}
	if lostWhy != "" {
		r.Lost = notMeasured(lostWhy)
	}
	r.Targets = append(r.Targets, zeroTarget("Duplicates after recovery", r.Duplicates), zeroTarget("Agreed entries lost after recovery", r.Lost))
}

func (r *Report) stillWaiting(tl timeline, hospitals []string, end time.Time) {
	var total int64
	why := ""
	for _, h := range hospitals {
		for _, p := range hospitals {
			if h == p {
				continue
			}
			e, ok := tl.at("queue "+h+">"+p, end)
			if !ok {
				why = cmp.Or(why, "no queue figure from "+h+" for "+p+" on the stream")
				continue
			}
			n, _ := strconv.ParseInt(e.Value, 10, 64)
			total += n
		}
	}
	r.StillWaiting = measured(total)
	if why != "" || len(hospitals) < 2 {
		r.StillWaiting = notMeasured(cmp.Or(why, "fewer than two hospitals"))
	}
	r.Targets = append(r.Targets, zeroTarget("Messages still waiting after recovery", r.StillWaiting))
}

// zeroTarget: spec.md section 9, "Duplicates and lost messages after recovery: 0".
func zeroTarget(spec string, f Figure) Target {
	t := Target{Spec: spec, Wanted: "0"}
	switch {
	case f.Value == nil:
		t.Status, t.Measured = StatusNotMeasured, "not measured: "+f.NotMeasured
	case *f.Value == 0:
		t.Status, t.Measured = StatusMet, "0"
	default:
		t.Status, t.Measured = StatusNotMet, strconv.FormatInt(*f.Value, 10)
	}
	return t
}
