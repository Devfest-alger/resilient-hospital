package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"strings"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/network/peer"
	"github.com/Devfest-alger/resilient-hospital/internal/network/queue"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
	"github.com/Devfest-alger/resilient-hospital/internal/store"
)

// openQueue gives the gateway its messages to other hospitals (#8). The
// route is added to the peer port, so call it before peer.Server.
func openQueue(c *config.Config, n *node.Node, g *gatewayNetwork, log *slog.Logger) *queue.Queue {
	q := &queue.Queue{
		DB:    n.DB,
		Self:  c.Hospital,
		Audit: n.Audit,
		Kinds: nil, // notes, and transfers below
		Call: func(ctx context.Context, to string, body []byte) ([]byte, error) {
			address, err := hospitalAddress(g, to)
			if err != nil {
				return nil, err
			}
			return g.peer.Call(ctx, to, address, "POST", queue.Path, body, 4<<10)
		},
		Hospitals: func() ([]string, error) {
			l, err := g.list()
			if err != nil {
				return nil, err
			}
			return l.Hospitals(), nil
		},
		Logger: log,
	}
	if g.transfers != nil {
		q.Kinds = g.transfers.Kinds()
	}
	g.peer.Handle("POST "+queue.Path, q.Receive)
	return q
}

// hospitalAddress is where the hospital called to listens: its address in the
// signed list, read again each time, and the peer port.
func hospitalAddress(g *gatewayNetwork, to string) (string, error) {
	l, err := g.list()
	if err != nil {
		return "", err
	}
	m, ok := l.Member(to)
	if !ok || m.Type != "hospital" {
		return "", fmt.Errorf("%s is not a hospital in the signed list", to)
	}
	return net.JoinHostPort(m.Address.String(), peer.Port), nil
}

const messagesUsage = `usage:
  hospital peer send     -config <gateway file> -to <hospital> -text <invented text>
  hospital peer messages -config <gateway file>`

// runMessages handles "hospital peer send" and "hospital peer messages", on
// the gateway, beside the running program: send saves the message in the
// outbox, and the running gateway delivers it.
func runMessages(ctx context.Context, args []string, out, stderr io.Writer) error {
	flags := flag.NewFlagSet("hospital peer "+args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("config", "", "the gateway's configuration file (required)")
	to := flags.String("to", "", "the hospital to write to")
	text := flags.String("text", "", "invented text only")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	send := args[0] == "send"
	if *path == "" || flags.NArg() > 0 || send != (*to != "" && *text != "") || (!send && (*to != "" || *text != "")) {
		return errors.New(messagesUsage)
	}
	c, err := config.Load(*path)
	if err != nil {
		return err
	}
	if !c.Gateway {
		return errors.New("messages to other hospitals leave from the gateway")
	}
	db, err := store.Open(ctx, filepath.Join(c.Data, store.File))
	if err != nil {
		return err
	}
	defer db.Close()

	if send {
		trail, err := audit.Open(filepath.Join(c.Data, node.AuditFile))
		if err != nil {
			return err
		}
		defer trail.Close()
		q := &queue.Queue{DB: db, Self: c.Hospital, Audit: trail}
		id, err := q.Send(ctx, "command-line", *to, queue.KindNote, []byte(*text))
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "message %s to %s: waiting, the gateway sends it\n", id, *to)
		return err
	}

	outbox, err := queue.Outbox(ctx, db, 50)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "Sent, newest first:")
	for _, m := range outbox {
		line := fmt.Sprintf("  %s  to %-6s %-9s tries %d", m.ID, m.To, m.State, m.Attempts)
		if !m.NextTry.IsZero() {
			line += "  next try " + m.NextTry.Format("15:04:05")
		}
		if m.Error != "" {
			line += "  (" + strings.ReplaceAll(m.Error, "\n", " ") + ")"
		}
		fmt.Fprintln(out, line)
	}
	inbox, err := queue.Inbox(ctx, db, 50)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "Received, newest first:")
	for _, m := range inbox {
		// Quoted: a received text never acts on this terminal.
		fmt.Fprintf(out, "  %s  from %-6s at %s  %s %s\n", m.ID, m.From, m.ReceivedAt, m.Kind, queue.Printable(m.Body))
	}
	return nil
}
