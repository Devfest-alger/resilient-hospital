package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
	"github.com/Devfest-alger/resilient-hospital/internal/store"
)

const staffUsage = "usage: hospital staff init -config <file> -id <number> -name <name>   (the password is the first line of the input)"

// runStaff handles `hospital staff init`: the first administrator, who then
// creates everyone else from a screen. It runs on the gateway.
func runStaff(ctx context.Context, args []string, in io.Reader, out, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "init" {
		return errors.New(staffUsage)
	}
	flags := flag.NewFlagSet("staff init", flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("config", "", "the gateway's configuration file (required)")
	id := flags.String("id", "", "the administrator's number, such as admin-001 (required)")
	name := flags.String("name", "", "the administrator's name (required)")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if *path == "" || *id == "" || *name == "" || flags.NArg() > 0 {
		return errors.New(staffUsage)
	}
	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	if !cfg.Gateway {
		return staff.ErrNotGateway
	}
	// Never an argument: other programs on the machine can read those.
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && err != io.EOF {
		return err
	}
	password := strings.TrimRight(line, "\r\n")
	if password == "" {
		return errors.New("no password on the input")
	}

	if err := os.MkdirAll(cfg.Data, 0o700); err != nil {
		return err
	}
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
	if err := staff.New(cfg, db, log, trail, nil).First(ctx, *id, *name, password); err != nil {
		return err
	}
	fmt.Fprintf(out, "administrator %s created\n", *id)
	return nil
}
