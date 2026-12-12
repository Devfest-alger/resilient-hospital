package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/network/agree"
	"github.com/Devfest-alger/resilient-hospital/internal/network/peer"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
)

const agreeUsage = "usage: hospital agree status|list|test -config <file> [-text <invented text>]"

// openAgreement joins this gateway to the agreement between hospitals.
func openAgreement(c *config.Config, g *gatewayNetwork, log *slog.Logger) (*agree.Agreement, error) {
	return agree.New(c.Hospital, c.Data, g.peer, g.list, agree.Options{
		Logger: log,
		Address: func(hospital string) (string, error) {
			l, err := g.list()
			if err != nil {
				return "", err
			}
			m, ok := l.Member(hospital)
			if !ok || m.Type != "hospital" {
				return "", fmt.Errorf("%s is not a hospital in the signed list", hospital)
			}
			return net.JoinHostPort(m.Address.String(), peer.Port), nil
		},
	})
}

// runAgree asks this hospital's own running gateway, over its peer port.
func runAgree(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(agreeUsage)
	}
	flags := flag.NewFlagSet("hospital agree", flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("config", "", "the gateway's configuration file (required)")
	text := flags.String("text", "", "test: an invented entry to agree on")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if *path == "" || flags.NArg() > 0 || (args[0] == "test") != (*text != "") {
		return errors.New(agreeUsage)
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
	return askAgree(ctx, g, c.Hospital, args[0], *text, out)
}

func askAgree(ctx context.Context, g *gatewayNetwork, hospital, what, text string, out io.Writer) error {
	ask := func(method, path string, body []byte, v any) error {
		raw, err := g.peer.Call(ctx, hospital, g.address, method, path, body, 1<<20)
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, v)
	}
	switch what {
	case "status":
		var s agree.Status
		if err := ask(http.MethodGet, "/peer/agreement", nil, &s); err != nil {
			return err
		}
		leader := s.Leader
		if leader == "" {
			leader = "nobody"
		}
		fmt.Fprintf(out, "hospital %s: leader %s, last position %d", s.Hospital, leader, s.Position)
		if s.CatchingUp {
			fmt.Fprint(out, ", catching up")
		}
		fmt.Fprintln(out)
	case "list":
		var all []agree.Line
		if err := ask(http.MethodGet, "/peer/agreement/entries", nil, &all); err != nil {
			return err
		}
		for _, e := range all {
			fmt.Fprintf(out, "%d %s %d bytes %s\n", e.Position, e.Hash, e.Size, answerText(e.Decision))
		}
	case "test":
		var r agree.Result
		err := ask(http.MethodPost, "/peer/agreement/entries", []byte(text), &r)
		if status := (*peer.StatusError)(nil); errors.As(err, &status) {
			return fmt.Errorf("not agreed: %w", err)
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "agreed, position %d: %s\n", r.Position, answerText(r.Decision))
	default:
		return errors.New(agreeUsage)
	}
	return nil
}

func answerText(d rules.Decision) string {
	if d.Reason == "" {
		return d.Answer
	}
	return d.Answer + " (" + d.Reason + ")"
}
