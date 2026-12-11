package node

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/nodetls"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

// Done when: everything else stopped, sign-in still works. Three real nodes,
// with mutual TLS between them.
func TestSignInWithEverythingElseOff(t *testing.T) {
	names := []string{"gateway", "maternity", "pharmacy"}
	dirs, prints, lns := map[string]string{}, map[string]string{}, map[string]net.Listener{}
	for _, n := range names {
		dirs[n] = filepath.Join(t.TempDir(), n)
		fp, _, err := nodetls.Generate(dirs[n], n)
		if err != nil {
			t.Fatal(err)
		}
		prints[n] = fp
		if lns[n], err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
	}
	nodes, stop := map[string]*Node{}, map[string]func(){}
	for _, n := range names {
		cfg := &config.Config{Hospital: "A", Data: dirs[n], Siblings: map[string]config.Sibling{}}
		if n == "gateway" {
			cfg.Gateway = true
		} else {
			cfg.Departments = []string{n}
		}
		for _, o := range names {
			if o != n {
				cfg.Siblings[o] = config.Sibling{URL: "https://" + lns[o].Addr().String(), Fingerprint: prints[o]}
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		node, err := Open(ctx, cfg, nil, Options{Every: 10 * time.Millisecond, MaxWait: 50 * time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		h, tc := node.NodePort()
		srv := &http.Server{Handler: h}
		go srv.Serve(tls.NewListener(lns[n], tc))
		done := make(chan struct{})
		go func() { defer close(done); node.Run(ctx) }()
		stopped := false
		stop[n] = func() {
			if !stopped {
				stopped = true
				cancel()
				srv.Close()
				<-done
				node.Close()
			}
		}
		t.Cleanup(stop[n])
		nodes[n] = node
	}

	ctx := context.Background()
	const password = "nurse invented 1"
	g := nodes["gateway"].Staff
	if err := g.First(ctx, "admin-001", "Invented Admin", "admin invented 1"); err != nil {
		t.Fatal(err)
	}
	if err := g.Save(ctx, "admin-001", staff.Account{ID: "staff-017", Name: "Invented Nurse", Roles: []staff.RoleIn{{Role: "nurse", Department: "maternity"}}}, password, false); err != nil {
		t.Fatal(err)
	}

	// Wait for the account to arrive, without using up the five tries.
	deadline := time.Now().Add(20 * time.Second)
	for {
		var n int
		if err := nodes["maternity"].DB.QueryRow(`SELECT COUNT(*) FROM staff`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the account did not reach maternity")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, _, err := nodes["pharmacy"].Staff.SignIn(ctx, "staff-017", password); err != staff.ErrSignIn {
		t.Errorf("pharmacy: %v", err)
	}

	stop["gateway"]()
	stop["pharmacy"]()
	post := func(origin string) int {
		r := httptest.NewRequest("POST", "https://maternity.local/api/session", strings.NewReader(`{"id":"staff-017","password":"`+password+`"}`))
		r.Header.Set("Content-Type", "application/json")
		if origin != "" {
			r.Header.Set("Origin", origin)
			r.Header.Set("Sec-Fetch-Site", "same-site")
		}
		w := httptest.NewRecorder()
		nodes["maternity"].API().ServeHTTP(w, r)
		return w.Code
	}
	if code := post(""); code != 200 {
		t.Errorf("maternity alone: %d", code)
	}
	if code := post("https://maternity.local:18084"); code != 403 {
		t.Errorf("a page on another port acted here: %d", code)
	}
}
