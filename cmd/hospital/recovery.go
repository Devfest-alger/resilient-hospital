package main

import (
	"context"
	"crypto/hpke"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
	"github.com/Devfest-alger/resilient-hospital/internal/recovery"
)

const recoveryUsage = `usage:
  hospital recovery split   -hospital <name> -identity <backup private key file> -data <folder> -holders <B,C> -out <folder>
  hospital recovery open    -part <file> -key <holder.key> -out <file>
  hospital recovery restore -config <file> -part <file> -part <file> [-key <holder.key>]... -from <backup file>`

// repeated is a flag given more than once.
type repeated []string

func (r *repeated) String() string     { return strings.Join(*r, ",") }
func (r *repeated) Set(v string) error { *r = append(*r, v); return nil }

// runRecovery handles `hospital recovery ...`: the backup private key of a
// hospital in three parts, any two of which rebuild it (docs/key-recovery.md).
// No command prints a key or a part.
func runRecovery(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(recoveryUsage)
	}
	flags := flag.NewFlagSet("hospital recovery "+args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	hospitalName := flags.String("hospital", "", "the hospital whose backup key is split")
	identity := flags.String("identity", "", "the file holding the backup private key")
	data := flags.String("data", "", "a node's data folder, holding the accepted directory")
	holders := flags.String("holders", "", "the two hospitals that receive a part, as B,C")
	outPath := flags.String("out", "", "folder or file to write")
	cfgPath := flags.String("config", "", "the configuration of the node to restore")
	from := flags.String("from", "", "the backup file to restore")
	var partFiles, keyFiles repeated
	flags.Var(&partFiles, "part", "a part file (repeat)")
	flags.Var(&keyFiles, "key", "a holder's key file, to open the part sealed for it (repeat)")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	need := func(values ...string) error {
		for _, v := range values {
			if v == "" {
				return errors.New(recoveryUsage)
			}
		}
		if flags.NArg() > 0 {
			return errors.New(recoveryUsage)
		}
		return nil
	}
	switch args[0] {
	case "split":
		if err := need(*hospitalName, *identity, *data, *holders, *outPath); err != nil {
			return err
		}
		return recoverySplit(*hospitalName, *identity, *data, *holders, *outPath, out)
	case "open":
		if err := need(*outPath); err != nil || len(partFiles) != 1 || len(keyFiles) != 1 {
			return errors.New(recoveryUsage)
		}
		return recoveryOpen(partFiles[0], keyFiles[0], *outPath, out)
	case "restore":
		if err := need(*cfgPath, *from); err != nil || len(partFiles) < 2 {
			return errors.New(recoveryUsage)
		}
		return recoveryRestore(ctx, *cfgPath, partFiles, keyFiles, *from, out)
	default:
		return errors.New(recoveryUsage)
	}
}

// readSmall reads a regular file of at most limit bytes: never a device, a
// folder or a file that does not end.
func readSmall(path string, limit int64) ([]byte, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("%s is not a small regular file", path)
	}
	return io.ReadAll(io.LimitReader(f, limit))
}

const maxKeyFile = 16 << 10

// recoverySplit cuts a hospital's backup private key in three parts: one
// sealed to each holder's sealing key from the accepted directory, and one
// printed for the sealed envelope. Nothing is written if one file exists.
func recoverySplit(hospitalName, identityPath, data, holderList, outDir string, out io.Writer) error {
	names := strings.Split(holderList, ",")
	if len(names) != 2 {
		return errors.New("-holders takes two hospitals, as B,C")
	}
	raw, err := readSmall(filepath.Join(data, storedDirectory), 1<<20)
	if err != nil {
		return err
	}
	list, err := directory.Load(raw)
	if err != nil {
		return fmt.Errorf("stored list: %w", err)
	}
	if m, ok := list.Member(hospitalName); !ok || m.Type != "hospital" {
		return fmt.Errorf("%q is not a hospital of the directory", hospitalName)
	}
	keys := map[string]hpke.PublicKey{}
	for _, h := range names {
		m, ok := list.Member(h)
		key, hasKey := list.SealingKey(h)
		if !ok || m.Type != "hospital" || !hasKey {
			return fmt.Errorf("%q is not a hospital of the directory with a sealing key", h)
		}
		keys[h] = key
	}

	text, err := readSmall(identityPath, maxKeyFile)
	if err != nil {
		return err
	}
	parts, err := recovery.Split(hospitalName, text, [3]string{names[0], names[1], recovery.Envelope})
	clear(text)
	if err != nil {
		return fmt.Errorf("%s: %w", identityPath, err)
	}
	defer func() {
		for i := range parts {
			parts[i].Clear()
		}
	}()

	info, err := os.Stat(outDir)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("%s is not a folder", outDir)
	}
	// File names come from checked hospital names only: no path from a file.
	files := make([]string, 3)
	contents := make([][]byte, 3)
	for i, p := range parts {
		if p.Holder == recovery.Envelope {
			files[i] = filepath.Join(outDir, hospitalName+"-recovery-envelope.txt")
			contents[i] = recovery.Printed(p)
			continue
		}
		files[i] = filepath.Join(outDir, hospitalName+"-recovery-"+p.Holder+".part")
		if contents[i], err = recovery.Sealed(p, keys[p.Holder]); err != nil {
			return err
		}
	}
	for _, f := range files {
		if _, err := os.Lstat(f); err == nil {
			return fmt.Errorf("%s exists: a part is never replaced", f)
		}
	}
	for i, f := range files {
		if err := writeNewFile(f, contents[i], 0o600); err != nil {
			for _, done := range files[:i] {
				os.Remove(done)
			}
			return err
		}
	}
	clear(contents[2])
	for i, p := range parts {
		fmt.Fprintf(out, "part for %s: %s\n", p.Holder, files[i])
	}
	fmt.Fprintf(out, "backup public key, kept in every part: %s\n", parts[0].Public)
	fmt.Fprintln(out, "any two parts rebuild the key; now destroy every other whole copy outside this hospital (docs/key-recovery.md)")
	return nil
}

// readHolderKey reads a hospital's key file for its name and private sealing
// key. Errors never repeat the file's content.
func readHolderKey(path string) (string, hpke.PrivateKey, error) {
	text, err := readSmall(path, maxKeyFile)
	if err != nil {
		return "", nil, err
	}
	defer clear(text)
	var k struct {
		Name string `yaml:"name"`
	}
	if err := yaml.Unmarshal(text, &k); err != nil || k.Name == "" {
		return "", nil, fmt.Errorf("key file %s is not readable", path)
	}
	key, err := readSealingKey(path)
	if err != nil {
		return "", nil, err
	}
	return k.Name, key, nil
}

// recoveryOpen is run by a holder, on its own machine: it opens the part
// sealed for it and writes it as plain text, to carry to the restore. The
// holder's private key never leaves its hospital.
func recoveryOpen(partPath, keyPath, outPath string, out io.Writer) error {
	name, key, err := readHolderKey(keyPath)
	if err != nil {
		return err
	}
	file, err := readSmall(partPath, 16<<10)
	if err != nil {
		return err
	}
	p, err := recovery.ReadPart(file, map[string]hpke.PrivateKey{name: key})
	if err != nil {
		return fmt.Errorf("%s: %w", partPath, err)
	}
	defer p.Clear()
	if p.Holder != name {
		return fmt.Errorf("%s is not a part held by %s", partPath, name)
	}
	if err := writeNewFile(filepath.Clean(outPath), recovery.Printed(p), 0o600); err != nil {
		return err
	}
	fmt.Fprintf(out, "opened %s's part of %s's backup key into %s: carry it by hand to the restore, then destroy it\n", name, p.Hospital, outPath)
	return nil
}

// recoveryRestore rebuilds the configured hospital's backup key from two or
// three parts, checks it, and restores the backup with it. The key is never
// written to disk.
func recoveryRestore(ctx context.Context, cfgPath string, partFiles, keyFiles []string, from string, out io.Writer) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	keys := map[string]hpke.PrivateKey{}
	for _, path := range keyFiles {
		name, key, err := readHolderKey(path)
		if err != nil {
			return err
		}
		keys[name] = key
	}
	parts := make([]recovery.Part, 0, len(partFiles))
	defer func() {
		for i := range parts {
			parts[i].Clear()
		}
	}()
	for _, path := range partFiles {
		file, err := readSmall(path, 16<<10)
		if err != nil {
			return err
		}
		p, err := recovery.ReadPart(file, keys)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		parts = append(parts, p)
	}
	id, err := recovery.Rebuild(cfg.Hospital, parts)
	if err != nil {
		return err
	}
	holders := make([]string, len(parts))
	for i, p := range parts {
		holders[i] = p.Holder
	}
	fmt.Fprintf(out, "rebuilt %s's backup key from the parts of %s; it matches %s\n", cfg.Hospital, strings.Join(holders, ", "), parts[0].Public)
	return restoreWith(ctx, cfg, id, from, out)
}
