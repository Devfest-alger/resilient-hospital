package main

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/network/queue"
	"github.com/Devfest-alger/resilient-hospital/internal/network/status"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
	"github.com/Devfest-alger/resilient-hospital/internal/testpage"
)

// testPage is the page to watch and test hospitals talking (#24).
func testPage(c *config.Config, n *node.Node, g *gatewayNetwork, t *status.Tracker, q *queue.Queue, log *slog.Logger) http.Handler {
	s := &testpage.Server{
		Hospital: c.Hospital,
		Peers:    t.Snapshot,
		Send: func(ctx context.Context, to string, text []byte) (string, error) {
			return q.Send(ctx, "test-page", to, queue.KindNote, text)
		},
		Sent:     func(ctx context.Context) ([]queue.Outgoing, error) { return queue.Outbox(ctx, n.DB, 50) },
		Received: func(ctx context.Context) ([]queue.Incoming, error) { return queue.Inbox(ctx, n.DB, 50) },
		Demo:     g.demo,
		Cut:      g.peer.Cut,
		IsCut:    g.peer.IsCut,
		Side:     g.side,
		Listen:   g.testPage,
		Logger:   log,
	}
	return s.Handler()
}
