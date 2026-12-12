package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hpke"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"github.com/Devfest-alger/resilient-hospital/internal/transfer"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
	"github.com/Devfest-alger/resilient-hospital/internal/network/peer"
)

const peerUsage = "usage: hospital peer hello -config <file> -to <hospital>\n" + messagesUsage

// networkFile is the file the configuration's "network" points at, on the
// gateway. Where other hospitals are, and who they are, comes from the signed
// list in the data folder, never from here.
type networkFile struct {
	// Key is this hospital's key file, from "hospital directory keygen".
	Key string `yaml:"key"`
	// DepartmentsListen is where the department nodes reach this gateway. It is
	// needed when there are any: the port is also the one hospitals use.
	DepartmentsListen string `yaml:"departments_listen"`
	// NINKey is the key of the NIN code (#41), base64, the same in every
	// hospital and secret to them. Without it, no shared file.
	NINKey string `yaml:"nin_key"`
	// TestPage, if set, is where the test page listens (#24): a test tool,
	// invented data only. Publish it on 127.0.0.1 alone.
	TestPage string `yaml:"test_page"`
	// TestPageSide lists the pages its /side shows, such as
	// http://127.0.0.1:8081.
	TestPageSide []string `yaml:"test_page_side"`
	// Demo adds the test page's switch that cuts the network with the other
	// hospitals. Off by default; never on a real hospital.
	Demo bool `yaml:"demo"`
}

// gatewayNetwork is what a gateway needs to talk to other hospitals.
type gatewayNetwork struct {
	peer        *peer.Peer
	sealing     hpke.PrivateKey
	list        func() (*directory.List, error)
	address     string // this hospital's own, from the signed list
	departments string
	keyFile     string
	signing     ed25519.PrivateKey
	ninKey      []byte
	testPage    string
	side        []string
	demo        bool
	// transfers handles transfer messages (#45), once the shared file is open.
	transfers *transfer.Service
}

// loadNetwork returns nil on a node that talks to no other hospital: a
// department, or a gateway whose network file does not exist.
func loadNetwork(c *config.Config, log *slog.Logger) (*gatewayNetwork, error) {
	if c.Network == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(c.Network)
	if errors.Is(err, fs.ErrNotExist) {
		log.Warn("no network file: this node does not talk to other hospitals", "network", c.Network)
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("network file: %w", err)
	}
	var f networkFile
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("network file %s: %w", c.Network, err)
	}
	if f.Key == "" {
		return nil, fmt.Errorf("network file %s: key: required, this hospital's key file", c.Network)
	}
	name, key, err := readSigningKey(f.Key)
	if err != nil {
		return nil, err
	}
	if name != c.Hospital {
		return nil, fmt.Errorf("the signed list does not give this key to hospital %s: %s is %s's", c.Hospital, f.Key, name)
	}
	sealing, err := readSealingKey(f.Key)
	if err != nil {
		return nil, err
	}
	stored := filepath.Join(c.Data, storedDirectory)
	list := func() (*directory.List, error) {
		raw, err := os.ReadFile(stored)
		if err != nil {
			return nil, err
		}
		return directory.Load(raw)
	}
	p, err := peer.New(c.Hospital, key, list, log)
	if err != nil {
		return nil, err
	}
	l, err := list()
	if err != nil {
		return nil, err
	}
	me, _ := l.Member(c.Hospital) // peer.New found it
	g := &gatewayNetwork{peer: p, sealing: sealing, list: list, address: net.JoinHostPort(me.Address.String(), peer.Port), keyFile: f.Key, signing: key,
		testPage: f.TestPage, side: f.TestPageSide, demo: f.Demo}
	// The page has no sign-in: on 127.0.0.1 only, unless this is the demo,
	// whose containers publish it on 127.0.0.1 themselves.
	if f.TestPage != "" && !isLoopback(f.TestPage) && !f.Demo {
		return nil, fmt.Errorf("network file %s: test_page: on 127.0.0.1 only, unless demo: true (it has no sign-in), not %q", c.Network, f.TestPage)
	}
	if f.NINKey != "" {
		if g.ninKey, err = base64.StdEncoding.DecodeString(f.NINKey); err != nil || len(g.ninKey) < 32 {
			return nil, fmt.Errorf("network file %s: nin_key: 32 bytes or more, in base64", c.Network)
		}
	}

	if len(c.Siblings) > 0 {
		host, _, err := net.SplitHostPort(f.DepartmentsListen)
		ip := net.ParseIP(host)
		if err != nil || ip == nil || ip.IsUnspecified() || f.DepartmentsListen == g.address {
			return nil, fmt.Errorf("network file %s: departments_listen: required with departments, one address of the hospital's own network and port %s, not %q",
				c.Network, peer.Port, f.DepartmentsListen)
		}
		g.departments = f.DepartmentsListen
	}
	return g, nil
}

// servePeer opens the peer port on the Nebula address, which may appear after
// the program starts. The hospital's own work never waits for it.
func servePeer(ctx context.Context, address string, srv *http.Server, log *slog.Logger) {
	var ln net.Listener
	for waiting := false; ; waiting = true {
		var err error
		if ln, err = net.Listen("tcp", address); err == nil {
			break
		}
		if !waiting {
			log.Warn("peer port not open yet, trying again", "address", address, "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
	log.Info("peer port open", "address", address)
	if err := serve(ctx, served{srv, ln}); err != nil {
		log.Error("peer port", "error", err)
	}
}

// runPeer handles "hospital peer hello": ask another hospital who it is.
func runPeer(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) > 0 && (args[0] == "send" || args[0] == "messages") {
		return runMessages(ctx, args, out, stderr)
	}
	if len(args) == 0 || args[0] != "hello" {
		return errors.New(peerUsage)
	}
	flags := flag.NewFlagSet("hospital peer hello", flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("config", "", "this node's configuration file")
	to := flags.String("to", "", "the other hospital")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if *path == "" || *to == "" || flags.NArg() > 0 {
		return errors.New(peerUsage)
	}
	c, err := config.Load(*path)
	if err != nil {
		return err
	}
	g, err := loadNetwork(c, slog.New(slog.NewTextHandler(stderr, nil)))
	if err != nil {
		return err
	}
	if g == nil {
		return errors.New("this node does not talk to other hospitals")
	}
	l, err := g.list()
	if err != nil {
		return err
	}
	m, ok := l.Member(*to)
	if !ok || m.Type != "hospital" {
		return fmt.Errorf("%s is not a hospital in the signed list", *to)
	}
	got, err := g.peer.Hello(ctx, *to, net.JoinHostPort(m.Address.String(), peer.Port))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s version %d\n", got.Name, got.Version)
	return err
}
