// Command hospital runs one hospital node.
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
	"syscall"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/lanhttps"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	if len(os.Args) > 1 && os.Args[1] == "directory" {
		err = runDirectory(os.Args[2:], os.Stdout, os.Stderr)
	} else if len(os.Args) > 1 && os.Args[1] == "https" {
		err = runHTTPS(os.Args[2:], os.Stdout, os.Stderr)
	} else {
		err = run(ctx, os.Args[1:], os.Stderr)
	}
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "hospital:", err)
		os.Exit(1)
	}
}

// run starts the node and serves until ctx ends.
func run(ctx context.Context, args []string, stderr io.Writer) error {
	flags := flag.NewFlagSet("hospital", flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("config", "", "path to the YAML configuration file (required)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *path == "" || flags.NArg() > 0 {
		return errors.New("usage: hospital -config <file>")
	}
	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}

	// Deny by default: plain HTTP is for this machine only.
	if cfg.TLS == nil && !isLoopback(cfg.Listen) {
		return fmt.Errorf("listen %q is not a loopback address, so tls is required", cfg.Listen)
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(stderr, nil))
	if cfg.TLS == nil {
		logger.Info("started", "hospital", cfg.Hospital, "listen", ln.Addr().String(), "tls", false)
		return serve(ctx, ln, routes())
	}
	tlsCfg, err := lanhttps.TLSConfig(cfg.TLS.Cert, cfg.TLS.Key)
	if err != nil {
		ln.Close()
		return fmt.Errorf("tls: %w", err)
	}
	if cfg.RedirectListen != "" {
		rln, err := net.Listen("tcp", cfg.RedirectListen)
		if err != nil {
			ln.Close()
			return err
		}
		_, port, _ := net.SplitHostPort(ln.Addr().String())
		go serve(ctx, rln, lanhttps.Redirect(port))
	}
	logger.Info("started", "hospital", cfg.Hospital, "listen", ln.Addr().String(), "tls", true)
	return serve(ctx, tls.NewListener(ln, tlsCfg), lanhttps.Secure(routes()))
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

func serve(ctx context.Context, ln net.Listener, handler http.Handler) error {
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       time.Minute,
	}
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(ln) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
		end, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(end)
	}
}

func routes() http.Handler {
	mux := http.NewServeMux()
	// Says only that the program is alive: anyone who reaches the port can read it.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, "ok\n")
	})
	return mux
}
