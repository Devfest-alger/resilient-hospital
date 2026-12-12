package report

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// JSON is the report as indented JSON, ending with a line break.
func (r *Report) JSON() ([]byte, error) {
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// md makes text safe inside Markdown, including a table cell: control
// characters and line breaks are removed (clean), and every character
// Markdown or HTML could read as markup is escaped. Full stops, commas,
// colons and semicolons stay as they are; "/" is escaped, so "http://"
// does not become a link.
func md(s string) string {
	s = clean(s, 400)
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '\\', '`', '*', '_', '{', '}', '[', ']', '(', ')', '#', '+', '-', '!', '|', '<', '>', '~', '/', '@', '$', '%', '^', '=':
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func offset(ms int64) string { return "+" + seconds(ms) }

func figure(f Figure, unit func(int64) string) string {
	if f.Value == nil {
		return "not measured: " + md(f.NotMeasured)
	}
	return unit(*f.Value)
}

func count(v int64) string { return strconv.FormatInt(v, 10) }

func optional(p *int64) string {
	if p == nil {
		return "not measured"
	}
	return count(*p)
}

// Markdown is the report for people, ending with a line break. Every
// figure is the one in JSON.
func (r *Report) Markdown() []byte {
	var b bytes.Buffer
	p := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	p("# Resilience report: %s\n\n", md(r.Scenario))
	p("Synthetic demo data only. Built from the simulator's action log, its event stream and its agreed-list check (#123).\n\n")
	p("- Result: %s\n", md(r.Result))
	p("- Started: %s\n", r.Started.Format("2006-01-02T15:04:05.000Z"))
	p("- Ended: %s\n", r.Ended.Format("2006-01-02T15:04:05.000Z"))
	p("- Duration: %s\n", seconds(r.DurationMS))
	allMet := "no"
	if r.Summary.AllMet {
		allMet = "yes"
	}
	p("- Targets: %d met, %d not met, %d not measured (counts as not met), %d not applicable. All targets met: %s\n\n",
		r.Summary.Met, r.Summary.NotMet, r.Summary.NotMeasured, r.Summary.NotApplicable, allMet)

	p("## Targets (spec.md section 9)\n\n")
	p("The three rows ending in \"after recovery\" split the target \"Duplicates and lost messages after recovery: 0\".\n\n")
	p("| Target | Wanted | Measured | Status |\n|---|---|---|---|\n")
	for _, t := range r.Targets {
		p("| %s | %s | %s | %s |\n", md(t.Spec), md(t.Wanted), md(t.Measured), t.Status)
	}

	changes := func(title, none string, cs []Change) {
		p("\n## %s\n\n", title)
		if len(cs) == 0 {
			p("%s\n", none)
			return
		}
		p("| At | Action | Target | Detail | Result |\n|---|---|---|---|---|\n")
		for _, c := range cs {
			res := "worked"
			if c.Error != "" {
				res = "failed: " + md(c.Error)
			}
			p("| %s | %s | %s | %s | %s |\n", offset(c.AtMS), md(c.Action), md(c.Target), md(c.Detail), res)
		}
	}
	changes("What was cut", "Nothing was cut in this run.", r.Cut)
	changes("What was repaired", "Nothing was repaired in this run.", r.Repaired)

	p("\n## What kept working\n\n")
	if len(r.KeptWorking) == 0 {
		p("Nothing was seen healthy before the first cut and at every change after it.\n")
	}
	for _, k := range r.KeptWorking {
		p("- %s: %s throughout\n", md(k.Thing), md(k.State))
	}

	p("\n## What went down\n\n")
	if len(r.WentDown) == 0 {
		p("Nothing was seen going down.\n")
	} else {
		p("| Thing | Seen | Down at | Back at |\n|---|---|---|---|\n")
		for _, o := range r.WentDown {
			back := "not back by the end"
			if o.BackAtMS != nil {
				back = offset(*o.BackAtMS)
			}
			p("| %s | %s | %s | %s |\n", md(o.Thing), md(o.Seen), offset(o.DownAtMS), back)
		}
	}
	p("\nRecovery time, from the first repair to the last thing back: %s\n", figure(r.Recovery, seconds))

	p("\n## What waited\n\n")
	if len(r.Waited) == 0 {
		p("No queue of messages between hospitals was seen waiting.\n")
	} else {
		p("| From | To | Most waiting | First waiting at | Drained at | Waiting at the end |\n|---|---|---|---|---|---|\n")
		for _, w := range r.Waited {
			drained := "not drained"
			if w.DrainedAtMS != nil {
				drained = offset(*w.DrainedAtMS)
			}
			p("| %s | %s | %d | %s | %s | %d |\n", md(w.From), md(w.To), w.Most, offset(w.FirstAtMS), drained, w.AtEnd)
		}
	}

	p("\n## Agreed lists (each gateway's database)\n\n")
	p("| Hospital | Entries before | Entries after | Duplicates | Missing | Lost |\n|---|---|---|---|---|---|\n")
	for _, a := range r.Agreed {
		p("| %s | %s | %s | %s | %s | %s |\n", md(a.Hospital), optional(a.Before), optional(a.After), optional(a.Duplicates), optional(a.Missing), optional(a.Lost))
	}
	for _, a := range r.Agreed {
		if a.Error != "" {
			p("\n%s: %s\n", md(a.Hospital), md(a.Error))
		}
	}
	p("\n- Duplicates after recovery: %s\n", figure(r.Duplicates, count))
	p("- Agreed entries lost after recovery: %s\n", figure(r.Lost, count))
	p("- Messages still waiting after recovery: %s\n", figure(r.StillWaiting, count))

	p("\n## Counts and sources\n\n")
	match := "they match"
	if !r.Counts.Match {
		match = "they differ"
	}
	p("- Actions in the simulator's action log during the run: %d; actions the scenario sent: %d; %s\n", r.Counts.ActionsInLog, r.Counts.ActionsSent, match)
	p("- Audit-related log lines on the event stream: %d\n", r.Counts.AuditLines)
	p("- Message log lines on the event stream: %d; refusals: %d\n", r.Counts.Messages, r.Counts.Refusals)
	p("- Stream frames ignored as malformed: %d\n", r.Counts.IgnoredEvents)
	p("- Audit database: %s\n", md(r.Counts.AuditDatabase))

	p("\n## Notes\n\n")
	for _, n := range r.Notes {
		p("- %s\n", md(n))
	}
	return b.Bytes()
}
