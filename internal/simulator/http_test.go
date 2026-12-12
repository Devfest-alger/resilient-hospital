package simulator

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type testAPI struct {
	srv  *httptest.Server
	ctl  *Controller
	fake *fake
	base string
}

// startAPI serves the real API on 127.0.0.1, with the real watcher, and the
// fake standing in for podman.
func startAPI(t *testing.T, maxClients int) *testAPI {
	t.Helper()
	c, f, _ := newTestController(t)
	c.Hub = NewHub(maxClients)
	srv := httptest.NewUnstartedServer(nil)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	srv.Config.Handler = (&API{Ctl: c, Port: port}).Handler()
	srv.Start()
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { (&Watcher{Ctl: c}).Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return &testAPI{srv: srv, ctl: c, fake: f, base: srv.URL}
}

func (a *testAPI) post(t *testing.T, path, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, a.base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

// stream opens the event stream and sends each event on the channel.
func (a *testAPI) stream(t *testing.T) (<-chan Event, *http.Response) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, a.base+"/api/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); resp.Body.Close() })
	out := make(chan Event, 256)
	if resp.StatusCode != http.StatusOK {
		close(out)
		return out, resp
	}
	go func() {
		defer close(out)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			line, ok := strings.CutPrefix(sc.Text(), "data: ")
			if !ok {
				continue
			}
			var e Event
			if json.Unmarshal([]byte(line), &e) == nil {
				out <- e
			}
		}
	}()
	return out, resp
}

func waitFor(t *testing.T, events <-chan Event, within time.Duration, what string, match func(Event) bool) {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case e, ok := <-events:
			if !ok {
				t.Fatalf("stream closed before %s", what)
			}
			if match(e) {
				return
			}
		case <-deadline:
			t.Fatalf("%s: not seen within %v", what, within)
		}
	}
}

// Done when: stopping a department is seen in the stream within 5 s.
func TestStopDepartmentSeenInStreamWithin5s(t *testing.T) {
	a := startAPI(t, 4)
	events, _ := a.stream(t)
	waitFor(t, events, 5*time.Second, "pharmacy running", func(e Event) bool {
		return e.Type == "node" && e.Hospital == "A" && e.Node == "pharmacy" && e.State == "running"
	})
	began := time.Now()
	if resp := a.post(t, "/api/hospitals/A/nodes/pharmacy/stop", ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("stop: %s", resp.Status)
	}
	waitFor(t, events, 5*time.Second-time.Since(began), "pharmacy stopped", func(e Event) bool {
		return e.Type == "node" && e.Hospital == "A" && e.Node == "pharmacy" && e.State == "exited"
	})
}

// Done when: cutting B from the API makes A show B unreachable within 30 s,
// and restoring it gives no duplicate. The fake answers "hospital peers" as
// the hospitals do; the 30 s of the real tracker are not tested here.
func TestCutBShowsUnreachableWithin30sAndNoDuplicate(t *testing.T) {
	a := startAPI(t, 4)
	events, _ := a.stream(t)
	waitFor(t, events, 30*time.Second, "A sees B", func(e Event) bool {
		return e.Type == "reachability" && e.Hospital == "A" && e.Peer == "B" && e.State == "reachable"
	})
	began := time.Now()
	if resp := a.post(t, "/api/links/A/B/cut", ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("cut: %s", resp.Status)
	}
	waitFor(t, events, 30*time.Second-time.Since(began), "A shows B unreachable", func(e Event) bool {
		return e.Type == "reachability" && e.Hospital == "A" && e.Peer == "B" && e.State == "unreachable"
	})
	if resp := a.post(t, "/api/links/A/B/restore", ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("restore: %s", resp.Status)
	}
	waitFor(t, events, 30*time.Second, "A sees B again", func(e Event) bool {
		return e.Type == "reachability" && e.Hospital == "A" && e.Peer == "B" && e.State == "reachable"
	})
	resp, err := http.Get(a.base + "/api/check/duplicates")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got struct{ Data DuplicateReport }
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Data.Duplicates != 0 || !got.Data.Same {
		t.Fatalf("after restore: %+v", got.Data)
	}
}

// The stream carries leader changes, queue sizes, refusals and log lines.
func TestStreamCarriesHospitalEvents(t *testing.T) {
	a := startAPI(t, 4)
	events, _ := a.stream(t)
	waitFor(t, events, 10*time.Second, "first leader", func(e Event) bool { return e.Type == "leader" && e.Value == "B" })
	a.fake.mu.Lock()
	a.fake.leader = "C"
	a.fake.logs["hospitals-a-gateway"] = `time=2026-12-11T10:00:00Z level=WARN msg="peer refused" from=X reason="belongs to no hospital in the signed list"` + "\n" +
		`time=2026-12-11T10:00:01Z level=INFO msg="message delivered" to=B` + "\n"
	a.fake.mu.Unlock()
	waitFor(t, events, 10*time.Second, "new leader", func(e Event) bool { return e.Type == "leader" && e.Value == "C" })
	waitFor(t, events, 10*time.Second, "refusal", func(e Event) bool { return e.Type == "refusal" && strings.Contains(e.Text, "peer refused") })
}

// An event published is delivered to a connected client well within a second.
func TestStreamDeliversWithinDeadline(t *testing.T) {
	a := startAPI(t, 4)
	events, _ := a.stream(t)
	time.Sleep(100 * time.Millisecond) // the stream is subscribed
	a.ctl.Hub.Publish(Event{Type: "test", Text: "hello"})
	waitFor(t, events, time.Second, "published event", func(e Event) bool { return e.Type == "test" && e.Text == "hello" })
}

// Only a bounded number of stream clients: the next one is refused, and a
// slot comes back when a client leaves.
func TestStreamClientsAreBounded(t *testing.T) {
	a := startAPI(t, 2)
	_, r1 := a.stream(t)
	_, r2 := a.stream(t)
	if r1.StatusCode != http.StatusOK || r2.StatusCode != http.StatusOK {
		t.Fatalf("first two: %s %s", r1.Status, r2.Status)
	}
	_, r3 := a.stream(t)
	if r3.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("third client: %s, want 503", r3.Status)
	}
	r1.Body.Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := http.Get(a.base + "/api/events")
		if err != nil {
			t.Fatal(err)
		}
		code := resp.StatusCode
		resp.Body.Close()
		if code == http.StatusOK {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("a slot never came back")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// DNS rebinding: a page on evil.example that resolves to 127.0.0.1 sends its
// own name as Host. Refused, and podman never hears of it.
func TestRebindingHostIsRefused(t *testing.T) {
	a := startAPI(t, 4)
	before := len(a.fake.calls())
	for _, host := range []string{"evil.example", "evil.example:" + portOf(a), "127.0.0.1.evil.example:" + portOf(a), "127.0.0.1:1", "10.0.0.5:" + portOf(a)} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			req, _ := http.NewRequest(method, a.base+"/api/hospitals/A/nodes/pharmacy/stop", nil)
			if method == http.MethodGet {
				req, _ = http.NewRequest(method, a.base+"/api/setup", nil)
			}
			req.Host = host
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusBadRequest {
				t.Errorf("%s with Host %q: %s, want refused", method, host, resp.Status)
			}
		}
	}
	for _, call := range a.fake.calls()[before:] {
		if call[0] == "stop" {
			t.Fatalf("a refused request reached podman: %q", call)
		}
	}
	for _, host := range []string{"127.0.0.1:" + portOf(a), "localhost:" + portOf(a)} {
		req, _ := http.NewRequest(http.MethodGet, a.base+"/api/setup", nil)
		req.Host = host
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("Host %q: %s, want 200", host, resp.Status)
		}
	}
}

// CSRF: a page on another site posts to the API. Refused.
func TestCrossOriginRequestsAreRefused(t *testing.T) {
	a := startAPI(t, 4)
	cases := map[string]func(*http.Request){
		"other origin":     func(r *http.Request) { r.Header.Set("Origin", "http://evil.example") },
		"other port":       func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:1") },
		"null origin":      func(r *http.Request) { r.Header.Set("Origin", "null") },
		"cross-site fetch": func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		"form post":        func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") },
		"text post":        func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
	}
	for name, change := range cases {
		req, _ := http.NewRequest(http.MethodPost, a.base+"/api/hospitals/A/nodes/pharmacy/stop", strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		change(req)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode < 400 {
			t.Errorf("%s: %s, want refused", name, resp.Status)
		}
	}
	// The stream too: another site must not read it.
	req, _ := http.NewRequest(http.MethodGet, a.base+"/api/events", nil)
	req.Header.Set("Origin", "http://evil.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("stream from another origin: %s, want 403", resp.Status)
	}
	for _, call := range a.fake.calls() {
		if call[0] == "stop" {
			t.Fatalf("a cross-origin request reached podman: %q", call)
		}
	}
	// Same origin is allowed.
	req, _ = http.NewRequest(http.MethodPost, a.base+"/api/hospitals/A/nodes/pharmacy/stop", nil)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", a.base)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("same origin: %s", resp.Status)
	}
}

// A request body over the limit is refused before it is read in full.
func TestRequestSizeLimit(t *testing.T) {
	a := startAPI(t, 4)
	big := `{"percent": 10, "pad": "` + strings.Repeat("x", 64<<10) + `"}`
	if resp := a.post(t, "/api/links/A/B/loss", big); resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("big body: %s, want 413", resp.Status)
	}
	for _, call := range a.fake.calls() {
		if call[0] == "exec" && strings.Contains(strings.Join(call, " "), "sim_loss") {
			t.Fatalf("a refused request reached podman: %q", call)
		}
	}
	if resp := a.post(t, "/api/links/A/B/loss", `{"percent": 10}`); resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("small body: %s %s", resp.Status, body)
	}
}

// A connection that does not come from the loopback is refused, whatever its Host.
func TestNonLoopbackClientIsRefused(t *testing.T) {
	c, f, _ := newTestController(t)
	h := (&API{Ctl: c, Port: 18900}).Handler()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18900/api/hospitals/A/nodes/pharmacy/stop", nil)
	req.RemoteAddr = "192.168.1.20:5555"
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("non-loopback client: %d, want 403", w.Code)
	}
	if len(f.calls()) != 0 {
		t.Fatalf("podman was called: %q", f.calls())
	}
}

// Unknown names in the path come back as 404 and never reach podman.
func TestAPIUnknownNames(t *testing.T) {
	a := startAPI(t, 4)
	time.Sleep(50 * time.Millisecond)
	before := len(a.fake.calls())
	for _, path := range []string{"/api/hospitals/Z/stop", "/api/hospitals/A/nodes/kitchen/stop", "/api/links/A/%2E%2E/cut", "/api/hospitals/A;id/stop", "/api/hospitals/A/nodes/pharmacy/explode"} {
		resp := a.post(t, path, "")
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %s, want 404", path, resp.Status)
		}
	}
	for _, call := range a.fake.calls()[before:] {
		if call[0] != "ps" && call[0] != "exec" && call[0] != "logs" {
			t.Fatalf("a refused request reached podman: %q", call)
		}
		if call[0] == "exec" && !strings.Contains(strings.Join(call, " "), "/hospital") {
			t.Fatalf("a refused request reached podman: %q", call)
		}
	}
}

func portOf(a *testAPI) string {
	_, port, _ := net.SplitHostPort(a.srv.Listener.Addr().String())
	return port
}
