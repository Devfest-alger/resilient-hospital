package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/network/agree"
	"github.com/Devfest-alger/resilient-hospital/internal/network/shared"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
)

// sharedRoutes gives the gateway the shared file's routes (#41).
// The second function sends waiting entries until its ctx ends: on return,
// and after a restart (#42).
func sharedRoutes(c *config.Config, n *node.Node, g *gatewayNetwork, a *agree.Agreement, log *slog.Logger) (func(*http.ServeMux), func(context.Context), error) {
	if g.ninKey == nil {
		return nil, nil, errors.New("the network file has no nin_key")
	}
	sealing, err := readSealingKey(g.keyFile)
	if err != nil {
		return nil, nil, err
	}
	files, err := shared.New(shared.Keys{Hospital: c.Hospital, Signing: g.signing, Sealing: sealing, NIN: g.ninKey}, a,
		func() (shared.Members, error) { return g.list() }, n.DB)
	if err != nil {
		return nil, nil, err
	}
	s := &shared.Server{Files: files, DB: n.DB, Staff: n.Staff, Hospital: n.Hospital, Audit: n.Audit, Logger: log}
	return s.Routes, func(ctx context.Context) { files.Run(ctx, 5*time.Second) }, nil
}
