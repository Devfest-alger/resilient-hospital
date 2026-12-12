// Command scenario replays a failure of the demo and checks the expected
// result (#122). It drives the running simulator (cmd/simulator) through its
// API on 127.0.0.1 only, and refuses unless the simulator says the demo is on.
//
//	go run ./cmd/scenario -name hospital-outage
//	go run ./cmd/scenario -all
//	go run ./cmd/scenario -list
//	go run ./cmd/scenario -name hospital-outage -report reports
//
// It exits 0 when every scenario run passed, 1 when one failed or is
// blocked or its report could not be saved, 2 when it could not start.
// See docs/scenarios.md and docs/resilience-report.md.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/Devfest-alger/resilient-hospital/internal/report"
	"github.com/Devfest-alger/resilient-hospital/internal/scenario"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, out, stderr io.Writer) int {
	flags := flag.NewFlagSet("scenario", flag.ContinueOnError)
	flags.SetOutput(stderr)
	base := flags.String("simulator", "http://127.0.0.1:18900", "the simulator, http://127.0.0.1:port only")
	dir := flags.String("dir", "demo/scenarios", "the folder of scenario files")
	name := flags.String("name", "", "the scenario to run, its file name without .yaml")
	all := flags.Bool("all", false, "run every scenario, the ones that destroy a hospital last")
	list := flags.Bool("list", false, "list the scenarios and stop")
	reportDir := flags.String("report", "", "after each run, save its resilience report as <folder>/<scenario>.md and .json; the folder must exist")
	actions := flags.String("actions", "demo/simulator/generated/actions.jsonl", "the simulator's action log, read for -report")
	overwrite := flags.Bool("overwrite", false, "with -report, replace reports already there")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() > 0 || (*name != "") == (*all || *list) || (*all && *list) ||
		(*overwrite && *reportDir == "") || (*list && *reportDir != "") {
		fmt.Fprintln(stderr, "usage: scenario -name <scenario> | -all | -list  [-simulator http://127.0.0.1:port] [-dir demo/scenarios]  [-report <folder> [-overwrite] [-actions <file>]]")
		return 2
	}
	var files []*scenario.File
	var err error
	if *name != "" {
		var f *scenario.File
		f, err = scenario.Load(*dir, *name)
		files = []*scenario.File{f}
	} else {
		files, err = scenario.LoadAll(*dir)
	}
	if err != nil {
		fmt.Fprintln(stderr, "scenario:", err)
		return 2
	}
	if *list {
		for _, f := range files {
			state := ""
			if f.Blocked != "" {
				state = " (blocked)"
			}
			fmt.Fprintf(out, "%s%s: %s\n", f.Name, state, f.About)
		}
		return 0
	}
	if *reportDir != "" {
		// Checked before anything runs: a scenario may destroy a hospital,
		// and its report must not then fail to be saved.
		var names []string
		for _, f := range files {
			names = append(names, f.Name)
		}
		if err := report.CheckOutput(*reportDir, names, *overwrite); err != nil {
			fmt.Fprintln(stderr, "scenario:", err)
			return 2
		}
	}
	r, err := scenario.NewRunner(*base, out)
	if err != nil {
		fmt.Fprintln(stderr, "scenario:", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	passed := 0
	for _, f := range files {
		fmt.Fprintf(out, "%s\n", f.Name)
		res := r.Run(ctx, f)
		fmt.Fprintln(out, res)
		saved := true
		if *reportDir != "" {
			saved = save(out, stderr, *reportDir, *actions, *overwrite, f.Name, res)
		}
		if res.Passed && saved {
			passed++
		}
	}
	fmt.Fprintf(out, "%d of %d passed\n", passed, len(files))
	if passed != len(files) {
		return 1
	}
	return 0
}

// save writes the run's resilience report (#123). A run that never reached
// its first step has nothing to report.
func save(out, stderr io.Writer, dir, actions string, overwrite bool, name string, res scenario.Result) bool {
	if res.Record == nil {
		fmt.Fprintf(out, "no report for %s: it did not reach its first step\n", name)
		return true
	}
	log, err := report.ReadActions(actions)
	if err != nil {
		fmt.Fprintln(stderr, "scenario: report:", err)
		return false
	}
	rep := report.Build(name, res.String(), res.Record, log)
	paths, err := report.Write(dir, name, rep, overwrite)
	if err != nil {
		fmt.Fprintln(stderr, "scenario: report:", err)
		return false
	}
	s := rep.Summary
	fmt.Fprintf(out, "report %s: %d met, %d not met, %d not measured, %d not applicable\n",
		strings.Join(paths, " "), s.Met, s.NotMet, s.NotMeasured, s.NotApplicable)
	return true
}
