package simulator

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func newTestController(t *testing.T) (*Controller, *fake, *ActionLog) {
	t.Helper()
	f := newFake()
	log, err := OpenActionLog(filepath.Join(t.TempDir(), "generated", "actions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { log.Close() })
	return &Controller{Topo: demoTopology(t), Podman: f, Log: log, Hub: NewHub(4)}, f, log
}

// hostile names, as a caller of the API could send them.
var hostile = []string{"", "Z", "a", "A;rm -rf /", "../A", "A\n", "--all", "-A", "$(id)", "A B", "hospitals-a-gateway", "gateway;id", "..", "/etc/passwd", "ADMISSION", strings.Repeat("A", 300)}

// An unknown or malicious name is refused, and podman never hears of it.
func TestUnknownNamesNeverReachPodman(t *testing.T) {
	c, f, _ := newTestController(t)
	ctx := context.Background()
	for _, bad := range hostile {
		for what, err := range map[string]error{
			"stop hospital":    c.StopHospital(ctx, bad),
			"start hospital":   c.StartHospital(ctx, bad),
			"delete hospital":  c.DeleteHospital(ctx, bad, bad),
			"stop node":        c.StopNode(ctx, "A", bad),
			"stop node in":     c.StopNode(ctx, bad, "gateway"),
			"start node":       c.StartNode(ctx, "A", bad),
			"power cut":        c.PowerCut(ctx, "A", bad),
			"cut hospitals":    c.CutHospitals(ctx, "A", bad),
			"cut hospitals 2":  c.CutHospitals(ctx, bad, "B"),
			"restore":          c.RestoreHospitals(ctx, bad, "B"),
			"loss":             c.LossHospitals(ctx, "A", bad, 10),
			"cut departments":  c.CutDepartments(ctx, "A", "maternity", bad),
			"cut departments2": c.CutDepartments(ctx, bad, "maternity", "laboratory"),
			"restore depts":    c.RestoreDepartments(ctx, "A", bad, "laboratory"),
		} {
			if !errors.Is(err, ErrUnknown) {
				t.Errorf("%s %q: %v, want ErrUnknown", what, bad, err)
			}
		}
	}
	if calls := f.calls(); len(calls) != 0 {
		t.Fatalf("podman was called with a refused name: %q", calls)
	}
}

// Nonsense that uses known names is refused too, before podman.
func TestBadRequestsNeverReachPodman(t *testing.T) {
	c, f, _ := newTestController(t)
	ctx := context.Background()
	for what, err := range map[string]error{
		"cut itself":         c.CutHospitals(ctx, "A", "A"),
		"loss 0":             c.LossHospitals(ctx, "A", "B", 0),
		"loss 100":           c.LossHospitals(ctx, "A", "B", 100),
		"loss -5":            c.LossHospitals(ctx, "A", "B", -5),
		"department in B":    c.CutDepartments(ctx, "B", "gateway", "gateway"),
		"same department":    c.CutDepartments(ctx, "A", "maternity", "maternity"),
		"delete unconfirmed": c.DeleteHospital(ctx, "A", "B"),
	} {
		if !errors.Is(err, ErrBadRequest) {
			t.Errorf("%s: %v, want ErrBadRequest", what, err)
		}
	}
	if calls := f.calls(); len(calls) != 0 {
		t.Fatalf("podman was called: %q", calls)
	}
}

// Every command is an argument array for podman: no shell, and every
// container, volume and image is one the demo setup names.
func TestCommandsAreArgumentArraysWithoutShell(t *testing.T) {
	c, f, _ := newTestController(t)
	ctx := context.Background()
	steps := []error{
		c.StopNode(ctx, "A", "pharmacy"),
		c.StartNode(ctx, "A", "pharmacy"),
		c.StopHospital(ctx, "B"),
		c.StartHospital(ctx, "B"),
		c.PowerCut(ctx, "C", "gateway"),
		c.StartNode(ctx, "C", "gateway"),
		c.CutHospitals(ctx, "A", "B"),
		c.LossHospitals(ctx, "A", "C", 30),
		c.RestoreHospitals(ctx, "A", "B"),
		c.CutDepartments(ctx, "A", "maternity", "laboratory"),
		c.RestoreDepartments(ctx, "A", "maternity", "laboratory"),
		c.DeleteHospital(ctx, "C", "C"),
	}
	for i, err := range steps {
		if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	allowed := map[string]bool{}
	for _, h := range c.Topo.Hospitals {
		for _, n := range h.Nodes {
			allowed[n.Container] = true
		}
		allowed[h.Nebula] = true
		for _, v := range h.Volumes {
			allowed[v] = true
		}
	}
	for _, d := range []string{"admission", "maternity", "laboratory", "pharmacy", "radiology", "surgery"} {
		allowed["hospitals-a-"+d+"-1"] = true
	}
	for _, call := range f.calls() {
		for _, a := range call {
			if a == "sh" || a == "bash" || a == "-c" || strings.ContainsAny(a, "`$|&\n") {
				t.Fatalf("shell-like argument %q in %q", a, call)
			}
		}
		switch call[0] {
		case "stop", "start", "kill", "rm":
			for _, a := range call[1:] {
				if !strings.HasPrefix(a, "-") && a != "KILL" && a != "5" && a != "0" && !allowed[a] {
					t.Errorf("%s on %q, not in the demo setup", call[0], a)
				}
			}
		case "volume":
			for _, v := range call[3:] {
				if !allowed[v] {
					t.Errorf("volume rm on %q, not in the demo setup", v)
				}
			}
		case "exec":
			target := call[1]
			if target == "-d" {
				target = call[2]
			}
			if !allowed[target] {
				t.Errorf("exec in %q, not in the demo setup", target)
			}
		case "run":
			if !slices.Equal(call[:9], []string{"run", "--rm", "--network", call[3], "--cap-add", "NET_ADMIN", "--entrypoint", "nft", c.Topo.HelperImage}) || !allowed[strings.TrimPrefix(call[3], "container:")] {
				t.Errorf("helper run %q", call)
			}
		}
	}
	if !f.volumes["hospital-c-gateway"] || !f.volumes["hospital-c-tls"] || f.volumes["hospital-a-gateway"] {
		t.Errorf("deleted volumes %v, want C's only", f.volumes)
	}
	if _, ok := f.state["hospitals-c-gateway"]; ok {
		t.Error("C's gateway still exists after delete")
	}
}

// Stopping a gateway stops its Nebula first, and starting it starts Nebula
// after, because Nebula lives in the gateway's network.
func TestGatewayAndNebulaMoveTogether(t *testing.T) {
	c, f, _ := newTestController(t)
	ctx := context.Background()
	if err := c.StopNode(ctx, "B", "gateway"); err != nil {
		t.Fatal(err)
	}
	if err := c.StartNode(ctx, "B", "gateway"); err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, call := range f.calls() {
		if call[0] == "stop" || call[0] == "start" {
			order = append(order, strings.Join(call, " "))
		}
	}
	want := []string{"stop --time 5 hospitals-b-nebula hospitals-b-gateway", "start hospitals-b-gateway", "start hospitals-b-nebula"}
	if !slices.Equal(order, want) {
		t.Fatalf("order %q, want %q", order, want)
	}
}

// Cutting A from B drops B's traffic on both machines; restoring removes it.
func TestCutAndRestoreHospitals(t *testing.T) {
	c, f, _ := newTestController(t)
	ctx := context.Background()
	if err := c.CutHospitals(ctx, "A", "B"); err != nil {
		t.Fatal(err)
	}
	if !f.hasTable("hospitals-a-nebula", "sim_cut_b") || !f.hasTable("hospitals-b-nebula", "sim_cut_a") {
		t.Fatalf("tables after cut: %v", f.tables)
	}
	if f.hasTable("hospitals-c-nebula", "sim_cut_a") {
		t.Fatal("C was cut too")
	}
	var script string
	for _, call := range f.calls() {
		if call[0] == "exec" && call[1] == "hospitals-a-nebula" {
			script = strings.Join(call[2:], " ")
		}
	}
	if !strings.Contains(script, "ip saddr 10.89.44.12 drop") || !strings.Contains(script, "ip daddr 10.89.44.12 drop") {
		t.Fatalf("A's rules do not drop B's address: %s", script)
	}
	if err := c.RestoreHospitals(ctx, "B", "A"); err != nil {
		t.Fatal(err)
	}
	if f.hasTable("hospitals-a-nebula", "sim_cut_b") || f.hasTable("hospitals-b-nebula", "sim_cut_a") {
		t.Fatalf("tables after restore: %v", f.tables)
	}
}

func TestLossBetweenHospitals(t *testing.T) {
	c, f, _ := newTestController(t)
	if err := c.LossHospitals(context.Background(), "A", "C", 25); err != nil {
		t.Fatal(err)
	}
	if !f.hasTable("hospitals-a-nebula", "sim_loss_c") || !f.hasTable("hospitals-c-nebula", "sim_loss_a") {
		t.Fatalf("tables %v", f.tables)
	}
	last := f.calls()[len(f.calls())-1]
	if !strings.Contains(strings.Join(last, " "), "numgen random mod 100 < 25 drop") {
		t.Fatalf("no random drop: %q", last)
	}
}

// A department link is cut inside the hospital, by address, on both nodes.
func TestCutDepartments(t *testing.T) {
	c, f, _ := newTestController(t)
	if err := c.CutDepartments(context.Background(), "A", "maternity", "laboratory"); err != nil {
		t.Fatal(err)
	}
	if !f.hasTable("hospitals-a-maternity-1", "sim_cut_laboratory") || !f.hasTable("hospitals-a-laboratory-1", "sim_cut_maternity") {
		t.Fatalf("tables %v", f.tables)
	}
	joined := ""
	for _, call := range f.calls() {
		joined += strings.Join(call, " ") + "\n"
	}
	if !strings.Contains(joined, "ip daddr 10.89.45.4 drop") || !strings.Contains(joined, "ip daddr 10.89.45.3 drop") {
		t.Fatalf("rules do not name the other's address:\n%s", joined)
	}
}

// An address podman reports outside the hospital's own network is refused.
func TestCutDepartmentsRefusesForeignAddress(t *testing.T) {
	c, f, _ := newTestController(t)
	c.Podman = runnerFunc(func(ctx context.Context, args []string) (Output, error) {
		if args[0] == "inspect" {
			return Output{Stdout: []byte(`{"other":{"IPAddress":"10.89.44.12"}}`)}, nil
		}
		return f.Run(ctx, args)
	})
	if err := c.CutDepartments(context.Background(), "A", "maternity", "laboratory"); err == nil {
		t.Fatal("a foreign address was used")
	}
	for _, call := range f.calls() {
		if call[0] == "run" {
			t.Fatalf("a rule was set: %q", call)
		}
	}
}

// Every action is in the log with its time, and on the stream.
func TestActionLogRecordsTimeAndAction(t *testing.T) {
	c, f, log := newTestController(t)
	events, cancel, ok := c.Hub.Subscribe()
	if !ok {
		t.Fatal("no stream slot")
	}
	defer cancel()
	before := time.Now()
	if err := c.StopNode(context.Background(), "A", "pharmacy"); err != nil {
		t.Fatal(err)
	}
	f.fail["start"] = errors.New("podman: boom")
	if err := c.StartNode(context.Background(), "A", "pharmacy"); err == nil {
		t.Fatal("a failed start was reported as done")
	}
	got := log.Entries()
	if len(got) != 2 {
		t.Fatalf("%d entries, want 2: %+v", len(got), got)
	}
	if got[0].Action != "stop" || got[0].Target != "A/pharmacy" || got[0].Error != "" {
		t.Errorf("first entry %+v", got[0])
	}
	if got[0].Time.Before(before) || got[0].Time.After(time.Now()) {
		t.Errorf("time %v not when the action ran", got[0].Time)
	}
	if got[1].Action != "start" || got[1].Error == "" {
		t.Errorf("a failure is not logged as one: %+v", got[1])
	}
	raw, err := os.ReadFile(log.path)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(raw), "\n"); lines != 2 || !strings.Contains(string(raw), `"action":"stop"`) || !strings.Contains(string(raw), `"time":"`) {
		t.Fatalf("file:\n%s", raw)
	}
	if info, _ := os.Stat(log.path); info.Mode().Perm() != 0o600 {
		t.Errorf("log file mode %v, want 0600", info.Mode().Perm())
	}
	select {
	case e := <-events:
		if e.Type != "action" || !strings.Contains(e.Text, "stop A/pharmacy") {
			t.Errorf("stream event %+v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("the action is not on the stream")
	}
	// The log is kept across restarts of the simulator.
	log2, err := OpenActionLog(log.path)
	if err != nil {
		t.Fatal(err)
	}
	defer log2.Close()
	if len(log2.Entries()) != 2 {
		t.Fatalf("after reopening: %d entries", len(log2.Entries()))
	}
}

// No duplicate: every gateway's agreed list has each entry once, and they match.
func TestDuplicatesCheck(t *testing.T) {
	c, f, _ := newTestController(t)
	got, err := c.Duplicates(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !got.Same || got.Duplicates != 0 {
		t.Fatalf("clean lists reported as %+v", got)
	}
	f.entries["hospitals-b-gateway"] = append(f.entries["hospitals-b-gateway"], "3 aa 10 bytes accepted")
	got, err = c.Duplicates(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Same || got.Duplicates != 1 {
		t.Fatalf("a duplicate on B reported as %+v", got)
	}
}

type runnerFunc func(context.Context, []string) (Output, error)

func (r runnerFunc) Run(ctx context.Context, args []string) (Output, error) { return r(ctx, args) }

// An action, once started, is not cut in half when the caller hangs up: a
// link cut on one side only would leave the demo in a state nobody asked for.
func TestActionFinishesWhenCallerLeaves(t *testing.T) {
	c, f, _ := newTestController(t)
	c.Podman = runnerFunc(func(ctx context.Context, args []string) (Output, error) {
		if err := ctx.Err(); err != nil {
			return Output{}, err
		}
		return f.Run(ctx, args)
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.CutHospitals(ctx, "A", "B"); err != nil {
		t.Fatalf("cut after the caller left: %v", err)
	}
	if !f.hasTable("hospitals-a-nebula", "sim_cut_b") || !f.hasTable("hospitals-b-nebula", "sim_cut_a") {
		t.Fatalf("cut on one side only: %v", f.tables)
	}
}
