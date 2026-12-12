package simulator

// The scenario runner (#122) against the real simulator API and watcher,
// with only Podman faked. The gateway screen's department status, which the
// watcher reads over HTTPS, is served from the same fake container states.

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/scenario"
)

type scenarioDemo struct {
	ctl  *Controller
	fake *fake
	base string
}

// stuckFake blocks every "stop" until release is closed.
type stuckFake struct {
	*fake
	release chan struct{}
}

func (s *stuckFake) Run(ctx context.Context, args []string) (Output, error) {
	if len(args) > 0 && args[0] == "stop" {
		<-s.release
	}
	return s.fake.Run(ctx, args)
}

// startScenarioDemo serves the real API with demo set as given.
func startScenarioDemo(t *testing.T, demo bool, wrap func(*fake) Runner) *scenarioDemo {
	t.Helper()
	c, f, _ := newTestController(t)
	if wrap != nil {
		c.Podman = wrap(f)
	}
	c.Hub = NewHub(4)

	// Hospital A's screen: each department is reachable while it runs.
	screen := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		type dept struct {
			Name      string `json:"name"`
			Reachable bool   `json:"reachable"`
		}
		var out []dept
		f.mu.Lock()
		for _, d := range []string{"admission", "maternity", "laboratory", "pharmacy", "radiology", "surgery"} {
			out = append(out, dept{d, f.state["hospitals-a-"+d+"-1"] == "running"})
		}
		f.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"data": out})
	}))
	t.Cleanup(screen.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: screen.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewUnstartedServer(nil)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	srv.Config.Handler = (&API{Ctl: c, Port: port, Demo: demo}).Handler()
	srv.Start()
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() {
		(&Watcher{Ctl: c, Containers: 20 * time.Millisecond, Gateways: 50 * time.Millisecond,
			Screens: map[string]Screen{"A": {URL: screen.URL, CA: ca}}}).Run(ctx)
	})
	// Raft, as far as the stream shows it: when the leader's gateway is
	// down, the two others elect another hospital.
	wg.Go(func() {
		for ctx.Err() == nil {
			f.mu.Lock()
			if f.state["hospitals-"+strings.ToLower(f.leader)+"-gateway"] != "running" {
				f.leader = map[string]string{"A": "B", "B": "C", "C": "A"}[f.leader]
			}
			f.mu.Unlock()
			time.Sleep(20 * time.Millisecond)
		}
	})
	t.Cleanup(func() { cancel(); wg.Wait() })
	return &scenarioDemo{ctl: c, fake: f, base: srv.URL}
}

func runner(t *testing.T, base string, out *bytes.Buffer) *scenario.Runner {
	t.Helper()
	r, err := scenario.NewRunner(base, out)
	if err != nil {
		t.Fatal(err)
	}
	r.Poll = 20 * time.Millisecond
	return r
}

// Done when (#122): every scenario passes twice in a row, each time from a
// clean demo. The two that need a simulator action that does not exist yet
// are reported blocked, never passed.
func TestShippedScenariosPassTwiceFromACleanDemo(t *testing.T) {
	all, err := scenario.LoadAll("../../demo/scenarios")
	if err != nil {
		t.Fatal(err)
	}
	for round := 1; round <= 2; round++ {
		d := startScenarioDemo(t, true, nil)
		var out bytes.Buffer
		r := runner(t, d.base, &out)
		var blocked []string
		for _, f := range all {
			res := r.Run(context.Background(), f)
			switch {
			case res.Blocked != "":
				blocked = append(blocked, res.Name)
			case !res.Passed:
				t.Fatalf("round %d: %v\n%s", round, res, out.String())
			}
		}
		if strings.Join(blocked, " ") != "replayed-messages wrong-clock" {
			t.Fatalf("round %d: blocked %v", round, blocked)
		}
		t.Logf("round %d:\n%s", round, out.String())
	}
}

// A broken expectation fails, and the failure names the step that broke it.
// The break expects A to lose C, which stays reachable.
func TestBrokenExpectationNamesItsStep(t *testing.T) {
	raw, err := os.ReadFile("../../demo/scenarios/hospital-outage.yaml")
	if err != nil {
		t.Fatal(err)
	}
	broken := strings.Replace(string(raw), "    hospital: A\n    peer: B\n    state: unreachable\n", "    hospital: A\n    peer: C\n    state: unreachable\n    within: 300ms\n", 1)
	if broken == string(raw) {
		t.Fatal("the test did not break the scenario")
	}
	f, err := scenario.Parse([]byte(broken))
	if err != nil {
		t.Fatal(err)
	}
	d := startScenarioDemo(t, true, nil)
	var out bytes.Buffer
	res := runner(t, d.base, &out).Run(context.Background(), f)
	if res.Passed || res.Step != 3 || res.StepName != "A sees B unreachable" {
		t.Fatalf("result %v\n%s", res, out.String())
	}
	if !strings.Contains(res.String(), `at step 3 "A sees B unreachable"`) || !strings.Contains(out.String(), "FAIL  3 A sees B unreachable") {
		t.Fatalf("the failure does not name the step: %v\n%s", res, out.String())
	}
	// It stopped there: B was never started again.
	for _, e := range d.ctl.Log.Entries() {
		if e.Action == "start" {
			t.Fatalf("a step after the failure ran: %+v", e)
		}
	}
}

// The runner refuses a simulator that does not say the demo is on, before
// any action.
func TestRunnerRefusesWhenDemoIsOff(t *testing.T) {
	f, err := scenario.Load("../../demo/scenarios", "hospital-outage")
	if err != nil {
		t.Fatal(err)
	}
	d := startScenarioDemo(t, false, nil)
	var out bytes.Buffer
	res := runner(t, d.base, &out).Run(context.Background(), f)
	if res.Passed || res.Step != 0 || res.Err == nil || !strings.Contains(res.Err.Error(), "demo is on") {
		t.Fatalf("result %v", res)
	}
	if n := len(d.ctl.Log.Entries()); n != 0 {
		t.Fatalf("%d actions ran", n)
	}
}

// A well-formed name that the demo setup does not hold is refused before
// the first step, so it never reaches Podman.
func TestUnknownNamesNeverReachTheSimulatorActions(t *testing.T) {
	for _, text := range []string{
		"    do: stop-hospital\n    hospital: Z\n",
		"    do: stop-node\n    hospital: A\n    node: kitchen\n",
		"    do: stop-node\n    hospital: B\n    node: pharmacy\n",
		"    do: cut-link\n    hospital: A\n    peer: Q\n",
		"    do: cut-department-link\n    hospital: A\n    node: maternity\n    peer: kitchen\n",
	} {
		// The first step is harmless and valid: it must not run either.
		f, err := scenario.Parse([]byte("name: x\nsteps:\n  - name: first\n    do: stop-hospital\n    hospital: C\n  - name: s\n" + text +
			"expect:\n  - name: e\n    check: agreed\n"))
		if err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		d := startScenarioDemo(t, true, nil)
		var out bytes.Buffer
		res := runner(t, d.base, &out).Run(context.Background(), f)
		if res.Passed || res.Step != 0 || !strings.Contains(res.Err.Error(), "not in the demo setup") {
			t.Fatalf("%q: %v", text, res)
		}
		if n := len(d.ctl.Log.Entries()); n != 0 {
			t.Fatalf("%q: %d actions ran", text, n)
		}
		for _, c := range d.fake.calls() {
			if c[0] != "ps" && c[0] != "exec" && c[0] != "logs" {
				t.Fatalf("%q: podman %v", text, c)
			}
		}
	}
}

// A stuck step ends at its time limit, and the scenario fails there.
func TestTimeoutEndsAStuckStep(t *testing.T) {
	release := make(chan struct{})
	d := startScenarioDemo(t, true, func(f *fake) Runner { return &stuckFake{fake: f, release: release} })
	t.Cleanup(func() { close(release) })
	stuckAction, err := scenario.Parse([]byte("name: x\nsteps:\n  - name: stop hospital B\n    do: stop-hospital\n    hospital: B\n    within: 300ms\n" +
		"expect:\n  - name: e\n    check: agreed\n"))
	if err != nil {
		t.Fatal(err)
	}
	stuckCheck, err := scenario.Parse([]byte("name: y\nsteps:\n  - name: A sees B unreachable\n    check: state\n    type: reachability\n    hospital: A\n    peer: B\n    state: unreachable\n    within: 300ms\n" +
		"expect:\n  - name: e\n    check: agreed\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []*scenario.File{stuckCheck, stuckAction} {
		var out bytes.Buffer
		start := time.Now()
		res := runner(t, d.base, &out).Run(context.Background(), f)
		took := time.Since(start)
		if res.Passed || res.Step != 1 || !strings.Contains(res.Err.Error(), "did not finish within 300ms") {
			t.Fatalf("%s: %v", f.Name, res)
		}
		if took > 5*time.Second {
			t.Fatalf("%s: took %v", f.Name, took)
		}
	}
}

// The agreed check fails when a gateway holds an entry twice, or when the
// gateways hold different lists.
func TestAgreedCheckFailsOnDuplicateOrDifference(t *testing.T) {
	f, err := scenario.Parse([]byte("name: x\nsteps:\n  - name: settle\n    do: wait\n    for: 10ms\n" +
		"expect:\n  - name: no duplicate\n    check: agreed\n    within: 300ms\n"))
	if err != nil {
		t.Fatal(err)
	}
	for what, lines := range map[string][]string{
		"duplicate":  {"1 aa 10 bytes accepted", "2 aa 10 bytes accepted"},
		"difference": {"1 aa 10 bytes accepted", "2 cc 10 bytes accepted"},
	} {
		d := startScenarioDemo(t, true, nil)
		d.fake.mu.Lock()
		d.fake.entries["hospitals-b-gateway"] = lines
		d.fake.mu.Unlock()
		var out bytes.Buffer
		res := runner(t, d.base, &out).Run(context.Background(), f)
		if res.Passed || res.Step != 2 || res.StepName != "no duplicate" {
			t.Fatalf("%s: %v", what, res)
		}
	}
}
