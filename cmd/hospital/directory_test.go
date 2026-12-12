package main

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const nebulaCA = "-----BEGIN NEBULA CERTIFICATE V2-----\naW52ZW50ZWQ=\n-----END NEBULA CERTIFICATE V2-----\n"

// dirCmd runs one "hospital directory" command and returns what it printed.
func dirCmd(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	err := runDirectory(args, &out, io.Discard)
	return out.String(), err
}

func must(t *testing.T, args ...string) string {
	t.Helper()
	out, err := dirCmd(t, args...)
	if err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return out
}

// draft writes a draft of three founders, using the keys printed by keygen.
func draft(t *testing.T, dir, version string, keys map[string]string) string {
	t.Helper()
	text := "version: " + version + "\nfounders: [A, B, C]\nmembers:\n"
	for i, name := range []string{"A", "B", "C"} {
		n := string(rune('1' + i))
		text += "  - name: " + name + "\n    type: hospital\n    address: 10.42." + n + ".1\n    range: 10.42." + n + ".0/24\n    nebula_ca_file: ca.crt\n"
		for _, line := range strings.Split(strings.TrimSpace(keys[name]), "\n") {
			text += "    " + line + "\n"
		}
	}
	path := filepath.Join(dir, "draft-"+version+".yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDirectoryOfflineExchange(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	if err := os.WriteFile(at("ca.crt"), []byte(nebulaCA), 0o600); err != nil {
		t.Fatal(err)
	}
	keys := map[string]string{}
	for _, name := range []string{"A", "B", "C"} {
		keys[name] = must(t, "keygen", "-name", name, "-out", dir)
		info, err := os.Stat(at(name + ".key"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s.key is readable by others: %v", name, info.Mode())
		}
		if private, _ := os.ReadFile(at(name + ".key")); strings.Contains(keys[name], strings.Fields(string(private))[3]) {
			t.Error("keygen printed a private key")
		}
	}
	if _, err := dirCmd(t, "keygen", "-name", "A", "-out", dir); err == nil {
		t.Error("keygen overwrote a key")
	}

	list := at("list.signed")
	must(t, "create", "-draft", draft(t, dir, "1", keys), "-out", list)
	fp := regexp.MustCompile(`fingerprint: ([0-9a-f]{64})`).FindStringSubmatch(must(t, "show", "-file", list))
	if fp == nil {
		t.Fatal("show printed no fingerprint")
	}
	data := at("node-c")
	must(t, "sign", "-file", list, "-key", at("A.key"))
	if _, err := dirCmd(t, "import", "-data", data, "-file", list, "-fingerprint", fp[1]); err == nil {
		t.Fatal("one signature was accepted")
	}
	must(t, "sign", "-file", list, "-key", at("B.key"))
	if _, err := dirCmd(t, "import", "-data", data, "-file", list); err == nil {
		t.Fatal("a first list was accepted without a fingerprint")
	}
	must(t, "import", "-data", data, "-file", list, "-fingerprint", fp[1])

	// B's keys are replaced, with one signature only.
	keys["B"] = must(t, "keygen", "-name", "B", "-out", t.TempDir())
	next := at("next.signed")
	must(t, "create", "-draft", draft(t, dir, "2", keys), "-out", next)
	must(t, "sign", "-file", next, "-key", at("A.key"))
	_, err := dirCmd(t, "import", "-data", data, "-file", next)
	if err == nil || !strings.Contains(err.Error(), "WARNING: keys of B") {
		t.Fatalf("got %v", err)
	}
	if got := must(t, "show", "-file", filepath.Join(data, "directory.signed")); !strings.Contains(got, "version: 1") {
		t.Fatalf("a refused file replaced the stored list:\n%s", got)
	}

	must(t, "sign", "-file", next, "-key", at("C.key"))
	if got := must(t, "import", "-data", data, "-file", next); !strings.Contains(got, "version 2") || !strings.Contains(got, "keys changed: B") {
		t.Fatalf("got %q", got)
	}
	if _, err := dirCmd(t, "import", "-data", data, "-file", list); err == nil {
		t.Fatal("an older version was accepted")
	}
}

func TestDirectoryUnknownCommand(t *testing.T) {
	for _, args := range [][]string{nil, {"destroy"}, {"import"}} {
		if _, err := dirCmd(t, args...); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
}

func TestDirectoryPrintsTheNebulaAuthorities(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	if err := os.WriteFile(at("ca.crt"), []byte(nebulaCA), 0o600); err != nil {
		t.Fatal(err)
	}
	keys := map[string]string{}
	for _, name := range []string{"A", "B", "C"} {
		keys[name] = must(t, "keygen", "-name", name, "-out", dir)
	}
	list, data := at("list.signed"), at("node-a")
	must(t, "create", "-draft", draft(t, dir, "1", keys), "-out", list)
	if _, err := dirCmd(t, "nebula-ca", "-data", data); err == nil {
		t.Fatal("authorities given by a node with no accepted list")
	}
	must(t, "sign", "-file", list, "-key", at("A.key"))
	must(t, "sign", "-file", list, "-key", at("B.key"))
	fp := regexp.MustCompile(`fingerprint: ([0-9a-f]{64})`).FindStringSubmatch(must(t, "show", "-file", list))
	must(t, "import", "-data", data, "-file", list, "-fingerprint", fp[1])
	if got := must(t, "nebula-ca", "-data", data); got != strings.Repeat(nebulaCA, 3) {
		t.Fatalf("got %q", got)
	}
}

// #178, as an administrator runs it: a list with the majority rule; D's PC
// makes its keys and sends only the public half; the hospitals sign one at a
// time, check says what is missing, and 2 of 3 is enough.
func TestAdmitDByAMajority(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	if err := os.WriteFile(at("ca.crt"), []byte(nebulaCA), 0o600); err != nil {
		t.Fatal(err)
	}
	keys := map[string]string{}
	for _, name := range []string{"A", "B", "C"} {
		keys[name] = must(t, "keygen", "-name", name, "-out", dir)
	}
	path := draft(t, dir, "1", keys)
	text, _ := os.ReadFile(path)
	os.WriteFile(path, []byte(strings.Replace(string(text), "founders: [A, B, C]\n", "founders: [A, B, C]\nrule: majority\n", 1)), 0o600)
	list := at("list.signed")
	if out := must(t, "create", "-draft", path, "-out", list); !strings.Contains(out, "rule: a majority of the hospitals sign the next list") {
		t.Fatalf("show: %s", out)
	}
	must(t, "sign", "-file", list, "-key", at("A.key"))
	must(t, "sign", "-file", list, "-key", at("B.key"))
	fp := regexp.MustCompile(`fingerprint: ([0-9a-f]{64})`).FindStringSubmatch(must(t, "show", "-file", list))[1]
	data := at("node-a")
	must(t, "import", "-data", data, "-file", list, "-fingerprint", fp)

	// D's own PC: its key file stays there; only the printed public half goes.
	pcD := filepath.Join(dir, "pc-d")
	os.Mkdir(pcD, 0o700)
	public := must(t, "keygen", "-name", "D", "-out", pcD)
	os.WriteFile(filepath.Join(pcD, "ca.crt"), []byte(nebulaCA), 0o600)
	member := "name: D\ntype: hospital\naddress: 10.42.4.1\nrange: 10.42.4.0/24\nnebula_ca_file: ca.crt\n" + public
	os.WriteFile(filepath.Join(pcD, "member.yaml"), []byte(member), 0o600)

	next := at("next.signed")
	trusted := filepath.Join(data, storedDirectory)
	if out := must(t, "add-member", "-file", trusted, "-member", filepath.Join(pcD, "member.yaml"), "-out", next); !strings.Contains(out, "draft of version 2 with D; it needs 2 signatures of: A, B, C") {
		t.Fatalf("add-member: %s", out)
	}
	if _, err := dirCmd(t, "add-member", "-file", trusted, "-member", filepath.Join(pcD, "member.yaml"), "-out", at("again")); err != nil {
		t.Fatalf("drafting twice: %v", err)
	}
	must(t, "sign", "-file", next, "-key", at("A.key"))
	out, err := dirCmd(t, "check", "-trusted", trusted, "-file", next)
	if err == nil || !strings.Contains(out, "signed by 1 of the 2 needed: A") || !strings.Contains(out, "may still sign: B, C") {
		t.Fatalf("1 of 3: %v %s", err, out)
	}
	if _, err := dirCmd(t, "import", "-data", data, "-file", next); err == nil {
		t.Fatal("1 of 3 was imported")
	}
	// D signing its own admission makes the file refused: only those allowed
	// may sign, any other signature is refused.
	must(t, "sign", "-file", next, "-key", filepath.Join(pcD, "D.key"))
	if _, err := dirCmd(t, "check", "-trusted", trusted, "-file", next); err == nil {
		t.Fatal("A and D were enough")
	}
	must(t, "sign", "-file", at("again"), "-key", at("A.key"))
	must(t, "sign", "-file", at("again"), "-key", at("C.key"))
	if out := must(t, "check", "-trusted", trusted, "-file", at("again")); !strings.Contains(out, "accepted") {
		t.Fatalf("2 of 3: %s", out)
	}
	if out := must(t, "import", "-data", data, "-file", at("again")); !strings.Contains(out, "accepted version 2") {
		t.Fatalf("import: %s", out)
	}
	// #187: the stored list loads again, as at the gateway's next start.
	if out := must(t, "import", "-data", data, "-file", at("again")); !strings.Contains(out, "accepted version 2") {
		t.Fatalf("import again: %s", out)
	}
	// Adding D again is refused: it is in the list.
	if _, err := dirCmd(t, "add-member", "-file", trusted, "-member", filepath.Join(pcD, "member.yaml"), "-out", at("third")); err == nil {
		t.Fatal("D added twice")
	}
}
