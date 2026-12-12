package report

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/Devfest-alger/resilient-hospital/internal/scenario"
)

var t0 = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

func at(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }

func ip(n int) *int { return &n }

func lists(entries map[string]int, dup map[string]int, missing map[string]int) scenario.Agreed {
	a := scenario.Agreed{Hospitals: map[string]scenario.AgreedList{}, Same: true}
	for h, n := range entries {
		a.Hospitals[h] = scenario.AgreedList{Entries: n, Duplicates: dup[h], Missing: ip(missing[h])}
		a.Duplicates += dup[h]
	}
	return a
}

// outage is a synthetic hospital-outage run: B stops at +1 s and starts at
// +10 s. B leads before; C leads from +4 s.
func outage() (*scenario.Record, []Action) {
	ev := func(s float64, typ, h, node, peer, state, value string) scenario.Event {
		return scenario.Event{Time: at(s), Type: typ, Hospital: h, Node: node, Peer: peer, State: state, Value: value}
	}
	three := map[string]int{"A": 2, "B": 2, "C": 2}
	rec := &scenario.Record{
		Started:   t0,
		Ended:     at(20),
		Hospitals: []string{"A", "B", "C"},
		Before:    lists(three, nil, nil),
		After:     lists(three, nil, nil),
		Actions: []scenario.SentAction{
			{Step: 1, Do: "stop-hospital", Hospital: "B"},
			{Step: 6, Do: "start-hospital", Hospital: "B"},
		},
		Events: []scenario.Event{
			// the snapshot, from before the run
			ev(-5, "node", "B", "gateway", "", "running", ""),
			ev(-5, "reachability", "A", "", "B", "reachable", ""),
			ev(-5, "reachability", "C", "", "B", "reachable", ""),
			ev(-5, "reachability", "A", "", "C", "reachable", ""),
			ev(-5, "reachability", "B", "", "A", "reachable", ""),
			ev(-5, "queue", "A", "", "B", "", "0"),
			ev(-5, "queue", "A", "", "C", "", "0"),
			ev(-5, "queue", "B", "", "A", "", "0"),
			ev(-5, "queue", "B", "", "C", "", "0"),
			ev(-5, "queue", "C", "", "A", "", "0"),
			ev(-5, "queue", "C", "", "B", "", "0"),
			ev(-5, "leader", "A", "", "", "", "B"),
			ev(-5, "leader", "B", "", "", "", "B"),
			ev(-5, "leader", "C", "", "", "", "B"),
			// live
			ev(1.5, "node", "B", "gateway", "", "exited", ""),
			ev(4, "leader", "A", "", "", "", "C"),
			ev(4, "leader", "C", "", "", "", "C"),
			ev(6, "reachability", "A", "", "B", "unreachable", ""),
			ev(6, "queue", "A", "", "B", "", "2"),
			ev(7.25, "reachability", "C", "", "B", "unreachable", ""),
			ev(7.25, "queue", "C", "", "B", "", "2"),
			ev(9, "audit", "A", "", "", "", ""),
			ev(10.5, "node", "B", "gateway", "", "running", ""),
			ev(12, "reachability", "A", "", "B", "reachable", ""),
			ev(12, "queue", "A", "", "B", "", "0"),
			ev(13.5, "reachability", "C", "", "B", "reachable", ""),
			ev(13.5, "queue", "C", "", "B", "", "0"),
		},
	}
	log := []Action{
		{Time: at(-100), Action: "cut", Target: "A-B"}, // an older run: outside the window
		{Time: at(1), Action: "stop", Target: "B", Detail: "whole hospital"},
		{Time: at(10), Action: "start", Target: "B", Detail: "whole hospital"},
	}
	return rec, log
}

func target(t *testing.T, r *Report, prefix string) Target {
	t.Helper()
	for _, x := range r.Targets {
		if strings.HasPrefix(x.Spec+" "+x.Measured, prefix) {
			return x
		}
	}
	t.Fatalf("no target %q in %+v", prefix, r.Targets)
	return Target{}
}

func value(t *testing.T, f Figure) int64 {
	t.Helper()
	if f.Value == nil {
		t.Fatalf("not measured: %s", f.NotMeasured)
	}
	return *f.Value
}

// A normal outage run gives the right numbers.
func TestOutageRunNumbers(t *testing.T) {
	rec, log := outage()
	r := Build("hospital-outage", "PASS hospital-outage", rec, log)

	if len(r.Cut) != 1 || r.Cut[0].Action != "stop" || r.Cut[0].Target != "B" || r.Cut[0].AtMS != 1000 {
		t.Fatalf("cut %+v", r.Cut)
	}
	if len(r.Repaired) != 1 || r.Repaired[0].Action != "start" || r.Repaired[0].AtMS != 10000 {
		t.Fatalf("repaired %+v", r.Repaired)
	}
	kept := map[string]bool{}
	for _, k := range r.KeptWorking {
		kept[k.Thing] = true
	}
	if !kept["reachability A>C"] || !kept["reachability B>A"] || kept["reachability A>B"] {
		t.Fatalf("kept working %+v", r.KeptWorking)
	}
	if len(r.WentDown) != 3 {
		t.Fatalf("went down %+v", r.WentDown)
	}
	for _, o := range r.WentDown {
		if o.BackAtMS == nil {
			t.Fatalf("%s not back", o.Thing)
		}
	}
	if len(r.Waited) != 2 || r.Waited[0].From != "A" || r.Waited[0].To != "B" || r.Waited[0].Most != 2 ||
		r.Waited[0].DrainedAtMS == nil || *r.Waited[0].DrainedAtMS != 12000 || r.Waited[1].From != "C" {
		t.Fatalf("waited %+v", r.Waited)
	}
	// Recovery: from the start at +10 s to C seeing B again at +13.5 s.
	if got := value(t, r.Recovery); got != 3500 {
		t.Fatalf("recovery %d ms", got)
	}
	if len(r.Unreachable) != 2 || value(t, r.Unreachable[0].After) != 5000 || value(t, r.Unreachable[1].After) != 6250 {
		t.Fatalf("unreachable %+v", r.Unreachable)
	}
	if len(r.Leader) != 1 || r.Leader[0].New != "C" || value(t, r.Leader[0].After) != 3000 {
		t.Fatalf("leader %+v", r.Leader)
	}
	if value(t, r.Duplicates) != 0 || value(t, r.Lost) != 0 || value(t, r.StillWaiting) != 0 {
		t.Fatalf("duplicates %+v lost %+v waiting %+v", r.Duplicates, r.Lost, r.StillWaiting)
	}
	if r.Counts.ActionsInLog != 2 || r.Counts.ActionsSent != 2 || !r.Counts.Match || r.Counts.AuditLines != 1 {
		t.Fatalf("counts %+v", r.Counts)
	}
	for _, p := range []string{"Stopped hospital shown as unreachable (#9) A saw B", "Stopped hospital shown as unreachable (#9) C saw B",
		"Duplicates after recovery", "Agreed entries lost after recovery", "Messages still waiting after recovery", "New leader after the leader stops"} {
		if s := target(t, r, p).Status; s != StatusMet {
			t.Fatalf("%s: %s", p, s)
		}
	}
	// No step sends a message, and the stream cannot pair one with its
	// arrival: never claimed, and so not all targets are met.
	if s := target(t, r, "Message visible on the other hospital").Status; s != StatusNotMeasured {
		t.Fatalf("message target %s", s)
	}
	if r.Summary.AllMet || r.Summary.Met != 6 || r.Summary.NotMeasured != 1 || r.Summary.NotMet != 0 {
		t.Fatalf("summary %+v", r.Summary)
	}
	md := string(r.Markdown())
	for _, want := range []string{"| Duplicates after recovery | 0 | 0 | met |", "A saw B unreachable after 5.000 s", "new leader C after 3.000 s", "| A | 2 | 2 | 0 | 0 | 0 |"} {
		if !strings.Contains(md, want) {
			t.Fatalf("markdown lacks %q:\n%s", want, md)
		}
	}
}

// A figure that cannot be measured says so and does not meet its target.
func TestMissingFigureIsNotMeasuredAndFails(t *testing.T) {
	rec, log := outage()
	rec.After = scenario.Agreed{Err: "GET /api/check/duplicates: 502: no gateway answered"}
	// and nobody saw C lose B
	var kept []scenario.Event
	for _, e := range rec.Events {
		if !(e.Type == "reachability" && e.Hospital == "C" && e.Peer == "B" && e.State == "unreachable") {
			kept = append(kept, e)
		}
	}
	rec.Events = kept
	r := Build("hospital-outage", "PASS hospital-outage", rec, log)
	if r.Duplicates.Value != nil || !strings.Contains(r.Duplicates.NotMeasured, "no gateway answered") {
		t.Fatalf("duplicates %+v", r.Duplicates)
	}
	if r.Lost.Value != nil || r.Lost.NotMeasured == "" {
		t.Fatalf("lost %+v", r.Lost)
	}
	for _, p := range []string{"Duplicates after recovery", "Agreed entries lost after recovery", "Stopped hospital shown as unreachable (#9) C saw B"} {
		if s := target(t, r, p).Status; s != StatusNotMeasured {
			t.Fatalf("%s: %s", p, s)
		}
	}
	if r.Summary.AllMet || r.Summary.NotMeasured < 4 {
		t.Fatalf("summary %+v", r.Summary)
	}
	md := string(r.Markdown())
	if !strings.Contains(md, "not measured: ") || !strings.Contains(md, "| not measured |") {
		t.Fatalf("markdown:\n%s", md)
	}
	// An old simulator that does not report missing entries is not read as 0.
	rec2, log2 := outage()
	l := rec2.After.Hospitals["B"]
	l.Missing = nil
	rec2.After.Hospitals["B"] = l
	r2 := Build("hospital-outage", "PASS", rec2, log2)
	if r2.Lost.Value != nil || target(t, r2, "Agreed entries lost after recovery").Status != StatusNotMeasured {
		t.Fatalf("lost without missing counts: %+v", r2.Lost)
	}
	// Frames dropped by the bounded timeline make timings not measured.
	rec3, log3 := outage()
	rec3.EventsDropped = 1
	r3 := Build("hospital-outage", "PASS", rec3, log3)
	if r3.Recovery.Value != nil || r3.Unreachable[0].After.Value != nil || r3.Leader[0].After.Value != nil {
		t.Fatalf("timings with dropped frames: %+v %+v %+v", r3.Recovery, r3.Unreachable, r3.Leader)
	}
}

// A duplicate or a lost entry is shown, and fails its target.
func TestDuplicateOrLostIsShownAndFails(t *testing.T) {
	rec, log := outage()
	rec.After = lists(map[string]int{"A": 3, "B": 2, "C": 2}, map[string]int{"A": 1}, map[string]int{"B": 1, "C": 1})
	rec.After.Same = false
	r := Build("hospital-outage", "FAIL", rec, log)
	if value(t, r.Duplicates) != 1 || target(t, r, "Duplicates after recovery").Status != StatusNotMet {
		t.Fatalf("duplicates %+v", r.Duplicates)
	}
	if value(t, r.Lost) != 2 || target(t, r, "Agreed entries lost after recovery").Status != StatusNotMet {
		t.Fatalf("lost %+v", r.Lost)
	}
	// An entry that disappears from a gateway since the start is lost too.
	rec2, log2 := outage()
	rec2.After = lists(map[string]int{"A": 1, "B": 1, "C": 1}, nil, nil)
	r2 := Build("hospital-outage", "FAIL", rec2, log2)
	if value(t, r2.Lost) != 3 {
		t.Fatalf("lost %+v", r2.Lost)
	}
	// A message still waiting at the end is shown and fails.
	rec3, log3 := outage()
	rec3.Events = append(rec3.Events, scenario.Event{Time: at(19), Type: "queue", Hospital: "A", Peer: "B", Value: "4"})
	r3 := Build("hospital-outage", "FAIL", rec3, log3)
	if value(t, r3.StillWaiting) != 4 || target(t, r3, "Messages still waiting after recovery").Status != StatusNotMet {
		t.Fatalf("still waiting %+v", r3.StillWaiting)
	}
	md := string(r.Markdown())
	if !strings.Contains(md, "| Duplicates after recovery | 0 | 1 | not met |") || !strings.Contains(md, "| Agreed entries lost after recovery | 0 | 2 | not met |") {
		t.Fatalf("markdown:\n%s", md)
	}
}

// Hostile names and control characters never reach the Markdown raw.
func TestHostileTextNeverReachesMarkdownRaw(t *testing.T) {
	rec, log := outage()
	evil := "\x1b[31m<script>alert(1)</script>|\n# owned\r\u202e[x](http://e.example)\x00"
	log[1].Detail = evil
	log[1].Error = evil
	rec.Events = append(rec.Events,
		scenario.Event{Time: at(2), Type: "reachability", Hospital: "A", Peer: "<img src=x>", State: "unreachable"},
		scenario.Event{Time: at(2), Type: "node", Hospital: "B\n# x", Node: "gateway", State: "exited"},
		scenario.Event{Time: at(2), Type: "queue", Hospital: "A", Peer: "C", Value: "99999999999999999999"},
	)
	r := Build("hospital-outage", "FAIL hospital-outage at step 1 \"x\": "+evil, rec, log)
	md := string(r.Markdown())
	for _, bad := range []string{"<script>", "<img", "\n# owned", "](http", "\x1b", "\r", "\u202e", "\x00"} {
		if strings.Contains(md, bad) {
			t.Fatalf("markdown holds %q:\n%s", bad, md)
		}
	}
	for _, r := range md {
		if r != '\n' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			t.Fatalf("markdown holds control character %U", r)
		}
	}
	if r.Counts.IgnoredEvents != 3 {
		t.Fatalf("ignored %d malformed frames, want 3", r.Counts.IgnoredEvents)
	}
	// Each table row is still one line with its own cells.
	for line := range strings.SplitSeq(md, "\n") {
		if strings.HasPrefix(line, "| +1.000 s | stop |") && strings.Count(line, "|")-strings.Count(line, `\|`) != 6 {
			t.Fatalf("row broken: %q", line)
		}
	}
	js, err := r.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(js, []byte("<script>")) || bytes.Contains(js, []byte{0x1b}) {
		t.Fatalf("json holds raw hostile text: %s", js)
	}
}

// The same input gives the same bytes, Markdown and JSON.
func TestSameInputSameBytes(t *testing.T) {
	var md, js [][]byte
	for range 5 {
		rec, log := outage()
		r := Build("hospital-outage", "PASS hospital-outage", rec, log)
		j, err := r.JSON()
		if err != nil {
			t.Fatal(err)
		}
		md, js = append(md, r.Markdown()), append(js, j)
	}
	for i := 1; i < len(md); i++ {
		if !bytes.Equal(md[0], md[i]) || !bytes.Equal(js[0], js[i]) {
			t.Fatal("two builds from the same input differ")
		}
	}
	dir := t.TempDir()
	rec, log := outage()
	r := Build("hospital-outage", "PASS hospital-outage", rec, log)
	paths, err := Write(dir, "hospital-outage", r, false)
	if err != nil {
		t.Fatal(err)
	}
	gotMD, _ := os.ReadFile(paths[0])
	gotJS, _ := os.ReadFile(paths[1])
	if !bytes.Equal(gotMD, md[0]) || !bytes.Equal(gotJS, js[0]) {
		t.Fatal("the written files differ from the built report")
	}
}

// The output path is checked: no traversal, no symlink, no overwriting
// without the flag.
func TestOutputPathRefusals(t *testing.T) {
	rec, log := outage()
	r := Build("hospital-outage", "PASS", rec, log)
	base := t.TempDir()
	out := filepath.Join(base, "out")
	if err := os.Mkdir(out, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(out, link); err != nil {
		t.Fatal(err)
	}
	for what, dir := range map[string]string{
		"traversal":         out + "/../out",
		"relative up":       "../" + filepath.Base(base),
		"symlink directory": link,
		"missing":           filepath.Join(base, "nope"),
		"empty":             "",
	} {
		if _, err := Write(dir, "hospital-outage", r, true); err == nil {
			t.Fatalf("%s: written", what)
		}
		if err := CheckOutput(dir, []string{"hospital-outage"}, true); err == nil {
			t.Fatalf("%s: check passed", what)
		}
	}
	for _, name := range []string{"../x", "a/b", "", ".hidden", "A"} {
		if _, err := Write(out, name, r, true); err == nil {
			t.Fatalf("name %q: written", name)
		}
	}
	// Overwriting needs the flag.
	if _, err := Write(out, "hospital-outage", r, false); err != nil {
		t.Fatal(err)
	}
	mdPath := filepath.Join(out, "hospital-outage.md")
	if err := os.WriteFile(mdPath, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(out, "hospital-outage", r, false); !errors.Is(err, ErrExists) {
		t.Fatalf("overwrite without the flag: %v", err)
	}
	if err := CheckOutput(out, []string{"hospital-outage"}, false); !errors.Is(err, ErrExists) {
		t.Fatalf("check without the flag: %v", err)
	}
	if got, _ := os.ReadFile(mdPath); string(got) != "keep me" {
		t.Fatal("the existing file was changed")
	}
	if _, err := Write(out, "hospital-outage", r, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(mdPath); string(got) == "keep me" {
		t.Fatal("the flag did not overwrite")
	}
	// A symlink in place of a report is never followed, even with the flag.
	victim := filepath.Join(base, "victim")
	if err := os.WriteFile(victim, []byte("victim"), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(out, "x.json"))
	if err := os.Symlink(victim, filepath.Join(out, "x.json")); err != nil {
		t.Fatal(err)
	}
	for _, overwrite := range []bool{false, true} {
		if _, err := Write(out, "x", r, overwrite); err == nil {
			t.Fatalf("overwrite %v: wrote through a symlink", overwrite)
		}
	}
	if got, _ := os.ReadFile(victim); string(got) != "victim" {
		t.Fatal("the symlink target was changed")
	}
	if _, err := os.Lstat(filepath.Join(out, "x.md")); !os.IsNotExist(err) {
		t.Fatal("one file was written although the other was refused")
	}
}

// The action log is untrusted: oversize or malformed logs are refused.
func TestActionLogRefusals(t *testing.T) {
	good := `{"time":"2026-12-12T10:00:01Z","action":"stop","target":"B","detail":"whole hospital"}` + "\n"
	if got, err := ParseActions(strings.NewReader(good + `{"time":"2026-12-12T10:00:10Z","action":"start","target":"B/gateway","error":"podman: exit 125"}` + "\n")); err != nil || len(got) != 2 {
		t.Fatalf("good log: %v %v", got, err)
	}
	for what, raw := range map[string]string{
		// valid lines, few of them, each within the line limit: only the size bound refuses it
		"oversize": strings.Repeat(`{"time":"2026-12-12T10:00:01Z","action":"stop","target":"B","detail":"`+strings.Repeat("x", maxLineBytes-200)+`"}`+"\n",
			MaxActionLogBytes/(maxLineBytes-200)+2),
		"long line":       `{"time":"2026-12-12T10:00:01Z","action":"stop","target":"B","detail":"` + strings.Repeat("x", maxLineBytes) + `"}` + "\n",
		"not json":        good + "stop B\n",
		"unknown field":   `{"time":"2026-12-12T10:00:01Z","action":"stop","target":"B","shell":"id"}` + "\n",
		"unknown action":  `{"time":"2026-12-12T10:00:01Z","action":"exec","target":"B"}` + "\n",
		"hostile target":  `{"time":"2026-12-12T10:00:01Z","action":"stop","target":"B;rm -rf /"}` + "\n",
		"newline target":  `{"time":"2026-12-12T10:00:01Z","action":"stop","target":"B\n# x"}` + "\n",
		"missing time":    `{"action":"stop","target":"B"}` + "\n",
		"two objects":     `{"time":"2026-12-12T10:00:01Z","action":"stop","target":"B"}{"time":"2026-12-12T10:00:01Z","action":"stop","target":"B"}` + "\n",
		"blank line":      good + "\n" + good,
		"bad utf8":        `{"time":"2026-12-12T10:00:01Z","action":"stop","target":"B","detail":"` + "\xff" + `"}` + "\n",
		"array":           `[]` + "\n",
		"wrong type":      `{"time":"2026-12-12T10:00:01Z","action":1,"target":"B"}` + "\n",
		"too many":        strings.Repeat(`{"time":"2026-12-12T10:00:01Z","action":"stop","target":"B"}`+"\n", maxActions+1),
		"no final return": strings.TrimSuffix(good, "\n"),
	} {
		if _, err := ParseActions(strings.NewReader(raw)); err == nil {
			t.Fatalf("%s: accepted", what)
		}
	}
	// Reading the file: a symlink, a folder or an oversize file is refused.
	dir := t.TempDir()
	real := filepath.Join(dir, "actions.jsonl")
	if err := os.WriteFile(real, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadActions(real); err != nil || len(got) != 1 {
		t.Fatalf("read: %v %v", got, err)
	}
	link := filepath.Join(dir, "link.jsonl")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(dir, "big.jsonl")
	if err := os.WriteFile(big, bytes.Repeat([]byte(good), MaxActionLogBytes/len(good)+1), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{link, dir, big, filepath.Join(dir, "none")} {
		if _, err := ReadActions(p); err == nil {
			t.Fatalf("%s: read", p)
		}
	}
}
