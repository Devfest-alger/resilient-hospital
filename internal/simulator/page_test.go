package simulator

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The simulation screen (#121) served beside the API: its own files only,
// with a strict policy, behind the same checks as the API.
func TestPageIsServedBesideTheAPI(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html><title>sim</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assets", "app.js"), []byte("console.log(1)"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, _, _ := newTestController(t)
	srv := httptest.NewUnstartedServer(nil)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	srv.Config.Handler = (&API{Ctl: c, Port: port, Demo: true, Page: dir}).Handler()
	srv.Start()
	t.Cleanup(srv.Close)

	get := func(path, host string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		if host != "" {
			req.Host = host
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp, string(body)
	}

	resp, body := get("/", "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "<title>sim</title>") {
		t.Fatalf("GET /: %d %q", resp.StatusCode, body)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("GET /: policy %q", csp)
	}
	if resp, _ := get("/assets/app.js", ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /assets/app.js: %d", resp.StatusCode)
	}
	if resp, body := get("/assets/", ""); resp.StatusCode != http.StatusNotFound || strings.Contains(body, "app.js") {
		t.Fatalf("a folder is listed: %d %q", resp.StatusCode, body)
	}
	if resp, _ := get("/api/nothing", ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /api/nothing: %d, want the API's 404, not the page", resp.StatusCode)
	}
	if resp, body := get("/api/demo", ""); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"demo":true`) {
		t.Fatalf("GET /api/demo: %d %q", resp.StatusCode, body)
	}
	if resp, _ := get("/", "evil.example:1234"); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("GET / with another host: %d, want 403", resp.StatusCode)
	}
}

func TestNoPageWithoutTheSetting(t *testing.T) {
	c, _, _ := newTestController(t)
	srv := httptest.NewUnstartedServer(nil)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	srv.Config.Handler = (&API{Ctl: c, Port: port}).Handler()
	srv.Start()
	t.Cleanup(srv.Close)
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET / without page: %d, want 404", resp.StatusCode)
	}
}

func TestConfigPageIsRelativeToTheFile(t *testing.T) {
	raw := []byte("demo: true\nlisten: \"127.0.0.1:0\"\ncompose: [c.yaml]\nactions: a.jsonl\npage: ../../story/dist\n")
	c, err := ParseConfig(raw, filepath.FromSlash("/demo/simulator"))
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.FromSlash("/story/dist"); c.Page != want {
		t.Fatalf("page %q, want %q", c.Page, want)
	}
}
