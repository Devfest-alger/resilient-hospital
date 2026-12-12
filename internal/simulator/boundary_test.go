package simulator

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChunkedBodyLimitBeforeAction(t *testing.T) {
	a := startAPI(t, 4)
	req, _ := http.NewRequest(http.MethodPost, a.base+"/api/hospitals/A/nodes/pharmacy/stop", io.NopCloser(strings.NewReader(strings.Repeat("x", maxBody+1))))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("chunked body: %s", resp.Status)
	}
	for _, call := range a.fake.calls() {
		if call[0] == "stop" {
			t.Fatal("oversized body reached action")
		}
	}
}

func TestActionLogRejectsCorruption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "actions.jsonl")
	if err := os.WriteFile(path, []byte("not json\n"), 0600); err != nil {
		t.Fatal(err)
	}
	l, err := OpenActionLog(path)
	if err == nil {
		l.Close()
		t.Fatal("corrupt action log accepted")
	}
}

func TestFailedLogWriteIsNotReportedDurable(t *testing.T) {
	c, _, log := newTestController(t)
	log.Close()
	if err := c.StopNode(context.Background(), "A", "pharmacy"); err == nil {
		t.Fatal("log failure swallowed")
	}
	if len(log.Entries()) != 0 {
		t.Fatal("failed log write kept as durable entry")
	}
}

func TestPowerCutReportsWriteLaunchFailure(t *testing.T) {
	c, f, _ := newTestController(t)
	f.fail["exec"] = io.ErrUnexpectedEOF
	if err := c.PowerCut(context.Background(), "A", "gateway"); err == nil {
		t.Fatal("write launch failure was hidden")
	}
	for _, call := range f.calls() {
		if call[0] == "kill" {
			t.Fatal("killed despite write launch failure")
		}
	}
}

func TestLoopbackAliasIsStillCrossOrigin(t *testing.T) {
	a := startAPI(t, 4)
	req, _ := http.NewRequest(http.MethodPost, a.base+"/api/hospitals/A/nodes/pharmacy/stop", nil)
	req.Header.Set("Origin", "http://localhost:"+portOf(a))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("loopback alias cross origin: %s", resp.Status)
	}
}

func TestTrailingActionJSONIsRefused(t *testing.T) {
	a := startAPI(t, 4)
	if r := a.post(t, "/api/links/A/B/loss", `{"percent":10} {"percent":99}`); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("trailing JSON: %s", r.Status)
	}
}

func TestMissingGatewayDoesNotProveSameLists(t *testing.T) {
	c, f, _ := newTestController(t)
	f.set("hospitals-b-gateway", "exited")
	report, err := c.Duplicates(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if report.Same {
		t.Fatal("missing B presented as matching agreement")
	}
}

func TestDelayRefusesHostileDevice(t *testing.T) {
	c, f, _ := newTestController(t)
	c.Podman = runnerFunc(func(ctx context.Context, args []string) (Output, error) {
		if len(args) > 2 && args[2] == "ip" {
			return Output{Stdout: []byte(`[{"dev":"--all"}]`)}, nil
		}
		return f.Run(ctx, args)
	})
	if err := c.DelayHospitals(context.Background(), "A", "B", 1); err == nil {
		t.Fatal("hostile device accepted")
	}
	for _, call := range f.calls() {
		if len(call) > 2 && call[2] == "tc" {
			t.Fatal("hostile device reached tc")
		}
	}
}

func TestForeignComposeProjectIsNotControlled(t *testing.T) {
	c, _, _ := newTestController(t)
	c.Podman = runnerFunc(func(context.Context, []string) (Output, error) {
		return Output{Stdout: []byte(`[{"Names":["other-pharmacy"],"State":"running","Labels":{"com.docker.compose.project":"other","com.docker.compose.service":"a-pharmacy"}}]`)}, nil
	})
	all, err := c.Containers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 0 {
		t.Fatalf("foreign project accepted: %+v", all)
	}
}

func TestCommandOutputIsBounded(t *testing.T) {
	var output limited
	data := strings.Repeat("x", maxOutput+1)
	if n, err := output.Write([]byte(data)); err != nil || n != len(data) {
		t.Fatalf("write: %d %v", n, err)
	}
	if output.Len() != maxOutput {
		t.Fatalf("kept %d bytes", output.Len())
	}
}
