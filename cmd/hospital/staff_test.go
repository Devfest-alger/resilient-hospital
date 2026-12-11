package main

import (
	"bytes"
	"context"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestStaffInit(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	gateway := write("gateway.yaml", "hospital: B\ndepartments: [maternity]\ngateway: true\nlisten: \"127.0.0.1:8080\"\ndata: "+filepath.Join(dir, "data")+"\nnetwork: n.yaml\n")
	run := func(cfg, input string) (string, error) {
		var out bytes.Buffer
		err := runStaff(context.Background(), []string{"init", "-config", cfg, "-id", "admin-001", "-name", "Invented"}, strings.NewReader(input), &out, io.Discard)
		return out.String(), err
	}
	for name, input := range map[string]string{"none": "", "short": "abc\n"} {
		if _, err := run(gateway, input); err == nil {
			t.Errorf("%s password: accepted", name)
		}
	}
	out, err := run(gateway, "admin invented 1\n")
	if err != nil || out != "administrator admin-001 created\n" {
		t.Fatalf("%q, %v", out, err)
	}
	if _, err := run(gateway, "admin invented 1\n"); err == nil || !strings.Contains(err.Error(), "already has an administrator") {
		t.Errorf("twice: %v", err)
	}
	if err := runStaff(context.Background(), []string{"init"}, strings.NewReader(""), io.Discard, io.Discard); err == nil {
		t.Error("no arguments: accepted")
	}
}

func TestScreens(t *testing.T) {
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		routes(nil).ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	for path, want := range map[string]int{"/": 200, "/web/favicon.svg": 200, "/web/web.go": 404, "/web/src/main.tsx": 404, "/web/package.json": 404, "/x": 404} {
		if w := get(path); w.Code != want {
			t.Errorf("%s = %d, want %d", path, w.Code, want)
		}
	}
	// Every script and style the page names is served.
	page := get("/").Body.String()
	assets := regexp.MustCompile(`(?:src|href)="(/web/assets/[^"]+)"`).FindAllStringSubmatch(page, -1)
	if len(assets) == 0 {
		t.Fatalf("no assets in the page:\n%s", page)
	}
	for _, a := range assets {
		if w := get(a[1]); w.Code != 200 {
			t.Errorf("%s = %d, want 200", a[1], w.Code)
		}
	}
}
