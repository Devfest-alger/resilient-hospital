package demo

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
)

const storyFile = "../../demo/data/story.yaml"

func story(t *testing.T) *Story {
	t.Helper()
	raw, err := os.ReadFile(storyFile)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Done when: no real name, national number or phone number in the data.
func TestStoryHoldsNothingReal(t *testing.T) {
	raw, err := os.ReadFile(storyFile)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	// Any long number is a national number: it must start with 000000.
	for _, n := range regexp.MustCompile(`\d{9,}`).FindAllString(text, -1) {
		if !strings.HasPrefix(n, "000000") {
			t.Errorf("%s looks like a real national number", n)
		}
	}
	// Algerian phone numbers: 05, 06, 07 then 8 digits, or +213.
	if m := regexp.MustCompile(`(\+213|\b0[567]\d{8}\b)`).FindString(text); m != "" {
		t.Errorf("%s looks like a phone number", m)
	}
	s := story(t)
	for _, p := range s.Staff {
		if !strings.HasSuffix(p.Name, "Exemple") {
			t.Errorf("staff name %q is not marked as invented", p.Name)
		}
	}
	for _, st := range s.Steps {
		for _, key := range []string{"name_fr", "name_ar"} {
			name, _ := st.Body[key].(string)
			if name != "" && !strings.HasSuffix(name, "Exemple") && !strings.HasSuffix(name, "مثال") {
				t.Errorf("patient name %q is not marked as invented", name)
			}
		}
	}
}

func TestParseRefusesBrokenStories(t *testing.T) {
	for name, text := range map[string]string{
		"unknown field":    "staff: []\nsteps: []\nextra: 1\n",
		"unknown person":   "staff: []\nsteps: [{as: x-1, post: /api/patients}]\n",
		"bad role":         "staff: [{id: a-1, name: A Exemple, roles: [nurse]}]\n",
		"bad department":   "staff: [{id: a-1, name: A Exemple, roles: [\"nurse:kitchen\"]}]\n",
		"not the API":      "staff: [{id: a-1, name: A Exemple, roles: [\"nurse:maternity\"]}]\nsteps: [{as: a-1, post: /admin}]\n",
		"used before":      "staff: [{id: a-1, name: A Exemple, roles: [\"nurse:maternity\"]}]\nsteps: [{as: a-1, post: \"/api/beds/{b}/assign\"}]\n",
		"saved twice":      "staff: [{id: a-1, name: A Exemple, roles: [\"nurse:maternity\"]}]\nsteps: [{as: a-1, post: /api/beds, save: b}, {as: a-1, post: /api/beds, save: b}]\n",
		"same staff twice": "staff: [{id: a-1, name: A Exemple, roles: [\"nurse:maternity\"]}, {id: a-1, name: B Exemple, roles: [\"nurse:maternity\"]}]\n",
	} {
		if _, err := Parse([]byte(text)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The story loads into a real node through its HTTPS API: every step is
// allowed for its person, and the data and the audit trail are there after.
func TestSeedARealNode(t *testing.T) {
	if testing.Short() {
		t.Skip("signs in with waits")
	}
	ctx := context.Background()
	cfg := &config.Config{Hospital: "B", Departments: config.Departments, Gateway: true, Listen: "127.0.0.1:0", Data: t.TempDir(), Network: "n.yaml"}
	n, err := node.Open(ctx, cfg, nil, node.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	srv := httptest.NewTLSServer(n.API())
	defer srv.Close()

	pw := Password()
	if err := n.Staff.First(ctx, "admin-001", "Administrateur Exemple", pw); err != nil {
		t.Fatal(err)
	}
	s := &Seeder{
		Node:   func(string) string { return srv.URL },
		Client: srv.Client(),
		Admin:  "admin-001", AdminPassword: pw,
		Wait: 10 * time.Second,
	}
	st := story(t)
	accounts, err := s.Seed(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	if len(accounts) != len(st.Staff) {
		t.Fatalf("%d accounts for %d people", len(accounts), len(st.Staff))
	}
	for table, want := range map[string]int{"patients": 4, "stays": 1, "requests": 2, "beds": 3} {
		var got int
		if err := n.DB.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s: %d, want %d", table, got, want)
		}
	}
	if lines, _, err := n.Audit.Check(ctx); err != nil || lines == 0 {
		t.Fatalf("audit: %d lines, %v", lines, err)
	}
	// Seeding twice is refused: the administrator already exists.
	if err := n.Staff.First(ctx, "admin-001", "Administrateur Exemple", pw); err == nil {
		t.Fatal("a second first administrator was accepted")
	}
}

// Stop after a confirmed write, reload the saved progress, then finish.
// The real API and SQLite remain in use throughout.
func TestSeedResumesAfterConfirmedStep(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := &config.Config{Hospital: "B", Departments: config.Departments, Gateway: true, Listen: "127.0.0.1:0", Data: t.TempDir(), Network: "n.yaml"}
	n, err := node.Open(context.Background(), cfg, nil, node.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	srv := httptest.NewTLSServer(n.API())
	defer srv.Close()
	pw := Password()
	if err := n.Staff.First(context.Background(), "admin-001", "Administrateur Exemple", pw); err != nil {
		t.Fatal(err)
	}
	st := story(t)
	progress := NewProgress(st)
	path := filepath.Join(t.TempDir(), "progress.json")
	s := &Seeder{
		Node:   func(string) string { return srv.URL },
		Client: srv.Client(), Admin: "admin-001", AdminPassword: pw,
		Progress: progress,
		Save: func(p *Progress) error {
			raw, err := json.Marshal(p)
			if err != nil {
				return err
			}
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				return err
			}
			if p.StepsDone == 1 && !p.Pending {
				cancel()
			}
			return nil
		},
	}
	if _, err := s.Seed(ctx, st); err == nil {
		t.Fatal("seed continued after interruption")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var loaded Progress
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatal(err)
	}
	if loaded.StepsDone != 1 || loaded.Pending {
		t.Fatalf("unexpected progress: steps=%d pending=%v", loaded.StepsDone, loaded.Pending)
	}
	s.Progress = &loaded
	s.Save = nil
	accounts, err := s.Seed(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	for i, account := range accounts {
		if account.Password != progress.Accounts[i].Password {
			t.Fatal("retry replaced a password")
		}
	}
	for table, want := range map[string]int{"patients": 4, "requests": 2, "stays": 1} {
		var got int
		if err := n.DB.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s: got %d, want %d", table, got, want)
		}
	}
	loaded.Pending = true
	if _, err := s.Seed(context.Background(), st); err == nil {
		t.Fatal("replayed a write with an unknown outcome")
	}
}
