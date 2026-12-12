package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/courier"
	"github.com/Devfest-alger/resilient-hospital/internal/network/queue"
	"github.com/Devfest-alger/resilient-hospital/internal/network/status"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
	"github.com/Devfest-alger/resilient-hospital/internal/store"
)

const courierUsage = `usage:
  hospital courier list    -config <gateway file>
  hospital courier export  -config <gateway file> -to <hospital> -dir <folder>
  hospital courier receive -config <gateway file> -in <bundle file> -out <receipt file>
  hospital courier confirm -config <gateway file> -in <receipt file>`

// openOutbox gives the running gateway its courier outbox (#112): every 30
// seconds, messages waiting for a hospital the network status shows as cut
// off are copied into a bundle.
func openOutbox(c *config.Config, n *node.Node, g *gatewayNetwork, t *status.Tracker, log *slog.Logger) *courier.Outbox {
	o := gatewayOutbox(c, n.DB, n.Audit, g)
	o.Logger = log
	o.Unreachable = func(ctx context.Context) ([]string, error) {
		peers, err := t.Snapshot(ctx)
		if err != nil {
			return nil, err
		}
		var cut []string
		for _, p := range peers {
			if !p.Reachable {
				cut = append(cut, p.Name)
			}
		}
		return cut, nil
	}
	return o
}

func gatewayOutbox(c *config.Config, db *sql.DB, trail courier.Recorder, g *gatewayNetwork) *courier.Outbox {
	return &courier.Outbox{
		DB: db, Self: c.Hospital, Signer: g.signing, Audit: trail,
		Directory: func() (courier.Members, error) { return g.list() },
	}
}

// runCourier handles "hospital courier", beside the running gateway, like
// "hospital peer messages": it works on the gateway's database directly.
func runCourier(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(courierUsage)
	}
	flags := flag.NewFlagSet("hospital courier "+args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("config", "", "the gateway's configuration file (required)")
	to := flags.String("to", "", "export: the hospital the bundles go to")
	dir := flags.String("dir", "", "export: the folder on the device")
	in := flags.String("in", "", "receive: a bundle file; confirm: a receipt file")
	receiptOut := flags.String("out", "", "receive: where to write the receipt")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	set := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { set[f.Name] = true })
	want := map[string][]string{
		"list":    {"config"},
		"export":  {"config", "to", "dir"},
		"receive": {"config", "in", "out"},
		"confirm": {"config", "in"},
	}[args[0]]
	if want == nil || flags.NArg() > 0 || len(set) != len(want) {
		return errors.New(courierUsage)
	}
	for _, name := range want {
		if !set[name] {
			return errors.New(courierUsage)
		}
	}
	c, err := config.Load(*path)
	if err != nil {
		return err
	}
	if !c.Gateway {
		return errors.New("bundles to other hospitals leave from the gateway")
	}
	g, err := loadNetwork(c, slog.New(slog.NewTextHandler(stderr, nil)))
	if err != nil {
		return err
	}
	if g == nil {
		return errors.New("this node does not talk to other hospitals")
	}
	db, err := store.Open(ctx, filepath.Join(c.Data, store.File))
	if err != nil {
		return err
	}
	defer db.Close()
	trail, err := audit.Open(filepath.Join(c.Data, node.AuditFile))
	if err != nil {
		return err
	}
	defer trail.Close()
	o := gatewayOutbox(c, db, trail, g)

	switch args[0] {
	case "list":
		bundles, err := o.List(ctx, 50)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, "Courier bundles, newest first:")
		for _, b := range bundles {
			fmt.Fprintf(out, "  %s  to %-6s %-10s %d messages, expires %s\n", b.ID, b.Destination, b.State, b.Messages, b.Expires.Local().Format(time.DateTime))
		}
		return nil
	case "export":
		paths, err := o.Export(ctx, *to, *dir)
		if err != nil {
			return err
		}
		for _, path := range paths {
			fmt.Fprintf(out, "bundle for %s: %s\n", *to, path)
		}
		if len(paths) == 0 {
			fmt.Fprintf(out, "no bundle waits for %s\n", *to)
		}
		return nil
	case "receive":
		raw, err := readLimited(*in, courier.MaxBundle)
		if err != nil {
			return err
		}
		list, err := g.list()
		if err != nil {
			return err
		}
		q := &queue.Queue{DB: db, Self: c.Hospital, Audit: trail}
		r := &courier.Receiver{
			Self: c.Hospital, Directory: list, Seen: &courier.StoreSeen{DB: db}, Audit: trail, Now: time.Now, Signer: g.signing,
			// The waiting area (#14) is not open in the program yet:
			// only messages are taken in, anything else is refused.
			Quarantine: &courier.Messages{DB: db, Self: c.Hospital, Key: g.sealing, Directory: list, Accept: q.Accept, Now: time.Now},
		}
		receipt, err := r.Accept(ctx, raw)
		if err != nil {
			return err
		}
		if err := os.WriteFile(*receiptOut, receipt, 0o600); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "taken in; carry the receipt %s back to the sender\n", *receiptOut)
		return err
	default: // confirm
		raw, err := readLimited(*in, courier.MaxReceipt)
		if err != nil {
			return err
		}
		if err := o.Confirm(ctx, raw); err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, "receipt taken: the bundle is delivered")
		return err
	}
}

// readLimited reads a file from a device, refusing it past limit bytes
// before reading the rest.
func readLimited(path string, limit int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > limit {
		return nil, courier.ErrRejected
	}
	return raw, nil
}
