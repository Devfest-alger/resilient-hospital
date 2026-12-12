package scenario

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const good = `
name: small
about: a small valid scenario
steps:
  - name: stop hospital B
    do: stop-hospital
    hospital: B
expect:
  - name: A sees B unreachable
    check: state
    type: reachability
    hospital: A
    peer: B
    state: unreachable
`

func TestParseAcceptsAValidScenario(t *testing.T) {
	f, err := Parse([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if f.Name != "small" || len(f.Steps) != 1 || len(f.Expect) != 1 {
		t.Fatalf("parsed %+v", f)
	}
}

// Every shipped scenario is valid, and its name matches its file.
func TestShippedScenariosParse(t *testing.T) {
	all, err := LoadAll("../../demo/scenarios")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 8 {
		t.Fatalf("%d scenarios, want 8", len(all))
	}
	if !all[len(all)-1].Destroys {
		t.Fatal("the scenario that destroys a hospital must run last")
	}
}

// Anything outside the allow-list is refused before it can run.
func TestParseRefuses(t *testing.T) {
	step := func(lines string) string {
		return "name: x\nsteps:\n  - name: s\n" + lines + "expect:\n  - name: e\n    check: agreed\n"
	}
	cases := map[string]string{
		"unknown top field":     good + "shell: rm -rf /\n",
		"unknown step field":    step("    do: stop-hospital\n    hospital: B\n    command: id\n"),
		"unknown step kind":     step("    do: exec\n    hospital: B\n"),
		"unknown check kind":    step("    check: anything\n"),
		"do and check":          step("    do: stop-hospital\n    check: agreed\n    hospital: B\n"),
		"neither do nor check":  step("    hospital: B\n"),
		"field of another kind": step("    do: stop-hospital\n    hospital: B\n    percent: 10\n"),
		"missing field":         step("    do: stop-node\n    hospital: A\n"),
		"action in expect":      "name: x\nsteps:\n  - name: s\n    check: agreed\nexpect:\n  - name: e\n    do: stop-hospital\n    hospital: B\n",
		"no steps":              "name: x\nexpect:\n  - name: e\n    check: agreed\n",
		"no expect":             "name: x\nsteps:\n  - name: s\n    check: agreed\n",
		"too many steps":        "name: x\nsteps:\n" + strings.Repeat("  - name: s\n    check: agreed\n", maxSteps+1) + "expect:\n  - name: e\n    check: agreed\n",
		"unbounded wait":        step("    do: wait\n    for: 100h\n"),
		"wait without for":      step("    do: wait\n"),
		"zero within":           step("    check: agreed\n    within: 0s\n"),
		"long within":           step("    check: agreed\n    within: 11m\n"),
		"long scenario":         "timeout: 31m\n" + step("    check: agreed\n"),
		"percent too high":      step("    do: loss\n    hospital: A\n    peer: B\n    percent: 100\n"),
		"delay too long":        step("    do: delay\n    hospital: A\n    peer: B\n    milliseconds: 10001\n"),
		"link to itself":        step("    do: cut-link\n    hospital: A\n    peer: A\n"),
		"delete without flag":   step("    do: delete-hospital\n    hospital: A\n"),
		"new leader first":      step("    check: new-leader\n"),
		"bad state":             step("    check: state\n    type: reachability\n    hospital: A\n    peer: B\n    state: gone\n"),
		"bad type":              step("    check: state\n    type: secrets\n    hospital: A\n    state: running\n"),
		"node state with peer":  step("    check: state\n    type: node\n    hospital: A\n    peer: B\n    state: running\n"),
		"terminal escape name":  "name: x\nsteps:\n  - name: \"\\e[2J\"\n    check: agreed\nexpect:\n  - name: e\n    check: agreed\n",
		"two documents":         good + "---\n" + good,
		"empty":                 "",
		"too large":             good + "about2: " + strings.Repeat("x", maxFileSize),
	}
	for what, text := range cases {
		if _, err := Parse([]byte(text)); err == nil {
			t.Errorf("%s: accepted", what)
		}
	}
}

// hostile names, as a scenario file could hold them.
var hostile = []string{"Z9", "a", "A;rm -rf /", "../A", "A\\n", "--all", "-A", "$(id)", "A B", "hospitals-a-gateway", "gateway;id", "..", "/etc/passwd", "ADMISSION", "A/../B", "A%2F..", strings.Repeat("A", 300)}

// A hostile name is refused when the file is read, so it never reaches the
// simulator, still less Podman.
func TestParseRefusesHostileNames(t *testing.T) {
	for _, bad := range hostile {
		for _, field := range []string{"hospital: " + yamlQuote(bad), "hospital: A\n    node: " + yamlQuote(bad)} {
			if bad == "a" && strings.Contains(field, "node") {
				continue // a valid node name: the demo setup refuses it (simulator tests)
			}
			text := "name: x\nsteps:\n  - name: s\n    do: stop-node\n    " + field + "\n" +
				func() string {
					if strings.HasPrefix(field, "hospital: A\n") {
						return ""
					}
					return "    node: gateway\n"
				}() + "expect:\n  - name: e\n    check: agreed\n"
			if _, err := Parse([]byte(text)); err == nil {
				t.Errorf("%q in %q: accepted", bad, field)
			}
		}
	}
	for _, bad := range []string{"../../etc/passwd", "A", "x/y", "", "-all", strings.Repeat("a", 65)} {
		if _, err := Load(t.TempDir(), bad); err == nil || !strings.Contains(err.Error(), "scenario name") {
			t.Errorf("scenario name %q: %v", bad, err)
		}
	}
}

func yamlQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// The runner talks to 127.0.0.1 only.
func TestRunnerRefusesTargetsOffThisComputer(t *testing.T) {
	for _, base := range []string{
		"http://10.0.0.1:18900", "http://localhost:18900", "https://127.0.0.1:18900",
		"http://127.0.0.1", "http://127.0.0.1:0", "http://user@127.0.0.1:18900",
		"http://127.0.0.1:18900/api", "http://127.0.0.1:18900?x=1", "http://[::ffff:10.0.0.1]:18900",
		"http://127.0.0.1.example.com:18900", "ftp://127.0.0.1:18900", "",
	} {
		if _, err := NewRunner(base, io.Discard); err == nil {
			t.Errorf("%q: accepted", base)
		}
	}
	if _, err := NewRunner("http://127.0.0.1:18900", io.Discard); err != nil {
		t.Fatal(err)
	}
	// At connect time too, whatever a URL said.
	for _, addr := range []string{"10.0.0.1:80", "192.168.1.2:18900", "[2001:db8::1]:80", "example.com:80"} {
		if loopbackOnly("tcp", addr, nil) == nil {
			t.Errorf("connect to %s: allowed", addr)
		}
	}
	if err := loopbackOnly("tcp", "127.0.0.1:18900", nil); err != nil {
		t.Fatal(err)
	}
}

// A redirect is not followed: it could lead off this computer.
func TestRunnerDoesNotFollowRedirects(t *testing.T) {
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(`{"data":{"demo":true},"error":null}`))
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusFound)
	}))
	defer redirect.Close()
	r, err := NewRunner(redirect.URL, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := Parse([]byte(good))
	res := r.Run(context.Background(), f)
	if res.Passed || res.Err == nil || hits.Load() != 0 {
		t.Fatalf("result %v, %d requests reached the redirect's target", res, hits.Load())
	}
}

// A blocked scenario runs nothing and does not pass.
func TestBlockedScenarioRunsNothing(t *testing.T) {
	f, err := Parse([]byte(good + "blocked: needs a replay action\n"))
	if err != nil {
		t.Fatal(err)
	}
	r, _ := NewRunner("http://127.0.0.1:1", io.Discard)
	res := r.Run(context.Background(), f)
	if res.Passed || res.Blocked == "" || !strings.HasPrefix(res.String(), "BLOCKED small") {
		t.Fatalf("result %v", res)
	}
}
