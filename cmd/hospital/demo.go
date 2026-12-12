package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/demo"
	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
	"github.com/Devfest-alger/resilient-hospital/internal/store"
)

const demoUsage = "usage: hospital demo seed -config <gateway file> -ca <ca.pem> [-story <file>, or the story on the input]"

// runDemo handles `hospital demo seed`: it loads the invented story into a
// running hospital, from its gateway. It prints every account it made, with
// its random password, for the git-ignored demo folder.
func runDemo(ctx context.Context, args []string, in io.Reader, out, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "seed" {
		return errors.New(demoUsage)
	}
	flags := flag.NewFlagSet("demo seed", flag.ContinueOnError)
	flags.SetOutput(stderr)
	cfgPath := flags.String("config", "", "the gateway's configuration file (required)")
	caPath := flags.String("ca", "", "the hospital's screen authority, ca.pem (required)")
	storyPath := flags.String("story", "-", "the story file; - reads the input")
	port := flags.String("screens-port", "8080", "the port the other nodes' screens listen on")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if *cfgPath == "" || *caPath == "" || flags.NArg() > 0 {
		return errors.New(demoUsage)
	}
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	if !cfg.Gateway {
		return staff.ErrNotGateway
	}
	var raw []byte
	if *storyPath == "-" {
		raw, err = io.ReadAll(io.LimitReader(in, 1<<20))
	} else {
		raw, err = os.ReadFile(*storyPath)
	}
	if err != nil {
		return err
	}
	story, err := demo.Parse(raw)
	if err != nil {
		return err
	}
	pem, err := os.ReadFile(*caPath)
	if err != nil {
		return err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return fmt.Errorf("%s holds no certificate", *caPath)
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}}

	// Where each department runs: here, or on a sibling's machine.
	_, listenPort, err := net.SplitHostPort(cfg.Listen)
	if err != nil {
		return err
	}
	here := "https://localhost:" + listenPort
	nodes := map[string]string{config.Gateway: here}
	for _, d := range cfg.Departments {
		nodes[d] = here
	}
	for name, s := range cfg.Siblings {
		u, err := url.Parse(s.URL)
		if err != nil {
			return err
		}
		nodes[name] = "https://" + net.JoinHostPort(u.Hostname(), *port)
	}

	statePath := filepath.Join(cfg.Data, "demo-state.json")
	lock := statePath + ".lock"
	if err := os.Mkdir(lock, 0o700); err != nil {
		return fmt.Errorf("demo seed is locked: %w", err)
	}
	defer os.Remove(lock)
	state := demoState{}
	resuming := false
	if info, err := os.Lstat(statePath); err == nil {
		if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
			return errors.New("demo state must be a private regular file")
		}
		raw, err := os.ReadFile(statePath)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &state); err != nil {
			return err
		}
		if state.Progress == nil || state.AdminPassword == "" {
			return errors.New("invalid demo state")
		}
		resuming = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	} else {
		state.AdminPassword = demo.Password()
		state.Progress = demo.NewProgress(story)
		if err := saveDemoState(statePath, &state); err != nil {
			return err
		}
	}
	admin, adminPassword := "admin-001", state.AdminPassword
	if err := firstAdmin(ctx, cfg, admin, adminPassword); err != nil {
		if !resuming || !errors.Is(err, staff.ErrHasAdmin) {
			return err
		}
	}
	s := &demo.Seeder{
		Progress: state.Progress,
		Save: func(p *demo.Progress) error {
			state.Progress = p
			return saveDemoState(statePath, &state)
		},
		Node: func(dept string) string {
			if u, ok := nodes[dept]; ok {
				return u
			}
			return here
		},
		Client: client, Admin: admin, AdminPassword: adminPassword, Wait: 60 * time.Second,
	}
	accounts, err := s.Seed(ctx, story)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "# Hospital %s. Invented accounts for the demo only.\n", cfg.Hospital)
	fmt.Fprintf(out, "%-14s %-22s %-28s %s\n", "id", "name", "role", "password")
	fmt.Fprintf(out, "%-14s %-22s %-28s %s\n", admin, "Administrateur Exemple", "administrator:gateway", adminPassword)
	for _, a := range accounts {
		fmt.Fprintf(out, "%-14s %-22s %-28s %s\n", a.ID, a.Name, a.Roles, a.Password)
	}
	return nil
}

// firstAdmin creates the hospital's first administrator, as "hospital staff
// init" does, beside the running node.
func firstAdmin(ctx context.Context, cfg *config.Config, id, password string) error {
	db, err := store.Open(ctx, filepath.Join(cfg.Data, store.File))
	if err != nil {
		return err
	}
	defer db.Close()
	log, err := feed.OpenLog(ctx, db, cfg.Hospital, cfg.Name(), nil)
	if err != nil {
		return err
	}
	trail, err := audit.Open(filepath.Join(cfg.Data, node.AuditFile))
	if err != nil {
		return err
	}
	defer trail.Close()
	return staff.New(cfg, db, log, trail, nil).First(ctx, id, "Administrateur Exemple", password)
}

type demoState struct {
	AdminPassword string
	Progress      *demo.Progress
}

func saveDemoState(path string, state *demoState) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".demo-state-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(raw)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
