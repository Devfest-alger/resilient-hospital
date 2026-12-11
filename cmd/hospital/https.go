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

const httpsUsage = `usage:
  hospital https ca -hospital <name> -dir <folder>                     the hospital's authority, once, off the nodes
  hospital https issue -ca <folder> -names <host,host,...> -dir <folder> one node's certificate from that authority
  hospital https init -hospital <name> -names <host,...> -dir <folder>  both at once, for a hospital with one node`

// runHTTPS handles `hospital https`. A hospital has one authority, made once
// and kept off the nodes; each node gets its own certificate from it, so a PC
// trusts one ca.pem for every node.
func runHTTPS(args []string, out, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(httpsUsage)
	}
	flags := flag.NewFlagSet("https "+args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	hospital := flags.String("hospital", "", "hospital name")
	names := flags.String("names", "", "comma-separated DNS names and IP addresses of this node")
	dir := flags.String("dir", "", "folder for the files, created if missing")
	caDir := flags.String("ca", "", "folder holding ca.pem and ca-key.pem")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if *dir == "" || flags.NArg() > 0 {
		return errors.New(httpsUsage)
	}
	now := time.Now()
	switch args[0] {
	case "ca":
		if *hospital == "" || *names != "" || *caDir != "" {
			return errors.New(httpsUsage)
		}
		ca, err := lanhttps.NewCA(*hospital, now)
		if err != nil {
			return err
		}
		if err := write(*dir, file{"ca.pem", ca.CertPEM, false}, file{"ca-key.pem", ca.KeyPEM, true}); err != nil {
			return err
		}
		fmt.Fprintf(out, "wrote ca.pem and ca-key.pem in %s\n", *dir)
		fmt.Fprintln(out, "install ca.pem on each PC. Keep ca-key.pem off every node: it can sign a certificate for any of them.")
	case "issue":
		list := split(*names)
		if *caDir == "" || len(list) == 0 || *hospital != "" {
			return errors.New(httpsUsage)
		}
		var ca lanhttps.Pair
		var err error
		if ca.CertPEM, err = os.ReadFile(filepath.Join(*caDir, "ca.pem")); err != nil {
			return err
		}
		if ca.KeyPEM, err = os.ReadFile(filepath.Join(*caDir, "ca-key.pem")); err != nil {
			return err
		}
		server, err := lanhttps.IssueServer(ca, list, now)
		if err != nil {
			return err
		}
		if err := write(*dir, file{"server.pem", server.CertPEM, false}, file{"server-key.pem", server.KeyPEM, true}); err != nil {
			return err
		}
		fmt.Fprintf(out, "wrote server.pem and server-key.pem in %s\n", *dir)
	case "init":
		list := split(*names)
		if *hospital == "" || len(list) == 0 || *caDir != "" {
			return errors.New(httpsUsage)
		}
		ca, err := lanhttps.NewCA(*hospital, now)
		if err != nil {
			return err
		}
		server, err := lanhttps.IssueServer(ca, list, now)
		if err != nil {
			return err
		}
		if err := write(*dir, file{"ca.pem", ca.CertPEM, false}, file{"ca-key.pem", ca.KeyPEM, true},
			file{"server.pem", server.CertPEM, false}, file{"server-key.pem", server.KeyPEM, true}); err != nil {
			return err
		}
		fmt.Fprintf(out, "wrote ca.pem, ca-key.pem, server.pem and server-key.pem in %s\n", *dir)
		fmt.Fprintln(out, "install ca.pem on each PC. Move ca-key.pem off this machine: it can sign certificates for every node.")
	default:
		return errors.New(httpsUsage)
	}
	return nil
}

type file struct {
	name    string
	data    []byte
	private bool
}

// write creates the folder and writes files that must not exist yet.
func write(dir string, files ...file) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, f := range files {
		if err := lanhttps.WriteFile(filepath.Join(dir, f.name), f.data, f.private); err != nil {
			return err
		}
	}
	return nil
}

func split(names string) []string {
	var list []string
	for _, n := range strings.Split(names, ",") {
		if n = strings.TrimSpace(n); n != "" {
			list = append(list, n)
		}
	}
	return list
}
