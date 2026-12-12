package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/network/agree"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
)

// The gateway's own route to propose a signed list as an agreed entry (#179).
// Only this hospital's own key may call it: the command runs on the gateway.
const proposePath = "/peer/directory/propose"

type proposeAnswer struct {
	Version  uint64 `json:"version,omitempty"`
	Position uint64 `json:"position,omitempty"`
	rules.Decision
	Problem string `json:"problem,omitempty"`
}

// listEntry is the agreed entry that carries a signed list file.
func listEntry(file []byte) []byte {
	return append([]byte(rules.ListPrefix), file...)
}

func directoryRoutes(hospital string, g *gatewayNetwork, agreement *agree.Agreement, trail *audit.Log, log *slog.Logger) {
	g.peer.Handle("POST "+proposePath, func(w http.ResponseWriter, r *http.Request, caller string) {
		if caller != hospital {
			http.Error(w, "refused", http.StatusForbidden)
			return
		}
		var a proposeAnswer
		file, err := io.ReadAll(http.MaxBytesReader(w, r.Body, agree.MaxEntry-int64(len(rules.ListPrefix))))
		if err == nil {
			// Read, never trusted: the agreement decides.
			if c, _, err := directory.Inspect(file); err == nil {
				a.Version = c.Version
			}
			if a.Position, err = agreement.Propose(r.Context(), listEntry(file)); err == nil {
				a.Decision, err = agreement.Decision(r.Context(), a.Position)
			}
		}
		if err != nil {
			a.Problem = err.Error()
		}
		// Every proposal is in the audit, with the hospitals' answer.
		line := audit.Record{Who: "gateway", Role: "directory", Action: "directory_propose", Decision: audit.Allowed,
			Reason: fmt.Sprintf("signed list version %d: %s", a.Version, proposeText(a))}
		if a.Problem != "" || a.Answer != rules.Accepted {
			line.Decision = audit.Denied
		}
		if _, err := trail.Append(context.WithoutCancel(r.Context()), line); err != nil {
			log.Error("proposal not audited", "error", err)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(a)
	})
}

func proposeText(a proposeAnswer) string {
	if a.Problem != "" {
		return "not agreed: " + a.Problem
	}
	return fmt.Sprintf("agreed at position %d, %s", a.Position, answerText(a.Decision))
}

// proposeList is "hospital directory propose -config <gateway> -file <list>".
func proposeList(configPath, file string, out, stderr io.Writer) error {
	c, err := config.Load(configPath)
	if err != nil {
		return err
	}
	g, err := loadNetwork(c, slog.New(slog.NewTextHandler(stderr, nil)))
	if err != nil {
		return err
	}
	if g == nil {
		return errors.New("this node does not talk to other hospitals: a list is proposed on the gateway")
	}
	raw, err := readSmall(file, agree.MaxEntry)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), agree.Wait+10*time.Second)
	defer cancel()
	return askPropose(ctx, g, c.Hospital, raw, out)
}

func askPropose(ctx context.Context, g *gatewayNetwork, hospital string, file []byte, out io.Writer) error {
	body, err := g.peer.Call(ctx, hospital, g.address, http.MethodPost, proposePath, file, 4<<10)
	if err != nil {
		return err
	}
	var a proposeAnswer
	if err := json.Unmarshal(body, &a); err != nil {
		return err
	}
	fmt.Fprintf(out, "signed list version %d: %s\n", a.Version, proposeText(a))
	if a.Problem != "" || a.Answer != rules.Accepted {
		return errors.New("the list was not accepted")
	}
	return nil
}
