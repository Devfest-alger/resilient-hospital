package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"filippo.io/age"
)

func keys(t *testing.T) (age.Identity, age.Recipient) {
	t.Helper()
	private, public, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	id, err := ParseIdentity("# offline copy\n" + private + "\n")
	if err != nil {
		t.Fatal(err)
	}
	r, err := ParseRecipient(public)
	if err != nil {
		t.Fatal(err)
	}
	return id, r
}

// folder makes a data folder with a WAL database, a second database,
// public files and private keys.
func folder(t *testing.T) (string, *sql.DB) {
	t.Helper()
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "node.db")+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`CREATE TABLE notes (n INTEGER PRIMARY KEY, text TEXT)`); err != nil {
		t.Fatal(err)
	}
	other, err := sql.Open("sqlite", filepath.Join(dir, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Exec(`CREATE TABLE lines (n INTEGER); INSERT INTO lines VALUES (1), (2)`); err != nil {
		t.Fatal(err)
	}
	other.Close()
	for name, text := range map[string]string{
		"node.crt":         "-----BEGIN CERTIFICATE-----\ninvented\n",
		"directory.signed": "signed list",
		"node.key":         "PRIVATE NODE KEY",
		"hospital.key":     "PRIVATE HOSPITAL KEY",
		"notes.txt":        "unknown file",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "tls"), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir, db
}

func count(t *testing.T, path, table string) int {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Done when: a backup made while the node writes restores on an empty
// machine, whole and consistent.
func TestBackupWhileWritingThenRestore(t *testing.T) {
	ctx := context.Background()
	dir, db := folder(t)
	id, to := keys(t)

	// A writer keeps saving during the backup.
	var written atomic.Int64
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 1; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := db.Exec(`INSERT INTO notes (n, text) VALUES (?, 'invented')`, i); err != nil {
				t.Error(err)
				return
			}
			written.Store(int64(i))
		}
	}()
	for written.Load() < 200 {
		time.Sleep(time.Millisecond)
	}
	var out bytes.Buffer
	m, err := Create(ctx, dir, to, &out, time.Now())
	close(stop)
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}

	var names []string
	for _, f := range m.Files {
		names = append(names, f.Name)
	}
	if !slices.Equal(names, []string{"audit.db", "directory.signed", "node.crt", "node.db"}) {
		t.Fatalf("backed up %v", names)
	}
	slices.Sort(m.LeftOut)
	if !slices.Equal(m.LeftOut, []string{"hospital.key", "node.key", "notes.txt", "tls/"}) {
		t.Fatalf("left out %v", m.LeftOut)
	}
	if bytes.Contains(out.Bytes(), []byte("PRIVATE")) || bytes.Contains(out.Bytes(), []byte("invented")) {
		t.Fatal("the backup is readable without the key")
	}

	target := filepath.Join(t.TempDir(), "new-machine")
	if _, err := Restore(ctx, bytes.NewReader(out.Bytes()), id, target); err != nil {
		t.Fatal(err)
	}
	saved := count(t, filepath.Join(target, "node.db"), "notes")
	if saved < 200 || int64(saved) > written.Load() {
		t.Fatalf("restored %d notes, written %d", saved, written.Load())
	}
	// Consistent: the numbers have no hole, as in any one moment of the writer.
	db2, _ := sql.Open("sqlite", filepath.Join(target, "node.db"))
	defer db2.Close()
	var top int
	db2.QueryRow(`SELECT MAX(n) FROM notes`).Scan(&top)
	if top != saved {
		t.Fatalf("restored notes 1..%d with %d rows: not one moment", top, saved)
	}
	if got := count(t, filepath.Join(target, "audit.db"), "lines"); got != 2 {
		t.Fatalf("audit.db has %d lines", got)
	}
	for _, name := range []string{"node.key", "hospital.key", "notes.txt"} {
		if _, err := os.Stat(filepath.Join(target, name)); err == nil {
			t.Errorf("%s was restored", name)
		}
	}
	if cert, _ := os.ReadFile(filepath.Join(target, "node.crt")); !strings.Contains(string(cert), "CERTIFICATE") {
		t.Error("node.crt not restored")
	}
}

func backupOf(t *testing.T, to age.Recipient) []byte {
	t.Helper()
	dir, _ := folder(t)
	var out bytes.Buffer
	if _, err := Create(context.Background(), dir, to, &out, time.Now()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestRestoreRefusesAnotherKey(t *testing.T) {
	_, to := keys(t)
	other, _ := keys(t)
	target := filepath.Join(t.TempDir(), "x")
	if _, err := Restore(context.Background(), bytes.NewReader(backupOf(t, to)), other, target); err == nil {
		t.Fatal("opened with another key")
	}
	if _, err := os.Stat(target); err == nil {
		t.Fatal("a failed restore left a folder")
	}
}

// Attack: one byte of the file is changed.
func TestRestoreRefusesTamperedFile(t *testing.T) {
	id, to := keys(t)
	data := backupOf(t, to)
	for _, at := range []int{len(data) / 2, len(data) - 1} {
		bad := bytes.Clone(data)
		bad[at] ^= 1
		target := filepath.Join(t.TempDir(), "x")
		if _, err := Restore(context.Background(), bytes.NewReader(bad), id, target); err == nil {
			t.Fatalf("accepted a file changed at byte %d", at)
		}
		if _, err := os.Stat(target); err == nil {
			t.Fatal("a failed restore left a folder")
		}
	}
}

func TestRestoreNeverWritesOverData(t *testing.T) {
	id, to := keys(t)
	target := t.TempDir()
	if err := os.WriteFile(filepath.Join(target, "node.db"), []byte("today's data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(context.Background(), bytes.NewReader(backupOf(t, to)), id, target); err == nil {
		t.Fatal("restored over existing data")
	}
	if got, _ := os.ReadFile(filepath.Join(target, "node.db")); string(got) != "today's data" {
		t.Fatal("existing data was changed")
	}
	// An empty folder is fine.
	empty := t.TempDir()
	if _, err := Restore(context.Background(), bytes.NewReader(backupOf(t, to)), id, empty); err != nil {
		t.Fatal(err)
	}
}

// forge encrypts a hand-made archive, as an attacker holding the public key
// could.
func forge(t *testing.T, to age.Recipient, m Manifest, entries map[string]string, order []string) []byte {
	t.Helper()
	var out bytes.Buffer
	enc, err := age.Encrypt(&out, to)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(enc)
	head, _ := json.Marshal(m)
	tw.WriteHeader(&tar.Header{Name: manifestName, Mode: 0o600, Size: int64(len(head)), Typeflag: tar.TypeReg})
	tw.Write(head)
	for _, name := range order {
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(entries[name])), Typeflag: tar.TypeReg})
		tw.Write([]byte(entries[name]))
	}
	tw.Close()
	enc.Close()
	return out.Bytes()
}

func file(name, content string) File {
	sum := sha256.Sum256([]byte(content))
	return File{Name: name, Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:])}
}

// Attack: someone with the public key makes a backup that writes outside
// the folder, plants a key, or hides an extra file.
func TestRestoreRefusesForgedArchives(t *testing.T) {
	id, to := keys(t)
	for name, tt := range map[string]struct {
		files   []File
		entries map[string]string
		order   []string
		format  int
	}{
		"path out of the folder": {[]File{file("../evil.db", "x")}, map[string]string{"../evil.db": "x"}, []string{"../evil.db"}, Format},
		"planted key":            {[]File{file("node.key", "x")}, map[string]string{"node.key": "x"}, []string{"node.key"}, Format},
		"hidden file":            {[]File{file(".bashrc", "x")}, map[string]string{".bashrc": "x"}, []string{".bashrc"}, Format},
		"entry not in manifest":  {[]File{file("directory.signed", "x")}, map[string]string{"directory.signed": "x", "other.db": "y"}, []string{"directory.signed", "other.db"}, Format},
		"wrong fingerprint":      {[]File{{Name: "directory.signed", Size: 1, SHA256: strings.Repeat("0", 64)}}, map[string]string{"directory.signed": "x"}, []string{"directory.signed"}, Format},
		"missing file":           {[]File{file("directory.signed", "x"), file("node.crt", "y")}, map[string]string{"directory.signed": "x"}, []string{"directory.signed"}, Format},
		"not a database":         {[]File{file("node.db", "not sqlite")}, map[string]string{"node.db": "not sqlite"}, []string{"node.db"}, Format},
		"unknown format":         {[]File{file("directory.signed", "x")}, map[string]string{"directory.signed": "x"}, []string{"directory.signed"}, Format + 1},
	} {
		m := Manifest{Format: tt.format, CreatedAt: "2026-12-11T00:00:00Z", Files: tt.files, LeftOut: []string{}}
		target := filepath.Join(t.TempDir(), "x")
		_, err := Restore(context.Background(), bytes.NewReader(forge(t, to, m, tt.entries, tt.order)), id, target)
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
		if _, err := os.Stat(target); err == nil {
			t.Errorf("%s: left a folder", name)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(target), "evil.db")); err == nil {
			t.Errorf("%s: wrote outside the folder", name)
		}
	}
}

func TestKeysAreStrict(t *testing.T) {
	for _, bad := range []string{"", "hunter2", "age1qyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqs3290gq"} {
		if _, err := ParseRecipient(bad); err == nil {
			t.Errorf("ParseRecipient(%q) accepted", bad)
		}
	}
	private, _, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseIdentity(private + "\n" + private); err == nil {
		t.Error("accepted two keys in one file")
	}
	if _, err := ParseIdentity("correct horse battery staple"); err == nil || strings.Contains(err.Error(), "horse") {
		t.Errorf("a passphrase: %v", err)
	}
}

// A data folder can be a mount point of its own: a failed restore leaves it
// in place and empty, and a good one writes inside it.
func TestRestoreIntoAnExistingEmptyFolder(t *testing.T) {
	id, to := keys(t)
	other, _ := keys(t)
	data := backupOf(t, to)
	mount := t.TempDir()
	if _, err := Restore(context.Background(), bytes.NewReader(data), other, mount); err == nil {
		t.Fatal("opened with another key")
	}
	if entries, err := os.ReadDir(mount); err != nil || len(entries) != 0 {
		t.Fatalf("after a failed restore: %v, %v", entries, err)
	}
	if _, err := Restore(context.Background(), bytes.NewReader(data), id, mount); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(mount, stageName)); err == nil {
		t.Fatal("the stage folder stayed")
	}
	if _, err := os.Stat(filepath.Join(mount, "node.db")); err != nil {
		t.Fatal(err)
	}
}

// A process that creates a destination file during decryption owns that file.
// Restore must neither overwrite it nor delete it while rolling back.
func TestRestorePreservesConcurrentDestination(t *testing.T) {
	id, to := keys(t)
	data := backupOf(t, to)
	target := filepath.Join(t.TempDir(), "restore")
	reader := &destinationWriter{Reader: bytes.NewReader(data), target: target}
	if _, err := Restore(context.Background(), reader, id, target); err == nil {
		t.Fatal("restore accepted a concurrently populated destination")
	}
	entries, err := os.ReadDir(target)
	if err != nil || len(entries) != 1 {
		t.Fatalf("partial restore left extra files: %v, %v", entries, err)
	}
	got, err := os.ReadFile(filepath.Join(target, "node.db"))
	if err != nil || string(got) != "concurrent node data" {
		t.Fatalf("concurrent data lost: %q, %v", got, err)
	}
}

type destinationWriter struct {
	*bytes.Reader
	target  string
	written bool
}

func (r *destinationWriter) Read(p []byte) (int, error) {
	if !r.written {
		r.written = true
		if err := os.WriteFile(filepath.Join(r.target, "node.db"), []byte("concurrent node data"), 0o600); err != nil {
			return 0, err
		}
	}
	return r.Reader.Read(p)
}

func TestRestoreValidationCannotDeleteUnrelatedData(t *testing.T) {
	id, to := keys(t)
	target := t.TempDir()
	_, err := RestoreValidated(context.Background(), bytes.NewReader(backupOf(t, to)), id, target, func(stage string) error {
		// Another process starts after the initial empty-directory check.
		if err := os.WriteFile(filepath.Join(target, "unrelated"), []byte("keep"), 0o600); err != nil {
			return err
		}
		return errors.New("node identity rejected")
	})
	if err == nil {
		t.Fatal("published a backup that failed validation")
	}
	if got, err := os.ReadFile(filepath.Join(target, "unrelated")); err != nil || string(got) != "keep" {
		t.Fatalf("validation failure removed unrelated data: %q %v", got, err)
	}
	entries, err := os.ReadDir(target)
	if err != nil || len(entries) != 1 {
		t.Fatalf("failed validation published files: %v %v", entries, err)
	}
}
