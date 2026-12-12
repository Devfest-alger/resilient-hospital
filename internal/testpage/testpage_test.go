package testpage

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/network/queue"
	"github.com/Devfest-alger/resilient-hospital/internal/network/status"
)

type fake struct {
	cut  bool
	sent []queue.Outgoing
}

func page(t *testing.T, demo bool) (*httptest.Server, *fake) {
	f := &fake{}
	s := &Server{
		Hospital: "A", Demo: demo, Side: []string{"http://127.0.0.1:8081", "http://127.0.0.1:8082"},
		Peers: func(context.Context) ([]status.Peer, error) {
			return []status.Peer{{Name: "B", Reachable: !f.cut, LastSeen: time.Now()}}, nil
		},
		Send: func(_ context.Context, to string, text []byte) (string, error) {
			f.sent = append(f.sent, queue.Outgoing{To: to, Kind: queue.KindNote, Body: text, State: queue.Waiting})
			return "m-1", nil
		},
		Sent: func(context.Context) ([]queue.Outgoing, error) { return f.sent, nil },
		Received: func(context.Context) ([]queue.Incoming, error) {
			return []queue.Incoming{{From: "B", Kind: queue.KindNote, Body: []byte("<script>alert(1)</script>")}, {From: "B", Kind: "other"}}, nil
		},
		Cut: func(on bool) { f.cut = on }, IsCut: func() bool { return f.cut },
	}
	srv := httptest.NewUnstartedServer(nil)
	s.Listen = srv.Listener.Addr().String()
	srv.Config.Handler = s.Handler()
	srv.Start()
	t.Cleanup(srv.Close)
	return srv, f
}

func post(t *testing.T, url, path, body string, header map[string]string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func state(t *testing.T, url string) State {
	t.Helper()
	res, err := http.Get(url + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var s State
	json.NewDecoder(res.Body).Decode(&s)
	return s
}

func TestSendAndSee(t *testing.T) {
	srv, f := page(t, true)
	if code := post(t, srv.URL, "/api/send", `{"to":"B","text":"invented hello"}`, nil); code != http.StatusOK {
		t.Fatalf("send: %d", code)
	}
	s := state(t, srv.URL)
	if s.Hospital != "A" || len(s.Peers) != 1 || !s.Peers[0].Reachable || len(s.Sent) != 1 || s.Sent[0].State != "waiting" {
		t.Errorf("%+v", s)
	}
	if len(s.Received) != 1 {
		t.Errorf("only notes: %+v", s.Received)
	}
	for _, bad := range []string{`{"to":"A","text":"x"}`, `{"to":"B","text":"  "}`, `{"to":"B","text":"` + strings.Repeat("x", 501) + `"}`, `{"to":"B","text":"x","more":1}`} {
		if code := post(t, srv.URL, "/api/send", bad, nil); code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, code)
		}
	}
	if len(f.sent) != 1 {
		t.Errorf("%d sent", len(f.sent))
	}
}

// Done when: <script>alert(1)</script> shows that text and runs nothing.
func TestReceivedTextIsNeverHTML(t *testing.T) {
	srv, _ := page(t, false)
	if got := state(t, srv.URL).Received[0].Text; got != "<script>alert(1)</script>" {
		t.Errorf("the text itself: %q", got)
	}
	// The page sets text with textContent only, never as HTML.
	js, _ := os.ReadFile("static/page.js")
	for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval("} {
		if strings.Contains(string(js), bad) {
			t.Errorf("page.js uses %s", bad)
		}
	}
	// And no inline script may run at all.
	res, _ := http.Get(srv.URL + "/")
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	csp := res.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'self'") || strings.Contains(csp, "unsafe-inline") {
		t.Errorf("CSP %q", csp)
	}
}

// Done when: with demo false, the switch is absent and its address refused.
func TestTheSwitchOnlyWithDemo(t *testing.T) {
	srv, f := page(t, false)
	if code := post(t, srv.URL, "/api/cut", `{"cut":true}`, nil); code != http.StatusNotFound || f.cut {
		t.Errorf("demo off: %d, cut %v", code, f.cut)
	}
	if state(t, srv.URL).Demo {
		t.Error("the page shows the switch")
	}
	srv, f = page(t, true)
	if code := post(t, srv.URL, "/api/cut", `{"cut":true}`, nil); code != http.StatusOK || !f.cut || !state(t, srv.URL).Cut {
		t.Errorf("demo on: %d", code)
	}
}

// Another site's page cannot send or cut through the browser.
func TestAnotherSiteCannotAct(t *testing.T) {
	srv, f := page(t, true)
	if code := post(t, srv.URL, "/api/cut", `{"cut":true}`, map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://example.invalid"}); code != http.StatusForbidden || f.cut {
		t.Errorf("cross-site cut: %d", code)
	}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/send", strings.NewReader(`to=B&text=x`))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, _ := http.DefaultClient.Do(req)
	res.Body.Close()
	if res.StatusCode != http.StatusUnsupportedMediaType || len(f.sent) != 0 {
		t.Errorf("a form: %d", res.StatusCode)
	}
}

// A site that points its own name at 127.0.0.1 (DNS rebinding) is refused,
// for reading and for acting; 127.0.0.1 and localhost on the page's ports work.
func TestOnlyKnownHostNames(t *testing.T) {
	srv, f := page(t, true)
	_, port, _ := strings.Cut(strings.TrimPrefix(srv.URL, "http://"), ":")
	for _, host := range []string{"evil.example", "evil.example:" + port, "10.89.45.250:" + port, "127.0.0.1:9999"} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			path := "/api/state"
			if method == http.MethodPost {
				path = "/api/cut"
			}
			req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(`{"cut":true}`))
			req.Host = host
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", "http://"+host) // the same origin, after rebinding
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != http.StatusMisdirectedRequest {
				t.Errorf("%s %s as %s: %d", method, path, host, res.StatusCode)
			}
		}
	}
	if f.cut {
		t.Fatal("cut through a rebinding")
	}
	for _, host := range []string{"127.0.0.1:" + port, "localhost:" + port, "127.0.0.1:8082", "LOCALHOST:8081"} {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/state", nil)
		req.Host = host
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Errorf("%s: %d", host, res.StatusCode)
		}
	}
}
