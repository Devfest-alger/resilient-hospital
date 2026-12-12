package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/backup"
	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
	"github.com/Devfest-alger/resilient-hospital/internal/store"
)

const backupUsage = `usage:
  hospital backup keygen  -out <private key file>                         (prints the public key)
  hospital backup create  -config <file> -recipient <public key> -out <file>
  hospital backup restore -config <file> -identity <private key file> -from <file>`

// runBackup handles `hospital backup ...`. Backups never hold a private key,
// and are opened with a private key kept offline, never with a passphrase.
func runBackup(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(backupUsage)
	}
	flags := flag.NewFlagSet("hospital backup "+args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	cfgPath := flags.String("config", "", "the node's configuration file")
	outPath := flags.String("out", "", "file to write")
	recipient := flags.String("recipient", "", "the backup public key, age1pq1…")
	identity := flags.String("identity", "", "the file holding the backup private key")
	from := flags.String("from", "", "the backup file to restore")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	need := func(values ...string) error {
		for _, v := range values {
			if v == "" {
				return errors.New(backupUsage)
			}
		}
		if flags.NArg() > 0 {
			return errors.New(backupUsage)
		}
		return nil
	}
	switch args[0] {
	case "keygen":
		if err := need(*outPath); err != nil {
			return err
		}
		return backupKeygen(*outPath, out)
	case "create":
		if err := need(*cfgPath, *recipient, *outPath); err != nil {
			return err
		}
		return backupCreate(ctx, *cfgPath, *recipient, *outPath, out)
	case "restore":
		if err := need(*cfgPath, *identity, *from); err != nil {
			return err
		}
		return backupRestore(ctx, *cfgPath, *identity, *from, out)
	default:
		return errors.New(backupUsage)
	}
}

// backupKeygen writes a new private key to path, which must not exist, and
// prints the public key.
func backupKeygen(path string, out io.Writer) error {
	private, public, err := backup.GenerateKey()
	if err != nil {
		return err
	}
	text := "# Backup private key. Keep it offline, apart from the backups.\n# Public key: " + public + "\n" + private + "\n"
	if err := writeNewFile(path, []byte(text), 0o600); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, public)
	return err
}

// writeNewFile writes a file that must not exist yet: a key or a backup is
// never replaced by mistake.
func writeNewFile(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Sync(), f.Close())
}

func backupCreate(ctx context.Context, cfgPath, recipient, outPath string, out io.Writer) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	to, err := backup.ParseRecipient(recipient)
	if err != nil {
		return err
	}
	// Written beside its final name, then renamed: a backup that failed
	// half-way never looks complete.
	part := outPath + ".part"
	f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	m, err := backup.Create(ctx, cfg.Data, to, f, time.Now())
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		os.Remove(part)
		return err
	}
	if err := os.Link(part, outPath); err != nil {
		os.Remove(part)
		return err
	}
	if err := os.Remove(part); err != nil {
		return err
	}
	for _, f := range m.Files {
		fmt.Fprintf(out, "saved %s (%d bytes)\n", f.Name, f.Size)
	}
	keys, other := splitLeftOut(m.LeftOut)
	if len(keys) > 0 {
		fmt.Fprintf(out, "private keys left out, keep them offline: %s\n", strings.Join(keys, ", "))
	}
	if len(other) > 0 {
		fmt.Fprintf(out, "also left out: %s\n", strings.Join(other, ", "))
	}
	fmt.Fprintf(out, "backup written to %s\n", outPath)
	return nil
}

func backupRestore(ctx context.Context, cfgPath, identityPath, from string, out io.Writer) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	text, err := os.ReadFile(identityPath)
	if err != nil {
		return err
	}
	id, err := backup.ParseIdentity(string(text))
	if err != nil {
		return fmt.Errorf("%s: %w", identityPath, err)
	}
	return restoreWith(ctx, cfg, id, from, out)
}

// restoreWith restores a backup with a private key already read: from its
// file, or rebuilt from recovery parts (`hospital recovery restore`).
func restoreWith(ctx context.Context, cfg *config.Config, id age.Identity, from string, out io.Writer) error {
	f, err := os.Open(from)
	if err != nil {
		return err
	}
	defer f.Close()
	var details bytes.Buffer
	m, err := backup.RestoreValidated(ctx, f, id, cfg.Data, func(stage string) error {
		staged := *cfg
		staged.Data = stage
		return finishRestore(ctx, &staged, &details)
	})
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, &details); err != nil {
		return err
	}
	fmt.Fprintf(out, "restored the backup of %s\n", m.CreatedAt)
	keys, other := splitLeftOut(m.LeftOut)
	if len(keys) > 0 {
		fmt.Fprintf(out, "put back by hand, from the offline copy: %s\n", strings.Join(keys, ", "))
	}
	if len(other) > 0 {
		fmt.Fprintf(out, "not in the backup, as on the old machine: %s\n", strings.Join(other, ", "))
	}
	return nil
}

// splitLeftOut separates the private keys from the other files a backup
// left out, by their names only.
func splitLeftOut(names []string) (keys, other []string) {
	for _, n := range names {
		if strings.HasSuffix(n, ".key") || strings.HasSuffix(n, "-key.pem") {
			keys = append(keys, n)
		} else {
			other = append(other, n)
		}
	}
	return keys, other
}

// finishRestore checks that the backup is this node's, gives its database a
// new life, checks the audit chain and says what came back.
func finishRestore(ctx context.Context, cfg *config.Config, out io.Writer) error {
	dbPath := filepath.Join(cfg.Data, store.File)
	if _, err := os.Stat(dbPath); err != nil {
		return fmt.Errorf("the backup holds no %s", store.File)
	}
	db, err := store.Open(ctx, dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	var hospital, name string
	db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'hospital'`).Scan(&hospital)
	db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'node'`).Scan(&name)
	if hospital != cfg.Hospital || name != cfg.Name() {
		return fmt.Errorf("this backup is of %s %s, not of %s %s", hospital, name, cfg.Hospital, cfg.Name())
	}
	source, err := feed.NewLife(ctx, db)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "new life: %s\n", source)
	for _, table := range []string{"patients", "requests", "stays"} {
		fmt.Fprintf(out, "%s: %d\n", table, rows(ctx, db, table))
	}

	auditPath := filepath.Join(cfg.Data, node.AuditFile)
	if _, err := os.Stat(auditPath); err != nil {
		return fmt.Errorf("the backup holds no %s", node.AuditFile)
	}
	trail, err := audit.Open(auditPath)
	if err != nil {
		return err
	}
	defer trail.Close()
	n, head, err := trail.Check(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "audit chain intact: %d lines, head %x\n", n, head)
	return nil
}

// rows counts a table's rows; the names are fixed above, never typed.
func rows(ctx context.Context, db *sql.DB, table string) int {
	var n int
	db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&n)
	return n
}
