package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
)

const auditUsage = "usage: hospital audit check -db <file>"

// runAudit handles `hospital audit ...`. It returns an error when the chain is
// broken, so the command exits with a failure code.
func runAudit(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "check" {
		return errors.New(auditUsage)
	}
	flags := flag.NewFlagSet("audit check", flag.ContinueOnError)
	flags.SetOutput(stderr)
	db := flags.String("db", "", "path to the audit database (required)")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if *db == "" || flags.NArg() > 0 {
		return errors.New(auditUsage)
	}
	// Opening would create an empty log. A check must never do that.
	if _, err := os.Stat(*db); err != nil {
		return fmt.Errorf("audit database: %w", err)
	}
	l, err := audit.Open(*db)
	if err != nil {
		return err
	}
	defer l.Close()
	n, head, err := l.Check(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "audit chain intact: %d lines, head %x\n", n, head)
	return nil
}
