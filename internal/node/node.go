// Package node puts one hospital node together: its own database and feed,
// the node port its siblings read, and the reader that keeps it in step
// with them. Nothing here waits for another machine.
package node

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
	"github.com/Devfest-alger/resilient-hospital/internal/nodetls"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
	"github.com/Devfest-alger/resilient-hospital/internal/store"
)

// Port is where nodes of one hospital talk to each other, with mutual TLS.
// Screens use the configured listen address.
const Port = "8443"

// AuditFile is the audit log's name inside the node's data folder.
const AuditFile = "audit.db"

// Node is one running node.
type Node struct {
	DB       *sql.DB
	Log      *feed.Log
	Status   *feed.Status
	Audit    *audit.Log
	Staff    *staff.Service
	Hospital *hospital.Service
	reader   *feed.Reader
	server   *feed.Server
	tls      *tls.Config
}

// Options change how a node runs, for tests.
type Options struct {
	Every, MaxWait time.Duration
	PageSize       int
}

// Open opens the node's database and identity. A node without siblings
// (hospitals B and C) needs no key and opens no node port.
func Open(ctx context.Context, cfg *config.Config, logger *slog.Logger, opt Options) (*Node, error) {
	if err := os.MkdirAll(cfg.Data, 0o700); err != nil {
		return nil, fmt.Errorf("data folder: %w", err)
	}
	db, err := store.Open(ctx, filepath.Join(cfg.Data, store.File))
	if err != nil {
		return nil, err
	}
	trail, err := audit.Open(filepath.Join(cfg.Data, AuditFile))
	if err != nil {
		db.Close()
		return nil, err
	}
	n, err := open(ctx, cfg, logger, opt, db, trail)
	if err != nil {
		trail.Close()
		db.Close()
		return nil, err
	}
	return n, nil
}

func open(ctx context.Context, cfg *config.Config, logger *slog.Logger, opt Options, db *sql.DB, trail *audit.Log) (*Node, error) {
	log, err := feed.OpenLog(ctx, db, cfg.Hospital, cfg.Name(), nil)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(cfg.Siblings))
	for name := range cfg.Siblings {
		names = append(names, name)
	}
	sort.Strings(names)

	n := &Node{DB: db, Log: log, Status: feed.NewStatus(names), Audit: trail, Staff: staff.New(cfg, db, log, trail, logger)}
	n.Hospital = hospital.New(cfg, db, log, n.Staff, trail, logger)
	n.Hospital.Heard = n.Status.Snapshot
	n.reader = &feed.Reader{
		DB: db, Log: log, Status: n.Status, Logger: logger,
		Every: opt.Every, MaxWait: opt.MaxWait, Apply: n.apply,
	}
	if len(names) == 0 {
		return n, nil
	}

	cert, err := nodetls.Load(cfg.Data)
	if err != nil {
		return nil, err
	}
	pins := map[string]string{}
	for _, name := range names {
		s := cfg.Siblings[name]
		if other, ok := pins[s.Fingerprint]; ok {
			return nil, fmt.Errorf("siblings %s and %s have the same fingerprint", other, name)
		}
		pins[s.Fingerprint] = name
		n.reader.Siblings = append(n.reader.Siblings, feed.Sibling{
			Name: name,
			URL:  strings.TrimRight(s.URL, "/"),
			Client: &http.Client{
				Timeout: 10 * time.Second,
				Transport: &http.Transport{
					TLSClientConfig:     nodetls.ClientConfig(cert, s.Fingerprint),
					TLSHandshakeTimeout: 5 * time.Second,
					MaxIdleConnsPerHost: 2,
					IdleConnTimeout:     time.Minute,
				},
			},
		})
	}
	if _, ok := pins[nodetls.Fingerprint(cert.Leaf)]; ok {
		return nil, fmt.Errorf("a sibling has this node's own fingerprint")
	}
	n.server = &feed.Server{Log: log, Names: pins, Copies: cfg.Gateway, PageSize: opt.PageSize, Logger: logger}
	n.tls = nodetls.ServerConfig(cert, pins)
	return n, nil
}

// API returns the screens' routes this node serves.
// extra adds routes that need more than the node: the shared file, on a
// gateway that talks to other hospitals.
func (n *Node) API(extra ...func(*http.ServeMux)) http.Handler {
	mux := http.NewServeMux()
	for _, add := range extra {
		add(mux)
	}
	mux.Handle("GET /api/departments/status", n.Status.Handler())
	n.Staff.Routes(mux)
	n.Hospital.Routes(mux)
	// A page on another site, or another port, must not act for who is here.
	return http.NewCrossOriginProtection().Handler(mux)
}

// apply hands an event from a sibling to every part of the node. Each part
// ignores the types that are not its own.
func (n *Node) apply(ctx context.Context, tx *sql.Tx, e feed.Event) error {
	if err := n.Staff.Apply(ctx, tx, e); err != nil {
		return err
	}
	return n.Hospital.Apply(ctx, tx, e)
}

// NodePort returns the handler and TLS settings of the node port, or nil
// when the node has no siblings.
func (n *Node) NodePort() (http.Handler, *tls.Config) {
	if n.server == nil {
		return nil, nil
	}
	return n.server.Handler(), n.tls
}

// Run keeps the node in step with its siblings until ctx ends.
func (n *Node) Run(ctx context.Context) { n.reader.Run(ctx) }

// Close closes the databases.
func (n *Node) Close() error { return errors.Join(n.Audit.Close(), n.DB.Close()) }
