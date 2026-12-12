package main

import (
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/network/agree"
	"github.com/Devfest-alger/resilient-hospital/internal/network/partner"
	"github.com/Devfest-alger/resilient-hospital/internal/network/shared"
	"github.com/Devfest-alger/resilient-hospital/internal/node"
)

// sharedRoutes gives the gateway the shared file's routes (#41).
func sharedRoutes(c *config.Config, n *node.Node, g *gatewayNetwork, a *agree.Agreement, log *slog.Logger) (func(*http.ServeMux), func() error, error) {
	if g.ninKey == nil {
		return nil, nil, errors.New("the network file has no nin_key")
	}
	sealing, err := readSealingKey(g.keyFile)
	if err != nil {
		return nil, nil, err
	}
	files, err := shared.New(shared.Keys{Hospital: c.Hospital, Signing: g.signing, Sealing: sealing, NIN: g.ninKey}, a,
		func() (shared.Members, error) { return g.list() })
	if err != nil {
		return nil, nil, err
	}
	s := &shared.Server{Files: files, DB: n.DB, Staff: n.Staff, Hospital: n.Hospital, Audit: n.Audit, Logger: log}
	partners, err := partner.New(partner.Config{DB: n.DB, Log: n.Log, Hospital: n.Hospital, Audit: n.Audit, Members: func() (partner.Members, error) { return g.list() }, Held: filepath.Join(c.Data, "partner-held.db")})
	if err != nil {
		return nil, nil, err
	}
	relay := &partner.Server{Partners: partners, Staff: n.Staff, Files: files, Logger: log}
	return func(mux *http.ServeMux) { s.Routes(mux); relay.Routes(mux) }, partners.Close, nil
}
