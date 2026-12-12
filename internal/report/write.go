package report

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// ErrExists: a report file is already there and overwriting was not asked.
var ErrExists = errors.New("already exists; pass -overwrite to replace it")

var reportName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// openDir opens the folder given on the command line. It must exist, be a
// folder and not a symlink, and its path holds no "..".
func openDir(dir string) (*os.Root, error) {
	if dir == "" {
		return nil, errors.New("report folder: empty path")
	}
	for part := range strings.SplitSeq(filepath.ToSlash(dir), "/") {
		if part == ".." {
			return nil, fmt.Errorf("report folder %.200q: \"..\" is not allowed", dir)
		}
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("report folder: %w", err)
	}
	if fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() {
		return nil, fmt.Errorf("report folder %.200q: not a folder (a symlink is not followed)", dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	if now, err := root.Stat("."); err != nil || !os.SameFile(fi, now) {
		root.Close()
		return nil, fmt.Errorf("report folder %.200q changed while opening it", dir)
	}
	return root, nil
}

func files(name string) ([]string, error) {
	if !reportName.MatchString(name) {
		return nil, fmt.Errorf("report name %.40q: lowercase letters, digits and dashes only", name)
	}
	return []string{name + ".md", name + ".json"}, nil
}

// free says whether file may be written: absent, or a regular file and
// overwrite is set. A symlink or anything else is refused.
func free(root *os.Root, file string, overwrite bool) error {
	fi, err := root.Lstat(file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case !fi.Mode().IsRegular():
		return fmt.Errorf("%s: not a regular file, never replaced (a symlink is not followed)", file)
	case !overwrite:
		return fmt.Errorf("%s: %w", file, ErrExists)
	}
	return nil
}

// CheckOutput says, before any scenario runs, whether the reports of the
// named runs could be written to dir.
func CheckOutput(dir string, names []string, overwrite bool) error {
	root, err := openDir(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, n := range names {
		fs, err := files(n)
		if err != nil {
			return err
		}
		for _, f := range fs {
			if err := free(root, f, overwrite); err != nil {
				return err
			}
		}
	}
	return nil
}

// Write saves the report as dir/name.md and dir/name.json, and returns
// their paths. Without overwrite an existing file is never replaced;
// with it, only a regular file is, by renaming a new file over it. Both
// files are checked before either is written.
func Write(dir, name string, r *Report, overwrite bool) ([]string, error) {
	names, err := files(name)
	if err != nil {
		return nil, err
	}
	js, err := r.JSON()
	if err != nil {
		return nil, err
	}
	content := [][]byte{r.Markdown(), js}
	root, err := openDir(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for _, f := range names {
		if err := free(root, f, overwrite); err != nil {
			return nil, err
		}
	}
	var paths []string
	for i, f := range names {
		if err := save(root, f, content[i], overwrite); err != nil {
			return paths, fmt.Errorf("%s: %w", f, err)
		}
		paths = append(paths, filepath.Join(dir, f))
	}
	return paths, nil
}

// save writes a new file. O_EXCL never follows a symlink and never
// replaces anything; with overwrite, a temporary file is renamed over the
// target, which replaces the name, never what a link points to.
func save(root *os.Root, file string, data []byte, overwrite bool) error {
	target := file
	if overwrite {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			return err
		}
		target = "." + file + ".tmp-" + hex.EncodeToString(b[:])
	}
	f, err := root.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return ErrExists
	}
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	err = errors.Join(err, f.Sync(), f.Close())
	if err == nil && overwrite {
		err = root.Rename(target, file)
	}
	if err != nil {
		root.Remove(target)
		return err
	}
	return nil
}
