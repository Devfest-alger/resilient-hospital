// Package backup saves a node's data folder into one encrypted file while
// the node runs, and restores it on an empty machine.
//
// A backup holds every SQLite database of the folder, copied as one
// consistent snapshot each, and the public files a node needs. It never holds
// a private key: the hospital keeps those offline, apart from its backups.
// The names of what was left out are listed, so a restore can say what to
// put back by hand.
//
// Rule for every part of the program: never keep a private key in a *.db
// file of the data folder. A backup takes every database it finds there, and
// leaves out everything else, folders included.
//
// The file is encrypted with age (age-encryption.org/v1) to a public key.
// The node can make backups, but only the holder of the private key, kept
// offline, can open them. There is no passphrase.
package backup

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"filippo.io/age"
	_ "modernc.org/sqlite" // pure Go SQLite, as everywhere in the program
)

// Format is the version of the backup layout.
const Format = 1

// Limits, so that a damaged or hostile file cannot fill the disk.
const (
	maxManifest = 1 << 20
	maxFile     = 64 << 30
	maxFiles    = 64
)

const manifestName = "manifest.json"

// publicFiles are copied as they are. They hold no secret.
var publicFiles = []string{"node.crt", "directory.signed"}

// database names a SQLite file a backup may hold. Nothing else with a path,
// a dot in front or a strange letter is ever written on restore.
var database = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}\.db$`)

// File is one file of a backup.
type File struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Manifest says what a backup holds. It is the first entry of the file.
type Manifest struct {
	Format    int    `json:"format"`
	CreatedAt string `json:"created_at"`
	Files     []File `json:"files"`
	// LeftOut names what the folder held and the backup does not: private
	// keys, and anything this program does not know. Names only.
	LeftOut []string `json:"left_out"`
}

// GenerateKey makes a new key pair. The private key goes offline; the
// public key ("age1pq1…") goes to the machines that make backups.
func GenerateKey() (private, public string, err error) {
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		return "", "", err
	}
	return id.String(), id.Recipient().String(), nil
}

// ParseRecipient reads a public key. Only age's standard post-quantum keys
// are accepted: no passphrase, no older key type.
func ParseRecipient(s string) (age.Recipient, error) {
	r, err := age.ParseHybridRecipient(strings.TrimSpace(s))
	if err != nil {
		return nil, fmt.Errorf("not a backup public key (age1pq1…): %w", err)
	}
	return r, nil
}

// ParseIdentity reads a private key file's content: one key, comment lines
// starting with "#" allowed.
func ParseIdentity(text string) (age.Identity, error) {
	var found age.Identity
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if found != nil {
			return nil, errors.New("the key file holds more than one key")
		}
		id, err := age.ParseHybridIdentity(line)
		if err != nil {
			return nil, errors.New("the key file holds no backup private key") // never echo its content
		}
		found = id
	}
	if found == nil {
		return nil, errors.New("the key file holds no backup private key")
	}
	return found, nil
}

// skipped are the files SQLite keeps next to a database while it is open.
// Their content is inside the snapshot.
func skipped(name string) bool {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// Create writes an encrypted backup of the data folder dir to w. The node
// may be running: each database is copied as one consistent snapshot.
func Create(ctx context.Context, dir string, to age.Recipient, w io.Writer, now time.Time) (*Manifest, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("data folder: %w", err)
	}
	work, err := os.MkdirTemp("", "hospital-backup-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)

	m := &Manifest{Format: Format, CreatedAt: now.UTC().Format(time.RFC3339), Files: []File{}, LeftOut: []string{}}
	paths := map[string]string{} // name in the backup → file to copy
	for _, e := range entries {
		name := e.Name()
		switch {
		case skipped(name):
		case e.Type().IsRegular() && database.MatchString(name):
			snap := filepath.Join(work, name)
			if err := snapshot(ctx, filepath.Join(dir, name), snap); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			paths[name] = snap
		case e.Type().IsRegular() && slices.Contains(publicFiles, name):
			paths[name] = filepath.Join(dir, name)
		case e.IsDir():
			m.LeftOut = append(m.LeftOut, name+"/")
		default:
			m.LeftOut = append(m.LeftOut, name)
		}
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("nothing to back up in %s", dir)
	}
	for _, name := range sortedKeys(paths) {
		f, err := describe(name, paths[name])
		if err != nil {
			return nil, err
		}
		m.Files = append(m.Files, f)
	}

	enc, err := age.Encrypt(w, to)
	if err != nil {
		return nil, err
	}
	tw := tar.NewWriter(enc)
	head, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	if err := writeEntry(tw, manifestName, int64(len(head)), strings.NewReader(string(head))); err != nil {
		return nil, err
	}
	for _, f := range m.Files {
		if err := copyEntry(tw, f, paths[f.Name]); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return m, enc.Close()
}

// snapshot copies a live database into a new file with VACUUM INTO, which
// reads one consistent state while writers go on, then checks the copy.
func snapshot(ctx context.Context, src, dst string) error {
	db, err := sql.Open("sqlite", src+"?_pragma=busy_timeout(10000)")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, dst); err != nil {
		return err
	}
	return check(ctx, dst)
}

// check runs SQLite's own integrity check on a database file.
func check(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer db.Close()
	var result string
	if err := db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("integrity check: %s", result)
	}
	return nil
}

func describe(name, path string) (File, error) {
	f, err := os.Open(path)
	if err != nil {
		return File{}, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return File{}, err
	}
	return File{Name: name, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}

func writeEntry(tw *tar.Writer, name string, size int64, r io.Reader) error {
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: size, Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
		return err
	}
	_, err := io.CopyN(tw, r, size)
	return err
}

// copyEntry adds a file and checks that it did not change since describe.
func copyEntry(tw *tar.Writer, f File, path string) error {
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer src.Close()
	h := sha256.New()
	if err := writeEntry(tw, f.Name, f.Size, io.TeeReader(src, h)); err != nil {
		return fmt.Errorf("%s: %w", f.Name, err)
	}
	if hex.EncodeToString(h.Sum(nil)) != f.SHA256 {
		return fmt.Errorf("%s changed while it was saved", f.Name)
	}
	return nil
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// allowed reports whether a restore may write a file of this name.
func allowed(name string) bool {
	return database.MatchString(name) || slices.Contains(publicFiles, name)
}

// stageName is the folder, inside the data folder, where a restore writes
// before every file is checked. Inside, so that moving the files is a rename
// on one disk even when the data folder is a mount point of its own.
const stageName = ".restoring"

// Restore decrypts a backup with the private key and writes its files into
// dir, which must not exist or be empty. Files are checked one by one in a
// folder inside dir, and only then moved into dir: a restore that fails
// leaves dir as it was.
func Restore(ctx context.Context, r io.Reader, id age.Identity, dir string) (*Manifest, error) {
	return RestoreValidated(ctx, r, id, dir, nil)
}

// RestoreValidated runs validate on the isolated files before publishing any.
// The validator may open and update the staged databases, closing them before
// returning. A failure leaves the destination's existing files untouched.
func RestoreValidated(ctx context.Context, r io.Reader, id age.Identity, dir string, validate func(string) error) (m *Manifest, err error) {
	if err := mustBeEmpty(dir); err != nil {
		return nil, err
	}
	_, statErr := os.Stat(dir)
	created := errors.Is(statErr, fs.ErrNotExist)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	stage := filepath.Join(dir, stageName)
	if err := os.Mkdir(stage, 0o700); err != nil {
		return nil, err
	}
	var published []string
	defer func() {
		if err != nil {
			for _, name := range published {
				source, sourceErr := os.Stat(filepath.Join(stage, name))
				target, targetErr := os.Lstat(filepath.Join(dir, name))
				if sourceErr == nil && targetErr == nil && os.SameFile(source, target) {
					err = errors.Join(err, os.Remove(filepath.Join(dir, name)))
				}
			}
		}
		err = errors.Join(err, os.RemoveAll(stage))
		if err != nil && created {
			// Remove only an empty directory. Another process may have started
			// writing here while the backup was being read.
			if removeErr := os.Remove(dir); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
				err = errors.Join(err, removeErr)
			}
		}
	}()

	plain, err := age.Decrypt(r, id)
	if err != nil {
		return nil, fmt.Errorf("cannot open this backup with this key: %w", err)
	}
	tr := tar.NewReader(plain)
	m, err = readManifest(tr)
	if err != nil {
		return nil, err
	}

	want := map[string]File{}
	for _, f := range m.Files {
		want[f.Name] = f
	}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("damaged backup: %w", err)
		}
		f, ok := want[hdr.Name]
		if !ok || hdr.Typeflag != tar.TypeReg || hdr.Size != f.Size {
			return nil, fmt.Errorf("damaged backup: unexpected entry %q", hdr.Name)
		}
		delete(want, hdr.Name)
		if err := extract(tr, f, filepath.Join(stage, f.Name)); err != nil {
			return nil, err
		}
	}
	if len(want) > 0 {
		return nil, fmt.Errorf("damaged backup: %d files missing", len(want))
	}
	for _, f := range m.Files {
		if database.MatchString(f.Name) {
			if err := check(ctx, filepath.Join(stage, f.Name)); err != nil {
				return nil, fmt.Errorf("%s: %w", f.Name, err)
			}
		}
	}
	if validate != nil {
		if err := validate(stage); err != nil {
			return nil, err
		}
	}
	// A hard link publishes without replacing an existing path. Keeping the
	// staged link lets rollback identify exactly which files it owns.
	for _, f := range m.Files {
		if err := os.Link(filepath.Join(stage, f.Name), filepath.Join(dir, f.Name)); err != nil {
			return nil, err
		}
		published = append(published, f.Name)
	}
	return m, nil
}

func mustBeEmpty(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("%s is not empty: a restore never writes over data", dir)
	}
	return nil
}

func readManifest(tr *tar.Reader) (*Manifest, error) {
	hdr, err := tr.Next()
	if err != nil {
		return nil, fmt.Errorf("damaged backup: %w", err)
	}
	if hdr.Name != manifestName || hdr.Typeflag != tar.TypeReg || hdr.Size > maxManifest {
		return nil, errors.New("damaged backup: no manifest first")
	}
	raw, err := io.ReadAll(io.LimitReader(tr, maxManifest))
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("damaged backup: manifest: %w", err)
	}
	if m.Format != Format {
		return nil, fmt.Errorf("backup format %d: this program reads format %d", m.Format, Format)
	}
	if len(m.Files) == 0 || len(m.Files) > maxFiles {
		return nil, fmt.Errorf("damaged backup: %d files", len(m.Files))
	}
	seen := map[string]bool{}
	for _, f := range m.Files {
		// Deny by default: a name that is not a database or a known public
		// file is never written, whatever the manifest says. That refuses
		// paths ("../x"), hidden files and private keys alike.
		if !allowed(f.Name) || seen[f.Name] || f.Size < 0 || f.Size > maxFile || len(f.SHA256) != 64 {
			return nil, fmt.Errorf("damaged backup: refused file %q", f.Name)
		}
		seen[f.Name] = true
	}
	return &m, nil
}

// extract writes one file and checks its hash before keeping it.
func extract(r io.Reader, f File, path string) error {
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.CopyN(io.MultiWriter(out, h), r, f.Size)
	if err := errors.Join(err, out.Sync(), out.Close()); err != nil {
		return fmt.Errorf("%s: %w", f.Name, err)
	}
	if hex.EncodeToString(h.Sum(nil)) != f.SHA256 {
		return fmt.Errorf("damaged backup: %s does not match its fingerprint", f.Name)
	}
	return nil
}
