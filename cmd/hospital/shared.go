package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/network/agree"
	"github.com/Devfest-alger/resilient-hospital/internal/network/partner"
	"github.com/Devfest-alger/resilient-hospital/internal/network/shared"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
	"github.com/Devfest-alger/resilient-hospital/internal/transfer"
)

// sharedRoutes gives the gateway the shared file's routes (#41).
// The second function sends waiting entries until its ctx ends: on return,
// and after a restart (#42).
func sharedRoutes(c *config.Config, n *node.Node, g *gatewayNetwork, a *agree.Agreement, log *slog.Logger) (func(*http.ServeMux), func(context.Context), func(), error) {
	if g.ninKey == nil {
		return nil, nil, nil, errors.New("the network file has no nin_key")
	}
	sealing, err := readSealingKey(g.keyFile)
	if err != nil {
		return nil, nil, nil, err
	}
	files, err := shared.New(shared.Keys{Hospital: c.Hospital, Signing: g.signing, Sealing: sealing, NIN: g.ninKey}, a,
		func() (shared.Members, error) { return g.list() }, n.DB)
	if err != nil {
		return nil, nil, nil, err
	}
	s := &shared.Server{Files: files, DB: n.DB, Staff: n.Staff, Hospital: n.Hospital, Audit: n.Audit, Logger: log}
	partners, err := partner.New(partner.Config{DB: n.DB, Log: n.Log, Hospital: n.Hospital, Audit: n.Audit, Members: func() (partner.Members, error) { return g.list() }, Held: filepath.Join(c.Data, "partner-held.db")})
	if err != nil {
		return nil, nil, nil, err
	}
	relay := &partner.Server{Partners: partners, Staff: n.Staff, Files: files, Logger: log}
	// Transfers (#45): their messages go through the queue, opened later,
	// which takes the handlers from g.
	g.transfers = &transfer.Service{DB: n.DB, Self: c.Hospital, Files: files, Printed: files, FileOf: s.FileOf, Hospital: n.Hospital, Audit: n.Audit,
		Hospitals: func() ([]string, error) {
			l, err := g.list()
			if err != nil {
				return nil, err
			}
			return l.Hospitals(), nil
		}}
	moves := &transfer.Server{Transfers: g.transfers, Staff: n.Staff, Logger: log}
	return func(mux *http.ServeMux) { s.Routes(mux); relay.Routes(mux); moves.Routes(mux) }, func(ctx context.Context) { files.Run(ctx, 5*time.Second) }, func() {
		if err := partners.Close(); err != nil {
			log.Warn("closing the partner waiting area", "error", err)
		}
	}, nil
}
