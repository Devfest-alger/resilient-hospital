package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
)

// hospitalB writes the configuration of a one-node hospital, as B or C.
func hospitalB(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "b.yaml")
	text := fmt.Sprintf("hospital: B\ndepartments: [%s]\ngateway: true\nlisten: \"127.0.0.1:8080\"\ndata: %q\nnetwork: n.yaml\n",
		strings.Join(config.Departments, ", "), filepath.ToSlash(data))
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func backupCmd(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	err := runBackup(context.Background(), args, &out, io.Discard)
	return out.String(), err
}

func counts(t *testing.T, n *node.Node) (patients, requests int) {
	t.Helper()
	n.DB.QueryRow(`SELECT COUNT(*) FROM patients`).Scan(&patients)
	n.DB.QueryRow(`SELECT COUNT(*) FROM requests`).Scan(&requests)
	return
}

// Done when: restore on an empty machine, and patients, requests and audit
// are back, and the audit check passes. The backup is made while the node
// works, and holds no private key.
func TestBackupAndRestoreANode(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	cfg := hospitalB(t, data)
	c, err := config.Load(cfg)
	if err != nil {
		t.Fatal(err)
	}
	n, err := node.Open(ctx, c, nil, node.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"node.key", "hospital.key"} {
		if err := os.WriteFile(filepath.Join(data, private), []byte("PRIVATE KEY"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	register := func(i int) {
		p, err := n.Hospital.Register(ctx, "clerk-1", hospital.Identity{
			NameFR: fmt.Sprintf("Patiente Inventée %d", i), Sex: "F", BirthDate: "1990-01-01",
		})
		if err != nil {
			t.Error(err)
			return
		}
		if i%3 == 0 {
			if _, err := n.Hospital.Send(ctx, "doctor-1", hospital.RequestIn{Patient: p.ID, Kind: "lab", From: "maternity", Priority: "normal", Reason: "invented"}); err != nil {
				t.Error(err)
			}
		}
		if _, err := n.Audit.Append(ctx, audit.Record{Who: "clerk-1", Role: "admission_clerk", Patient: p.ID, Action: "register", Decision: audit.Allowed}); err != nil {
			t.Error(err)
		}
	}
	for i := 1; i <= 12; i++ {
		register(i)
	}

	public, err := backupCmd(t, "keygen", "-out", filepath.Join(dir, "backup.key"))
	if err != nil {
		t.Fatal(err)
	}
	public = strings.TrimSpace(public)
	if _, err := backupCmd(t, "keygen", "-out", filepath.Join(dir, "backup.key")); err == nil {
		t.Fatal("keygen replaced a private key")
	}

	// The node keeps working while the backup is made.
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 100; ; i++ {
			select {
			case <-stop:
				return
			default:
				register(i)
			}
		}
	}()
	file := filepath.Join(dir, "b.backup")
	created, err := backupCmd(t, "create", "-config", cfg, "-recipient", public, "-out", file)
	close(stop)
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(created, "private keys left out, keep them offline: hospital.key, node.key") {
		t.Fatalf("create said:\n%s", created)
	}
	before := n.Log.Source()
	n.Close()

	// The machine is lost. A new one gets the configuration and the backup.
	restored, err := backupCmd(t, "restore", "-config", hospitalB(t, data+"-new"), "-identity", filepath.Join(dir, "backup.key"), "-from", file)
	if err != nil {
		t.Fatalf("%v\n%s", err, restored)
	}
	for _, want := range []string{"audit chain intact", "put back by hand, from the offline copy: hospital.key, node.key", "new life: B.gateway."} {
		if !strings.Contains(restored, want) {
			t.Errorf("restore did not say %q:\n%s", want, restored)
		}
	}
	for _, private := range []string{"node.key", "hospital.key"} {
		if _, err := os.Stat(filepath.Join(data+"-new", private)); err == nil {
			t.Errorf("%s came back from the backup", private)
		}
	}

	c2, err := config.Load(hospitalB(t, data+"-new"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := node.Open(ctx, c2, nil, node.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	patients, requests := counts(t, m)
	said := regexp.MustCompile(`patients: (\d+)\nrequests: (\d+)`).FindStringSubmatch(restored)
	if patients < 12 || requests < 4 || said == nil || said[1] != fmt.Sprint(patients) || said[2] != fmt.Sprint(requests) {
		t.Fatalf("restored %d patients and %d requests; restore said %v", patients, requests, said)
	}
	lines, _, err := m.Audit.Check(ctx)
	if err != nil || lines < 12 {
		t.Fatalf("audit check: %d lines, %v", lines, err)
	}
	if m.Log.Source() == before {
		t.Fatal("the restored node kept its old life")
	}
	if _, err := m.Hospital.Register(ctx, "clerk-1", hospital.Identity{NameFR: "Après Restauration", Sex: "M", BirthDate: "1980-05-05"}); err != nil {
		t.Fatalf("the restored node cannot work: %v", err)
	}
}

func TestRestoreRefusesAnotherNodesBackup(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfg := hospitalB(t, filepath.Join(dir, "data"))
	c, _ := config.Load(cfg)
	n, err := node.Open(ctx, c, nil, node.Options{})
	if err != nil {
		t.Fatal(err)
	}
	n.Close()
	public, err := backupCmd(t, "keygen", "-out", filepath.Join(dir, "k"))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "b.backup")
	if _, err := backupCmd(t, "create", "-config", cfg, "-recipient", strings.TrimSpace(public), "-out", file); err != nil {
		t.Fatal(err)
	}
	// Hospital C's configuration, with B's backup.
	other := filepath.Join(dir, "c.yaml")
	text, _ := os.ReadFile(hospitalB(t, filepath.Join(dir, "c-data")))
	os.WriteFile(other, []byte(strings.Replace(string(text), "hospital: B", "hospital: C", 1)), 0o600)
	if out, err := backupCmd(t, "restore", "-config", other, "-identity", filepath.Join(dir, "k"), "-from", file); err == nil {
		t.Fatalf("C restored B's backup:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "c-data")); err == nil {
		t.Fatal("a refused restore left data behind")
	}
}

func TestBackupRefusesPassphrases(t *testing.T) {
	dir := t.TempDir()
	cfg := hospitalB(t, filepath.Join(dir, "data"))
	if _, err := backupCmd(t, "create", "-config", cfg, "-recipient", "my secret passphrase", "-out", filepath.Join(dir, "x")); err == nil {
		t.Fatal("a passphrase was taken as a key")
	}
	os.WriteFile(filepath.Join(dir, "pass.txt"), []byte("my secret passphrase\n"), 0o600)
	if _, err := backupCmd(t, "restore", "-config", cfg, "-identity", filepath.Join(dir, "pass.txt"), "-from", filepath.Join(dir, "x")); err == nil {
		t.Fatal("a passphrase was taken as a key")
	}
	for _, args := range [][]string{nil, {"destroy"}, {"create"}, {"restore", "-config", cfg}} {
		if _, err := backupCmd(t, args...); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
}
