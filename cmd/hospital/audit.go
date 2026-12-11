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
	"os"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/network/agree"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
)

const auditUsage = `usage:
  hospital audit check -db <file>              check one audit database alone
  hospital audit check -config <file>          on a gateway: also compare with the last agreed checkpoint
  hospital audit checkpoint -config <file>     on a gateway: agree on the audit's latest fingerprint now`

// checkpointEvery is how often a gateway proposes its audit's fingerprint.
const checkpointEvery = 10 * time.Minute

// runAudit handles `hospital audit ...`. It returns an error when the chain is
// broken, or differs from its checkpoint, so the command exits with a failure
// code.
func runAudit(ctx context.Context, args []string, out, stderr io.Writer) error {
	if len(args) == 0 || (args[0] != "check" && args[0] != "checkpoint") {
		return errors.New(auditUsage)
	}
	flags := flag.NewFlagSet("audit "+args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	db := flags.String("db", "", "path to the audit database")
	path := flags.String("config", "", "the gateway's configuration file")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() > 0 || (*db == "") == (*path == "") || (args[0] == "checkpoint" && *path == "") {
		return errors.New(auditUsage)
	}
	if *db != "" {
		return checkFile(ctx, *db, out)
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
		return errors.New("this node does not talk to other hospitals: checkpoints are agreed by the gateway")
	}
	return askAudit(ctx, g, c.Hospital, args[0], out)
}

func checkFile(ctx context.Context, db string, out io.Writer) error {
	// Opening would create an empty log. A check must never do that.
	if _, err := os.Stat(db); err != nil {
		return fmt.Errorf("audit database: %w", err)
	}
	l, err := audit.Open(db)
	if err != nil {
		return err
	}
	defer l.Close()
	n, head, err := l.Check(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "audit chain intact: %d lines, head %x\n", n, head)
	return nil
}

// auditAnswer is what the gateway tells the command. Problem is set when the
// check failed or nothing was agreed.
type auditAnswer struct {
	Lines        int64          `json:"lines"`
	Position     uint64         `json:"position"`
	CheckedLines int64          `json:"checked_lines"` // covered by the checkpoint
	Decision     rules.Decision `json:"decision"`
	Problem      string         `json:"problem,omitempty"`
}

// auditRoutes lets this hospital's own command check its gateway's audit and
// propose its checkpoint. Only the hospital itself may ask, never another one.
func auditRoutes(hospital string, g *gatewayNetwork, agreement *agree.Agreement, trail *audit.Log) {
	reply := func(w http.ResponseWriter, a auditAnswer, err error) {
		if err != nil {
			a.Problem = err.Error()
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(a)
	}
	self := func(w http.ResponseWriter, caller string) bool {
		if caller != hospital {
			http.Error(w, "refused", http.StatusForbidden)
			return false
		}
		return true
	}
	g.peer.Handle("GET /peer/audit/checkpoint", func(w http.ResponseWriter, r *http.Request, caller string) {
		if !self(w, caller) {
			return
		}
		c, err := agreement.CheckAudit(r.Context(), trail, g.sealing)
		reply(w, auditAnswer{Lines: c.Lines, Position: c.Position, CheckedLines: c.Agreed.Lines}, err)
	})
	g.peer.Handle("POST /peer/audit/checkpoint", func(w http.ResponseWriter, r *http.Request, caller string) {
		if !self(w, caller) {
			return
		}
		res, err := agreement.CheckpointAudit(r.Context(), trail, g.signing, g.sealing, time.Now())
		reply(w, auditAnswer{Position: res.Position, Decision: res.Decision}, err)
	})
}

// proposeCheckpoints agrees on the gateway's audit fingerprint now and then,
// until ctx ends. A check that fails is logged as an error, and nothing is
// proposed over it.
func proposeCheckpoints(ctx context.Context, agreement *agree.Agreement, g *gatewayNetwork, trail *audit.Log, log *slog.Logger) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(checkpointEvery):
		}
		res, err := agreement.CheckpointAudit(ctx, trail, g.signing, g.sealing, time.Now())
		var broken *audit.BreakError
		switch {
		case errors.As(err, &broken):
			log.Error("audit differs from its last agreed checkpoint", "error", err)
		case err != nil:
			log.Info("audit checkpoint not agreed, trying again later", "error", err)
		case res.Answer != rules.Accepted:
			log.Error("audit checkpoint refused", "position", res.Position, "answer", res.Answer, "reason", res.Reason)
		}
	}
}

func askAudit(ctx context.Context, g *gatewayNetwork, hospital, what string, out io.Writer) error {
	method := http.MethodGet
	if what == "checkpoint" {
		method = http.MethodPost
	}
	raw, err := g.peer.Call(ctx, hospital, g.address, method, "/peer/audit/checkpoint", nil, 4<<10)
	if err != nil {
		return err
	}
	var a auditAnswer
	if err := json.Unmarshal(raw, &a); err != nil {
		return err
	}
	switch {
	case a.Problem != "" && what == "checkpoint":
		return fmt.Errorf("not agreed: %s", a.Problem)
	case a.Problem != "":
		return errors.New(a.Problem)
	case what == "checkpoint":
		fmt.Fprintf(out, "agreed, position %d: %s\n", a.Position, answerText(a.Decision))
		if a.Decision.Answer != rules.Accepted {
			return errors.New("the checkpoint was refused")
		}
	case a.Position == 0:
		fmt.Fprintf(out, "audit chain intact: %d lines, no agreed checkpoint yet\n", a.Lines)
	default:
		fmt.Fprintf(out, "audit chain intact: %d lines, the first %d match the checkpoint agreed at position %d\n", a.Lines, a.CheckedLines, a.Position)
	}
	return nil
}
