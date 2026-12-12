package simulator

// The resilience report (#123) of real scenario runs: the real simulator
// API, controller, watcher, action log and duplicates check, the real
// runner and report, with only Podman faked.

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/report"
	"github.com/Devfest-alger/resilient-hospital/internal/scenario"
)

// The check counts, for each gateway, the agreed entries another gateway
// holds and it does not.
func TestDuplicatesCheckCountsMissingEntries(t *testing.T) {
	c, f, _ := newTestController(t)
	got, err := c.Duplicates(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for h, l := range got.Hospitals {
		if l.Missing != 0 {
			t.Fatalf("clean lists: %s misses %d", h, l.Missing)
		}
	}
	f.entries["hospitals-c-gateway"] = []string{"1 aa 10 bytes accepted"} // C lost bb
	f.entries["hospitals-a-gateway"] = append(f.entries["hospitals-a-gateway"], "3 cc 10 bytes accepted")
	got, err = c.Duplicates(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Hospitals["A"].Missing != 0 || got.Hospitals["B"].Missing != 1 || got.Hospitals["C"].Missing != 2 {
		t.Fatalf("missing %+v", got.Hospitals)
	}
}

// runOutage runs the shipped outage scenario. quick shortens its final
// agreed check, for runs where that check is expected to fail.
func runOutage(t *testing.T, d *scenarioDemo, quick bool) (scenario.Result, *report.Report) {
	t.Helper()
	raw, err := os.ReadFile("../../demo/scenarios/hospital-outage.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if quick {
		short := strings.Replace(string(raw), "    check: agreed\n    within: 60s\n", "    check: agreed\n    within: 500ms\n", 1)
		if short == string(raw) {
			t.Fatal("the test did not shorten the agreed check")
		}
		raw = []byte(short)
	}
	f, err := scenario.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	res := runner(t, d.base, &out).Run(context.Background(), f)
	if res.Record == nil {
		t.Fatalf("no record: %v\n%s", res, out.String())
	}
	acts, err := report.ReadActions(d.ctl.Log.path)
	if err != nil {
		t.Fatal(err)
	}
	return res, report.Build(f.Name, res.String(), res.Record, acts)
}

func status(r *report.Report, spec string) []string {
	var out []string
	for _, t := range r.Targets {
		if strings.HasPrefix(t.Spec, spec) {
			out = append(out, t.Status)
		}
	}
	return out
}

// Done when (#123): the report after the outage scenario matches the counts
// in the action log and in the agreed lists the gateways hold.
func TestOutageReportMatchesTheLogAndTheAgreedLists(t *testing.T) {
	d := startScenarioDemo(t, true, nil)
	res, r := runOutage(t, d, false)
	if !res.Passed {
		t.Fatalf("scenario %v", res)
	}

	// What was cut and repaired: exactly the action log's entries.
	entries := d.ctl.Log.Entries()
	if len(entries) != 2 || len(r.Cut) != 1 || len(r.Repaired) != 1 ||
		r.Cut[0].Action != entries[0].Action || r.Cut[0].Target != entries[0].Target || r.Cut[0].Target != "B" ||
		r.Repaired[0].Action != entries[1].Action || r.Repaired[0].Target != "B" {
		t.Fatalf("log %+v\ncut %+v repaired %+v", entries, r.Cut, r.Repaired)
	}
	if r.Counts.ActionsInLog != len(entries) || r.Counts.ActionsSent != 2 || !r.Counts.Match {
		t.Fatalf("counts %+v", r.Counts)
	}

	// The agreed lists: what the gateways hold now.
	now, err := d.ctl.Duplicates(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Agreed) != 3 {
		t.Fatalf("agreed %+v", r.Agreed)
	}
	for _, row := range r.Agreed {
		l := now.Hospitals[row.Hospital]
		if row.After == nil || *row.After != int64(l.Entries) || *row.Duplicates != int64(l.Duplicates) ||
			*row.Missing != int64(l.Missing) || *row.Before != 2 || *row.Lost != 0 {
			t.Fatalf("%s: report %+v, gateway %+v", row.Hospital, row, l)
		}
	}
	if *r.Duplicates.Value != int64(now.Duplicates) || *r.Lost.Value != 0 || r.StillWaiting.Value == nil || *r.StillWaiting.Value != 0 {
		t.Fatalf("duplicates %+v lost %+v still waiting %+v", r.Duplicates, r.Lost, r.StillWaiting)
	}

	// The stream: A and C saw B go and come back; A kept reaching C.
	if got := status(r, "Stopped hospital shown as unreachable"); strings.Join(got, ",") != "met,met" {
		t.Fatalf("unreachable %v %+v", got, r.Unreachable)
	}
	// The fake's leader is B; stopping B makes C the leader.
	if len(r.Leader) != 1 || r.Leader[0].Old != "B" || r.Leader[0].New != "C" || status(r, "New leader")[0] != report.StatusMet {
		t.Fatalf("leader %+v", r.Leader)
	}
	kept := map[string]bool{}
	for _, k := range r.KeptWorking {
		kept[k.Thing] = true
	}
	down := map[string]bool{}
	for _, o := range r.WentDown {
		if o.BackAtMS == nil {
			t.Fatalf("%s not back", o.Thing)
		}
		down[o.Thing] = true
	}
	if !kept["reachability A>C"] || !kept["reachability C>A"] || !kept["node A/gateway"] ||
		!down["node B/gateway"] || !down["reachability A>B"] || !down["reachability C>B"] {
		t.Fatalf("kept %+v\ndown %+v", r.KeptWorking, r.WentDown)
	}
	waited := map[string]int64{}
	for _, w := range r.Waited {
		waited[w.From+">"+w.To] = w.Most
		if w.DrainedAtMS == nil || w.AtEnd != 0 {
			t.Fatalf("not drained %+v", w)
		}
	}
	if waited["A>B"] != 2 || waited["C>B"] != 2 || len(waited) != 2 {
		t.Fatalf("waited %+v", r.Waited)
	}
	if r.Recovery.Value == nil {
		t.Fatalf("recovery %+v", r.Recovery)
	}
	if got := status(r, "Message visible"); got[0] != report.StatusNotMeasured || r.Summary.AllMet {
		t.Fatalf("message target %v, summary %+v", got, r.Summary)
	}

	dir := t.TempDir()
	paths, err := report.Write(dir, "hospital-outage", r, false)
	if err != nil {
		t.Fatal(err)
	}
	md, _ := os.ReadFile(filepath.Join(dir, "hospital-outage.md"))
	if len(paths) != 2 || !bytes.Contains(md, []byte("| Duplicates after recovery | 0 | 0 | met |")) {
		t.Fatalf("written %v:\n%s", paths, md)
	}
	t.Logf("\n%s", md)
}

// A duplicate or a lost entry on a real gateway list is shown and fails.
func TestOutageReportShowsDuplicateAndLostEntries(t *testing.T) {
	for what, lines := range map[string][]string{
		"duplicate": {"1 aa 10 bytes accepted", "2 bb 10 bytes accepted", "3 aa 10 bytes accepted"},
		"lost":      {"1 aa 10 bytes accepted"},
	} {
		d := startScenarioDemo(t, true, nil)
		d.fake.mu.Lock()
		d.fake.entries["hospitals-c-gateway"] = lines
		d.fake.mu.Unlock()
		res, r := runOutage(t, d, true)
		if res.Passed {
			t.Fatalf("%s: the scenario's own agreed check passed", what)
		}
		switch what {
		case "duplicate":
			if r.Duplicates.Value == nil || *r.Duplicates.Value != 1 || status(r, "Duplicates after recovery")[0] != report.StatusNotMet {
				t.Fatalf("duplicate: %+v %v", r.Duplicates, status(r, "Duplicates"))
			}
		case "lost":
			if r.Lost.Value == nil || *r.Lost.Value != 1 || status(r, "Agreed entries lost")[0] != report.StatusNotMet {
				t.Fatalf("lost: %+v %+v", r.Lost, r.Agreed)
			}
		}
	}
}
