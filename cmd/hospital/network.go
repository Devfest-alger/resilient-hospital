package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/network/queue"
	"github.com/Devfest-alger/resilient-hospital/internal/network/status"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

const peersUsage = "usage: hospital peers -config <gateway file>"

// statusPath is where this hospital's own command reads the network status,
// on the peer port.
const statusPath = "/peer/network"

// openStatus gives the gateway its view of the other hospitals (#9). The
// route is added to the peer port, so call it before peer.Server.
func openStatus(c *config.Config, n *node.Node, g *gatewayNetwork, log *slog.Logger) *status.Tracker {
	t := &status.Tracker{
		Self: c.Hospital,
		Ask: func(ctx context.Context, to string) error {
			address, err := hospitalAddress(g, to)
			if err != nil {
				return err
			}
			_, err = g.peer.Hello(ctx, to, address)
			return err
		},
		Hospitals: func() ([]string, error) {
			l, err := g.list()
			if err != nil {
				return nil, err
			}
			return l.Hospitals(), nil
		},
		Waiting: func(ctx context.Context) (map[string]int, error) { return queue.WaitingCounts(ctx, n.DB) },
		Logger:  log,
	}
	answer := t.Handler()
	g.peer.Handle("GET "+statusPath, func(w http.ResponseWriter, r *http.Request, caller string) {
		// Only this hospital's own command: deny by default.
		if caller != c.Hospital {
			http.Error(w, "refused", http.StatusForbidden)
			return
		}
		answer.ServeHTTP(w, r)
	})
	return t
}

// withNetworkStatus adds GET /api/network/status to the screens' routes. It
// needs a signed-in account, and shows nothing medical.
func withNetworkStatus(api http.Handler, s *staff.Service, t *status.Tracker) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/api/", api)
	mux.Handle("GET /api/network/status", s.SignedIn(t.Handler()))
	return mux
}

// runPeers handles "hospital peers": it asks this hospital's own running
// gateway, over its peer port, like "hospital agree".
func runPeers(ctx context.Context, args []string, out, stderr io.Writer) error {
	flags := flag.NewFlagSet("hospital peers", flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("config", "", "the gateway's configuration file (required)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *path == "" || flags.NArg() > 0 {
		return errors.New(peersUsage)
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
	return askPeers(ctx, g, c.Hospital, out)
}

func askPeers(ctx context.Context, g *gatewayNetwork, hospital string, out io.Writer) error {
	raw, err := g.peer.Call(ctx, hospital, g.address, http.MethodGet, statusPath, nil, 1<<20)
	if err != nil {
		return err
	}
	var got struct {
		Data []status.Peer `json:"data"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		return err
	}
	for _, p := range got.Data {
		state := "unreachable"
		if p.Reachable {
			state = "reachable"
		}
		seen := "never seen"
		if !p.LastSeen.IsZero() {
			seen = "last seen " + p.LastSeen.Local().Format(time.TimeOnly)
		}
		fmt.Fprintf(out, "%s %s, %s, %d waiting\n", p.Name, state, seen, p.Waiting)
	}
	return nil
}
