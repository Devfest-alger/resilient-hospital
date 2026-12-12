// Command hospital runs one hospital node.
//
//	hospital -config <file>      run the node
//	hospital keygen -dir <dir>   make the node's key and print its fingerprint
//	hospital directory ...       handle the signed list of hospitals
//	hospital peer hello ...      ask another hospital who it is
//	hospital peer send ...       write to another hospital; it waits while that one is down
//	hospital peer messages ...   what this hospital sent and received
//	hospital peers ...           which hospitals can be reached, and messages waiting
//	hospital courier ...         bundles for hospitals that are cut off, and their receipts
//	hospital agree ...           see what the hospitals agreed on
//	hospital https init ...      make the certificates for the screens
//	hospital audit check ...     verify the audit chain, and its agreed checkpoint
//	hospital audit checkpoint ... agree on the audit's latest fingerprint
//	hospital staff init ...      create the first administrator
//	hospital backup ...          save and restore a node's data, encrypted
//	hospital recovery ...        split the backup key in three parts; two rebuild it
//	hospital demo seed ...       load the invented story into a running hospital
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/lanhttps"
	"github.com/Devfest-alger/resilient-hospital/internal/network/agree"
	"github.com/Devfest-alger/resilient-hospital/internal/network/status"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
	"github.com/Devfest-alger/resilient-hospital/internal/nodetls"
	"github.com/Devfest-alger/resilient-hospital/web"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	if len(os.Args) > 1 && os.Args[1] == "directory" {
		err = runDirectory(os.Args[2:], os.Stdout, os.Stderr)
	} else if len(os.Args) > 1 && os.Args[1] == "join" {
		err = runJoin(ctx, os.Args[2:], os.Stdout, os.Stderr)
	} else if len(os.Args) > 1 && os.Args[1] == "peer" {
		err = runPeer(ctx, os.Args[2:], os.Stdout, os.Stderr)
	} else if len(os.Args) > 1 && os.Args[1] == "peers" {
		err = runPeers(ctx, os.Args[2:], os.Stdout, os.Stderr)
	} else if len(os.Args) > 1 && os.Args[1] == "courier" {
		err = runCourier(ctx, os.Args[2:], os.Stdout, os.Stderr)
	} else if len(os.Args) > 1 && os.Args[1] == "agree" {
		err = runAgree(ctx, os.Args[2:], os.Stdout, os.Stderr)
	} else if len(os.Args) > 1 && os.Args[1] == "https" {
		err = runHTTPS(os.Args[2:], os.Stdout, os.Stderr)
	} else if len(os.Args) > 1 && os.Args[1] == "audit" {
		err = runAudit(ctx, os.Args[2:], os.Stdout, os.Stderr)
	} else if len(os.Args) > 1 && os.Args[1] == "demo" {
		err = runDemo(ctx, os.Args[2:], os.Stdin, os.Stdout, os.Stderr)
	} else if len(os.Args) > 1 && os.Args[1] == "backup" {
		err = runBackup(ctx, os.Args[2:], os.Stdout, os.Stderr)
	} else if len(os.Args) > 1 && os.Args[1] == "recovery" {
		err = runRecovery(ctx, os.Args[2:], os.Stdout, os.Stderr)
	} else if len(os.Args) > 1 && os.Args[1] == "staff" {
		err = runStaff(ctx, os.Args[2:], os.Stdin, os.Stdout, os.Stderr)
	} else {
		err = run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	}
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "hospital:", err)
		os.Exit(1)
	}
}

const usage = "usage: hospital -config <file> | hospital keygen -dir <dir>"

// run starts the node and serves until ctx ends.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "keygen" {
		return nodeKeygen(args[1:], stdout, stderr)
	}
	flags := flag.NewFlagSet("hospital", flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("config", "", "path to the YAML configuration file (required)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *path == "" || flags.NArg() > 0 {
		return errors.New(usage)
	}
	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(stderr, nil))

	// Deny by default: plain HTTP is for this machine only.
	if cfg.TLS == nil && !isLoopback(cfg.Listen) {
		return fmt.Errorf("listen %q is not a loopback address, so tls is required", cfg.Listen)
	}
	var screenTLS *tls.Config
	if cfg.TLS != nil {
		if screenTLS, err = lanhttps.TLSConfig(cfg.TLS.Cert, cfg.TLS.Key); err != nil {
			return fmt.Errorf("tls: %w", err)
		}
	}

	n, err := node.Open(ctx, cfg, logger, node.Options{})
	if err != nil {
		return err
	}
	defer n.Close()

	peers, err := loadNetwork(cfg, logger)
	if err != nil {
		return err
	}

	screens, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	// Before the screens' routes: the shared file needs it.
	var agreement *agree.Agreement
	var extra []func(*http.ServeMux)
	var sendWaiting func(context.Context)
	if peers != nil {
		if agreement, err = openAgreement(cfg, peers, logger); err != nil {
			logger.Error("no agreement with other hospitals", "error", err)
		} else if add, run, closeShared, err := sharedRoutes(cfg, n, peers, agreement, logger); err != nil {
			logger.Warn("no shared file", "error", err)
		} else {
			defer closeShared()
			extra, sendWaiting = append(extra, add), run
		}
	}
	// New hospitals (#180-#182): the invitations, the join door, and the
	// administrator's screen. The door's server starts below.
	var joinHandler http.Handler
	var joinAddress string
	if agreement != nil {
		if book, err := openInvitations(cfg.Data, cfg.Hospital, peers); err != nil {
			logger.Error("no invitations", "error", err)
		} else if door, h, address, err := openJoin(cfg, peers, agreement, book, n.Audit, logger); err != nil {
			book.Close()
			logger.Error("no join door", "error", err)
		} else {
			defer book.Close()
			defer door.Close()
			inviteRoutes(cfg.Hospital, peers, book, n.Audit, logger)
			joinHandler, joinAddress = h, address
			extra = append(extra, hospitalRoutes(cfg.Hospital, peers, book, door, n.Audit, n.Staff, logger))
		}
	}
	api := n.API(extra...)
	var network *status.Tracker
	if peers != nil {
		// Before the peer port opens: it serves the command "hospital peers".
		network = openStatus(cfg, n, peers, logger)
		api = withNetworkStatus(api, n.Staff, network)
	}
	handler := routes(api)
	if screenTLS != nil {
		handler = lanhttps.Secure(handler)
	}
	servers := []served{{newServer(handler, screenTLS), screens}}
	if cfg.RedirectListen != "" {
		ln, err := net.Listen("tcp", cfg.RedirectListen)
		if err != nil {
			screens.Close()
			return err
		}
		_, port, _ := net.SplitHostPort(screens.Addr().String())
		servers = append(servers, served{newServer(lanhttps.Redirect(port), nil), ln})
	}
	if handler, tlsConfig := n.NodePort(); handler != nil {
		host, _, _ := net.SplitHostPort(cfg.Listen)
		address := net.JoinHostPort(host, node.Port)
		if peers != nil {
			address = peers.departments
		}
		ln, err := net.Listen("tcp", address)
		if err != nil {
			screens.Close()
			return fmt.Errorf("node port: %w", err)
		}
		servers = append(servers, served{newServer(handler, tlsConfig), ln})
	}
	logger.Info("started", "hospital", cfg.Hospital, "node", cfg.Name(), "source", n.Log.Source(), "listen", screens.Addr().String(), "tls", screenTLS != nil)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		n.Run(ctx)
	}()
	if peers != nil {
		if sendWaiting != nil {
			wg.Go(func() { sendWaiting(ctx) })
		}
		// Opened before the peer port, which then serves it too.
		if agreement != nil {
			// The gateway's own audit: it records what crosses to other
			// hospitals. Departments keep theirs (#52, docs/audit-checkpoints.md).
			auditRoutes(cfg.Hospital, peers, agreement, n.Audit)
			directoryRoutes(cfg.Hospital, peers, agreement, n.Audit, logger)
			// The join door (#181), on the Nebula address: guests reach it.
			// Like the peer port, it waits for Nebula's address.
			if joinHandler != nil {
				wg.Go(func() { servePeer(ctx, joinAddress, newServer(joinHandler, nil), logger.With("door", "join")) })
			}
			wg.Go(func() {
				if err := agreement.Run(ctx); err != nil {
					logger.Error("agreement stopped", "error", err)
				}
			})
			wg.Go(func() { proposeCheckpoints(ctx, agreement, peers, n.Audit, logger) })
		}
		// Also before the peer port opens: messages to and from other
		// hospitals, which wait in the outbox while one is down (#8).
		messages := openQueue(cfg, n, peers, logger)
		wg.Go(func() { messages.Run(ctx) })
		wg.Go(func() { network.Run(ctx) })
		if peers.testPage != "" {
			ln, err := net.Listen("tcp", peers.testPage)
			if err != nil {
				logger.Error("no test page", "error", err)
			} else {
				logger.Warn("test page open: invented data only", "listen", peers.testPage, "demo", peers.demo)
				page := newServer(testPage(cfg, n, peers, network, messages, logger), nil)
				wg.Go(func() { serve(ctx, served{page, ln}) })
			}
		}
		// Messages for a hospital that stays cut off are also copied into
		// courier bundles (#112).
		outbox := openOutbox(cfg, n, peers, network, logger)
		wg.Go(func() { outbox.Run(ctx) })
		wg.Add(1)
		go func() {
			defer wg.Done()
			servePeer(ctx, peers.address, peers.peer.Server(), logger)
		}()
	}
	err = serve(ctx, servers...)
	cancel()
	wg.Wait() // the reader stops before the database closes
	return err
}

// isLoopback reports whether addr is a host:port on this machine only. An empty
// host (":8080") listens on every interface, so it is not.
func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// nodeKeygen makes the node's TLS key in dir, unless it exists, and prints
// its fingerprint for the other nodes' configuration. It is not the
// hospital's signing key: that one is "hospital directory keygen".
func nodeKeygen(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("hospital keygen", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dir := flags.String("dir", "", "the node's data folder (required)")
	name := flags.String("name", "node", "a name written in the certificate")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *dir == "" || flags.NArg() > 0 {
		return errors.New(usage)
	}
	fp, created, err := nodetls.Generate(*dir, *name)
	if err != nil {
		return err
	}
	if created {
		fmt.Fprintln(stderr, "made a new key in", *dir)
	} else {
		fmt.Fprintln(stderr, "the key in", *dir, "already exists: kept")
	}
	fmt.Fprintln(stdout, fp)
	return nil
}

type served struct {
	srv *http.Server
	ln  net.Listener
}

func newServer(h http.Handler, tlsConfig *tls.Config) *http.Server {
	return &http.Server{
		Handler:           h,
		TLSConfig:         tlsConfig,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       time.Minute,
	}
}

// serve runs every server until ctx ends or one of them fails, then stops
// them all.
func serve(ctx context.Context, servers ...served) error {
	failed := make(chan error, len(servers))
	for _, s := range servers {
		go func() {
			if s.srv.TLSConfig != nil {
				failed <- s.srv.ServeTLS(s.ln, "", "")
			} else {
				failed <- s.srv.Serve(s.ln)
			}
		}()
	}
	var first error
	select {
	case first = <-failed:
	case <-ctx.Done():
	}
	end, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	errs := []error{first}
	for _, s := range servers {
		errs = append(errs, s.srv.Shutdown(end))
	}
	return errors.Join(errs...)
}

// routes returns the screens' port: health, the screens and the node's API.
func routes(api http.Handler) http.Handler {
	mux := http.NewServeMux()
	// Says only that the program is alive: anyone who reaches the port can read it.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, "ok\n")
	})
	web.Routes(mux)
	if api != nil {
		mux.Handle("/api/", api)
	}
	return mux
}
