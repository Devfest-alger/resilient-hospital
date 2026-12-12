package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
)

func recoveryCmd(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	err := runRecovery(context.Background(), args, &out, io.Discard)
	return out.String(), err
}

// hospitalA writes the configuration of hospital A's node at data.
func hospitalA(t *testing.T, data string) string {
	t.Helper()
	text, err := os.ReadFile(hospitalB(t, data))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "a.yaml")
	if err := os.WriteFile(path, []byte(strings.Replace(string(text), "hospital: B", "hospital: A", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// recoveryWorld is hospital A with invented patients and a backup, its key
// split between B, C and the envelope, and then A destroyed: its data and
// its own copy of the backup key are gone.
type recoveryWorld struct {
	dir, backupFile, parts string
	patients               int
}

func (w recoveryWorld) at(name string) string { return filepath.Join(w.dir, name) }

func newRecoveryWorld(t *testing.T) recoveryWorld {
	t.Helper()
	ctx := context.Background()
	w := recoveryWorld{dir: t.TempDir()}
	if err := os.WriteFile(w.at("ca.crt"), []byte(nebulaCA), 0o600); err != nil {
		t.Fatal(err)
	}
	keys := map[string]string{}
	for _, name := range []string{"A", "B", "C"} {
		keys[name] = must(t, "keygen", "-name", name, "-out", w.dir)
	}
	list := w.at("list.signed")
	must(t, "create", "-draft", draft(t, w.dir, "1", keys), "-out", list)
	fp := regexp.MustCompile(`fingerprint: ([0-9a-f]{64})`).FindStringSubmatch(must(t, "show", "-file", list))
	for _, name := range []string{"A", "B", "C"} {
		must(t, "sign", "-file", list, "-key", w.at(name+".key"))
	}
	data := w.at("a-data")
	must(t, "import", "-data", data, "-file", list, "-fingerprint", fp[1])

	cfg := hospitalA(t, data)
	c, err := config.Load(cfg)
	if err != nil {
		t.Fatal(err)
	}
	n, err := node.Open(ctx, c, nil, node.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 7; i++ {
		if _, err := n.Hospital.Register(ctx, "clerk-1", hospital.Identity{NameFR: fmt.Sprintf("Patiente Inventée %d", i), Sex: "F", BirthDate: "1990-01-01"}); err != nil {
			t.Fatal(err)
		}
	}
	w.patients, _ = counts(t, n)
	n.Close()

	public, err := backupCmd(t, "keygen", "-out", w.at("backup.key"))
	if err != nil {
		t.Fatal(err)
	}
	w.backupFile = w.at("a.backup")
	if _, err := backupCmd(t, "create", "-config", cfg, "-recipient", strings.TrimSpace(public), "-out", w.backupFile); err != nil {
		t.Fatal(err)
	}

	w.parts = w.at("parts")
	if err := os.Mkdir(w.parts, 0o700); err != nil {
		t.Fatal(err)
	}
	said, err := recoveryCmd(t, "split", "-hospital", "A", "-identity", w.at("backup.key"), "-data", data, "-holders", "B,C", "-out", w.parts)
	if err != nil {
		t.Fatal(err)
	}
	private, _ := os.ReadFile(w.at("backup.key"))
	if strings.Contains(said, "AGE-SECRET-KEY") || strings.Contains(said, strings.TrimSpace(strings.Split(string(private), "\n")[2])) {
		t.Fatal("split printed the private key")
	}

	// A is destroyed: its data, and its own copy of the backup key.
	if err := os.RemoveAll(data); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(w.at("backup.key")); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w recoveryWorld) part(holder string) string {
	if holder == "envelope" {
		return filepath.Join(w.parts, "A-recovery-envelope.txt")
	}
	return filepath.Join(w.parts, "A-recovery-"+holder+".part")
}

// Done when: two parts open A's records after A is destroyed, for each of the
// three pairs. B opens its part on its own machine and carries it to C, the
// backup hospital, which restores with its own key.
func TestTwoPartsOpenADestroyedHospitalsRecords(t *testing.T) {
	ctx := context.Background()
	w := newRecoveryWorld(t)
	opened := w.at("b-opened.txt")
	if _, err := recoveryCmd(t, "open", "-part", w.part("B"), "-key", w.at("B.key"), "-out", opened); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"B and C":        {"-part", opened, "-part", w.part("C"), "-key", w.at("C.key")},
		"B and envelope": {"-part", opened, "-part", w.part("envelope")},
		"C and envelope": {"-part", w.part("C"), "-key", w.at("C.key"), "-part", w.part("envelope")},
	} {
		t.Run(name, func(t *testing.T) {
			data := filepath.Join(t.TempDir(), "new-a")
			cfg := hospitalA(t, data)
			said, err := recoveryCmd(t, append([]string{"restore", "-config", cfg, "-from", w.backupFile}, args...)...)
			if err != nil {
				t.Fatalf("%v\n%s", err, said)
			}
			if !strings.Contains(said, "audit chain intact") || !strings.Contains(said, "new life: A.gateway.") {
				t.Fatalf("restore said:\n%s", said)
			}
			c, _ := config.Load(cfg)
			n, err := node.Open(ctx, c, nil, node.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer n.Close()
			if patients, _ := counts(t, n); patients != w.patients || patients < 7 {
				t.Fatalf("restored %d patients, A had %d", patients, w.patients)
			}
		})
	}
}

// Done when: one part opens nothing. A restore with one part, or with a part
// given twice, writes nothing.
func TestOnePartRestoresNothing(t *testing.T) {
	w := newRecoveryWorld(t)
	data := filepath.Join(t.TempDir(), "new-a")
	cfg := hospitalA(t, data)
	for name, args := range map[string][]string{
		"envelope only":  {"-part", w.part("envelope")},
		"C only":         {"-part", w.part("C"), "-key", w.at("C.key")},
		"envelope twice": {"-part", w.part("envelope"), "-part", w.part("envelope")},
		"B without key":  {"-part", w.part("B"), "-part", w.part("envelope")},
		"B with C's key": {"-part", w.part("B"), "-key", w.at("C.key"), "-part", w.part("envelope")},
	} {
		if said, err := recoveryCmd(t, append([]string{"restore", "-config", cfg, "-from", w.backupFile}, args...)...); err == nil {
			t.Errorf("%s restored:\n%s", name, said)
		}
		if _, err := os.Stat(data); err == nil {
			t.Fatalf("%s left data behind", name)
		}
	}
	// A part of A's key does not restore another hospital.
	bcfg := hospitalB(t, filepath.Join(t.TempDir(), "b"))
	if _, err := recoveryCmd(t, "restore", "-config", bcfg, "-from", w.backupFile, "-part", w.part("C"), "-key", w.at("C.key"), "-part", w.part("envelope")); err == nil {
		t.Fatal("A's parts restored B")
	}
}

// Parts are written readable by their owner only, and never replace a file.
func TestRecoveryFilesArePrivateAndNeverReplaced(t *testing.T) {
	w := newRecoveryWorld(t)
	for _, h := range []string{"B", "C", "envelope"} {
		info, err := os.Stat(w.part(h))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s's part has mode %v", h, info.Mode().Perm())
		}
	}
	before, _ := os.ReadFile(w.part("C"))
	if _, err := backupCmd(t, "keygen", "-out", w.at("backup2.key")); err != nil {
		t.Fatal(err)
	}
	dataB := w.at("b-data")
	must(t, "import", "-data", dataB, "-file", w.at("list.signed"), "-fingerprint", regexp.MustCompile(`fingerprint: ([0-9a-f]{64})`).FindStringSubmatch(must(t, "show", "-file", w.at("list.signed")))[1])
	if _, err := recoveryCmd(t, "split", "-hospital", "A", "-identity", w.at("backup2.key"), "-data", dataB, "-holders", "B,C", "-out", w.parts); err == nil {
		t.Fatal("a second split replaced the parts")
	}
	if after, _ := os.ReadFile(w.part("C")); string(after) != string(before) {
		t.Fatal("C's part changed")
	}

	opened := w.at("opened.txt")
	if _, err := recoveryCmd(t, "open", "-part", w.part("B"), "-key", w.at("B.key"), "-out", opened); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(opened); info.Mode().Perm() != 0o600 {
		t.Errorf("an opened part has mode %v", info.Mode().Perm())
	}
	if _, err := recoveryCmd(t, "open", "-part", w.part("B"), "-key", w.at("B.key"), "-out", opened); err == nil {
		t.Fatal("open replaced a file")
	}
	if _, err := recoveryCmd(t, "open", "-part", w.part("B"), "-key", w.at("C.key"), "-out", w.at("x.txt")); err == nil {
		t.Fatal("C opened B's part")
	}

	for name, args := range map[string][]string{
		"holder is A":       {"-holders", "A,C"},
		"one holder":        {"-holders", "B"},
		"unknown holder":    {"-holders", "B,Z"},
		"path as a holder":  {"-holders", "B,../C"},
		"path as hospital":  {"-hospital", "../A"},
		"out is not a dir":  {"-out", w.part("C")},
		"identity a folder": {"-identity", w.dir},
	} {
		base := map[string]string{"-hospital": "A", "-identity": w.at("backup2.key"), "-data": dataB, "-holders": "B,C", "-out": t.TempDir()}
		for i := 0; i < len(args); i += 2 {
			base[args[i]] = args[i+1]
		}
		full := []string{"split"}
		for k, v := range base {
			full = append(full, k, v)
		}
		if _, err := recoveryCmd(t, full...); err == nil {
			t.Errorf("%s: split", name)
		}
	}
	for _, args := range [][]string{nil, {"destroy"}, {"split"}, {"restore", "-part", "x"}, {"open", "-part", "x"}} {
		if _, err := recoveryCmd(t, args...); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
}
