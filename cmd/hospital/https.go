package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/lanhttps"
)

const httpsUsage = "usage: hospital https init -hospital <name> -names <host,host,...> -dir <folder>"

// runHTTPS handles `hospital https init`: it makes the hospital's own
// authority and one server certificate for a node.
func runHTTPS(args []string, out, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "init" {
		return errors.New(httpsUsage)
	}
	flags := flag.NewFlagSet("https init", flag.ContinueOnError)
	flags.SetOutput(stderr)
	hospital := flags.String("hospital", "", "hospital name (required)")
	names := flags.String("names", "", "comma-separated DNS names and IP addresses of this node (required)")
	dir := flags.String("dir", "", "folder for the files, created if missing (required)")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if *hospital == "" || *names == "" || *dir == "" || flags.NArg() > 0 {
		return errors.New(httpsUsage)
	}
	var list []string
	for _, n := range strings.Split(*names, ",") {
		if n = strings.TrimSpace(n); n != "" {
			list = append(list, n)
		}
	}
	now := time.Now()
	ca, err := lanhttps.NewCA(*hospital, now)
	if err != nil {
		return err
	}
	server, err := lanhttps.IssueServer(ca, list, now)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*dir, 0o700); err != nil {
		return err
	}
	for _, f := range []struct {
		name    string
		data    []byte
		private bool
	}{
		{"ca.pem", ca.CertPEM, false}, {"ca-key.pem", ca.KeyPEM, true},
		{"server.pem", server.CertPEM, false}, {"server-key.pem", server.KeyPEM, true},
	} {
		if err := lanhttps.WriteFile(filepath.Join(*dir, f.name), f.data, f.private); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "wrote ca.pem, ca-key.pem, server.pem and server-key.pem in %s\n", *dir)
	fmt.Fprintln(out, "install ca.pem on each PC. Move ca-key.pem off this machine: it can sign certificates for every node.")
	return nil
}
