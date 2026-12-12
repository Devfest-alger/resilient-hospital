package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/network/invite"
)

// The gateway keeps its invitations (#180). Only its own key may ask it for
// one: the command runs on the gateway.
const (
	invitePath   = "/peer/directory/invite"
	invitesFile  = "invitations.db"
	maxInviteAsk = 256
)

type inviteAnswer struct {
	Code    string `json:"code,omitempty"`
	Name    string `json:"name,omitempty"`
	Expires int64  `json:"expires,omitempty"`
	Problem string `json:"problem,omitempty"`
}

// openInvitations opens the gateway's book of invitations.
func openInvitations(data, hospital string, g *gatewayNetwork) (*invite.Book, error) {
	return invite.Open(filepath.Join(data, invitesFile), hospital, g.signing)
}

func inviteRoutes(hospital string, g *gatewayNetwork, book *invite.Book, trail *audit.Log, log *slog.Logger) {
	g.peer.Handle("POST "+invitePath, func(w http.ResponseWriter, r *http.Request, caller string) {
		if caller != hospital {
			http.Error(w, "refused", http.StatusForbidden)
			return
		}
		name, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxInviteAsk))
		a := makeInvite(r.Context(), book, trail, string(name), audit.Record{Who: "gateway", Role: "directory"}, log)
		if err != nil {
			a = inviteAnswer{Problem: err.Error()}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(a)
	})
}

// makeInvite makes an invitation for name and audits it under by's name and
// role. Not recorded, not given: without the audit line, no code.
func makeInvite(ctx context.Context, book *invite.Book, trail *audit.Log, name string, by audit.Record, log *slog.Logger) inviteAnswer {
	a := inviteAnswer{Name: name}
	var err error
	if !validName(name) {
		err = errors.New("a name of letters, digits and dashes, 1 to 64")
	}
	var inv invite.Invitation
	if err == nil {
		a.Code, inv, err = book.Make(ctx, name, time.Now())
		a.Expires = inv.Expires
	}
	line := audit.Record{Who: by.Who, Role: by.Role, Action: "invite", Decision: audit.Allowed}
	if err != nil {
		a.Code, a.Problem = "", err.Error()
		line.Decision, line.Reason = audit.Denied, "invitation not made: "+a.Problem
	} else {
		// Never the code: it is the secret.
		line.Reason = fmt.Sprintf("invitation for %s, until %s", name, time.Unix(a.Expires, 0).UTC().Format(time.RFC3339))
	}
	if _, err := trail.Append(context.WithoutCancel(ctx), line); err != nil {
		log.Error("invitation not audited", "error", err)
		return inviteAnswer{Problem: "not recorded in the audit"}
	}
	return a
}

func validName(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// inviteHospital is "hospital directory invite -config <gateway> -name <name>".
func inviteHospital(configPath, name string, out, stderr io.Writer) error {
	c, err := config.Load(configPath)
	if err != nil {
		return err
	}
	g, err := loadNetwork(c, slog.New(slog.NewTextHandler(stderr, nil)))
	if err != nil {
		return err
	}
	if g == nil {
		return errors.New("this node does not talk to other hospitals: invitations are made on the gateway")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return askInvite(ctx, g, c.Hospital, name, out)
}

func askInvite(ctx context.Context, g *gatewayNetwork, hospital, name string, out io.Writer) error {
	body, err := g.peer.Call(ctx, hospital, g.address, http.MethodPost, invitePath, []byte(name), 4<<10)
	if err != nil {
		return err
	}
	var a inviteAnswer
	if err := json.Unmarshal(body, &a); err != nil {
		return err
	}
	if a.Problem != "" {
		return errors.New(a.Problem)
	}
	fmt.Fprintf(out, "invitation for %s, valid until %s, once:\n%s\nGive it to %s in person or by phone, never by email.\n",
		a.Name, time.Unix(a.Expires, 0).Format("15:04"), a.Code, a.Name)
	return nil
}
