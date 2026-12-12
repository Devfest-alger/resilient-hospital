// Command scenario replays a failure of the demo and checks the expected
// result (#122). It drives the running simulator (cmd/simulator) through its
// API on 127.0.0.1 only, and refuses unless the simulator says the demo is on.
//
//	go run ./cmd/scenario -name hospital-outage
//	go run ./cmd/scenario -all
//	go run ./cmd/scenario -list
//
// It exits 0 when every scenario run passed, 1 when one failed or is
// blocked, 2 when it could not start. See docs/scenarios.md.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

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
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() > 0 || (*name != "") == (*all || *list) || (*all && *list) {
		fmt.Fprintln(stderr, "usage: scenario -name <scenario> | -all | -list  [-simulator http://127.0.0.1:port] [-dir demo/scenarios]")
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
		if res.Passed {
			passed++
		}
	}
	fmt.Fprintf(out, "%d of %d passed\n", passed, len(files))
	if passed != len(files) {
		return 1
	}
	return 0
}
