package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/network/agree"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
	"github.com/Devfest-alger/resilient-hospital/internal/network/invite"
	"github.com/Devfest-alger/resilient-hospital/internal/network/join"
	"github.com/Devfest-alger/resilient-hospital/internal/network/peer"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
)

// JoinPort is the join door, the only port a guest reaches (scripts/firewall.sh).
const JoinPort = "7443"

const (
	joinsFile   = "joins.db"
	joinsPath   = "/peer/joins"              // any hospital: the requests at this door
	joinSign    = "/peer/joins/sign"         // any hospital: its signature on one
	requestsMy  = "/peer/directory/requests" // this hospital: every door's requests
	approvePath = "/peer/directory/approve"  // this hospital: approve one
	agreedPath  = "/peer/directory/agreed"   // this hospital: the list it trusts now
)

// trustedList is the list this gateway trusts now: the last agreed one, or the
// one it imported (#179; applying agreed lists is #172).
func trustedList(agreement *agree.Agreement, g *gatewayNetwork) func(context.Context) (*directory.List, error) {
	return func(ctx context.Context) (*directory.List, error) {
		raw, err := agreement.AgreedList(ctx)
		if err != nil {
			return nil, err
		}
		if raw == nil {
			return g.list()
		}
		return directory.Load(raw)
	}
}

// openJoin opens the join door and its routes. It returns the door's handler
// and where it listens: the gateway's Nebula address only, port 7443.
func openJoin(c *config.Config, g *gatewayNetwork, agreement *agree.Agreement, book *invite.Book, trail *audit.Log, log *slog.Logger) (*join.Door, http.Handler, string, error) {
	door, err := join.Open(filepath.Join(c.Data, joinsFile), c.Hospital, book)
	if err != nil {
		return nil, nil, "", err
	}
	door.Base = trustedList(agreement, g)
	door.Propose = func(ctx context.Context, entry []byte) (uint64, rules.Decision, error) {
		p, err := agreement.Propose(ctx, entry)
		if err != nil {
			return 0, rules.Decision{}, err
		}
		d, err := agreement.Decision(ctx, p)
		return p, d, err
	}
	door.Audit = gatewayAudit(trail)
	joinRoutes(c.Hospital, g, door, log)

	host, _, _ := net.SplitHostPort(g.address)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /join", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, join.MaxRequest))
		if err != nil {
			http.Error(w, "too large", http.StatusRequestEntityTooLarge)
			return
		}
		waiting, err := door.Ask(r.Context(), body)
		switch {
		case errors.Is(err, join.ErrBusy):
			http.Error(w, err.Error(), http.StatusTooManyRequests)
			return
		case err != nil:
			log.Info("join request refused", "from", r.RemoteAddr, "error", err)
			// The reason helps an honest newcomer; it reveals nothing the
			// code's holder does not know.
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		waiting.Draft = nil
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(waiting)
	})
	return door, mux, net.JoinHostPort(host, JoinPort), nil
}

func gatewayAudit(trail *audit.Log) func(ctx context.Context, action, decision, reason string) error {
	return func(ctx context.Context, action, decision, reason string) error {
		_, err := trail.Append(context.WithoutCancel(ctx), audit.Record{Who: "gateway", Role: "directory", Action: action, Decision: decision, Reason: reason})
		return err
	}
}

// isHospital: the caller's type comes from our signed list, never from it.
func isHospital(g *gatewayNetwork, name string) bool {
	l, err := g.list()
	if err != nil {
		return false
	}
	m, ok := l.Member(name)
	return ok && m.Type == "hospital"
}

type signAsk struct {
	At          string `json:"at"`
	ID          string `json:"id"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Signature   []byte `json:"signature,omitempty"`
}

type joinAnswer struct {
	Requests []join.Waiting `json:"requests,omitempty"`
	Request  *join.Waiting  `json:"request,omitempty"`
	Problem  string         `json:"problem,omitempty"`
}

func replyJSON(w http.ResponseWriter, a joinAnswer, err error) {
	if err != nil {
		a.Problem = err.Error()
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(a)
}

func joinRoutes(hospital string, g *gatewayNetwork, door *join.Door, log *slog.Logger) {
	g.peer.Handle("GET "+joinsPath, func(w http.ResponseWriter, r *http.Request, caller string) {
		if !isHospital(g, caller) {
			http.Error(w, "refused", http.StatusForbidden)
			return
		}
		list, err := door.List(r.Context())
		replyJSON(w, joinAnswer{Requests: list}, err)
	})
	g.peer.Handle("POST "+joinSign, func(w http.ResponseWriter, r *http.Request, caller string) {
		if !isHospital(g, caller) {
			http.Error(w, "refused", http.StatusForbidden)
			return
		}
		var ask signAsk
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&ask); err != nil {
			replyJSON(w, joinAnswer{}, join.ErrRequest)
			return
		}
		// The signer is the caller, as its certificate proves.
		got, err := door.Sign(r.Context(), ask.ID, caller, ask.Signature)
		got.Draft = nil
		replyJSON(w, joinAnswer{Request: &got}, err)
	})
	self := func(w http.ResponseWriter, caller string) bool {
		if caller != hospital {
			http.Error(w, "refused", http.StatusForbidden)
			return false
		}
		return true
	}
	g.peer.Handle("GET "+requestsMy, func(w http.ResponseWriter, r *http.Request, caller string) {
		if !self(w, caller) {
			return
		}
		all, err := everyDoor(r.Context(), hospital, g, door, log)
		replyJSON(w, joinAnswer{Requests: all}, err)
	})
	g.peer.Handle("GET "+agreedPath, func(w http.ResponseWriter, r *http.Request, caller string) {
		if !self(w, caller) {
			return
		}
		l, err := door.Base(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write(l.File())
	})
	g.peer.Handle("POST "+approvePath, func(w http.ResponseWriter, r *http.Request, caller string) {
		if !self(w, caller) {
			return
		}
		var ask signAsk
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&ask); err != nil {
			replyJSON(w, joinAnswer{}, join.ErrRequest)
			return
		}
		got, err := approveAudited(r.Context(), hospital, g, door, ask, door.Audit, log)
		got.Draft = nil
		replyJSON(w, joinAnswer{Request: &got}, err)
	})
}

// everyDoor collects the requests at this door and every other hospital's.
// A hospital out of reach is skipped: its requests show when it is back.
func everyDoor(ctx context.Context, hospital string, g *gatewayNetwork, door *join.Door, log *slog.Logger) ([]join.Waiting, error) {
	all, err := door.List(ctx)
	if err != nil {
		return nil, err
	}
	l, err := g.list()
	if err != nil {
		return nil, err
	}
	for _, name := range l.Hospitals() {
		if name == hospital {
			continue
		}
		var a joinAnswer
		if err := callPeer(ctx, g, l, name, http.MethodGet, joinsPath, nil, &a); err != nil {
			log.Info("no join requests from", "hospital", name, "error", err)
			continue
		}
		for _, w := range a.Requests {
			w.At = name // where it is, as we called it
			all = append(all, w)
		}
	}
	return all, nil
}

func callPeer(ctx context.Context, g *gatewayNetwork, l *directory.List, name, method, path string, body []byte, into *joinAnswer) error {
	m, ok := l.Member(name)
	if !ok || m.Type != "hospital" {
		return fmt.Errorf("%s is not a hospital in the signed list", name)
	}
	raw, err := g.peer.Call(ctx, name, net.JoinHostPort(m.Address.String(), peer.Port), method, path, body, 1<<20)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

// approveAudited approves, and writes the attempt to the audit with write.
func approveAudited(ctx context.Context, hospital string, g *gatewayNetwork, door *join.Door, ask signAsk,
	write func(ctx context.Context, action, decision, reason string) error, log *slog.Logger) (join.Waiting, error) {
	got, err := approve(ctx, hospital, g, door, ask)
	decision, reason := "allowed", fmt.Sprintf("approved the join request %s at %s, list %s", ask.ID, ask.At, ask.Fingerprint)
	if err != nil {
		decision, reason = "denied", fmt.Sprintf("approval of the join request %s at %s refused: %v", ask.ID, ask.At, err)
	}
	if aerr := write(ctx, "join_approve", decision, reason); aerr != nil {
		log.Error("approval not audited", "error", aerr)
	}
	return got, err
}

// approve fetches the request, checks it is the draft the person approved,
// and the trusted list plus one hospital, then signs it and sends the
// signature to the door that holds it.
func approve(ctx context.Context, hospital string, g *gatewayNetwork, door *join.Door, ask signAsk) (join.Waiting, error) {
	var w join.Waiting
	var err error
	if ask.At == hospital {
		w, err = door.Get(ctx, ask.ID)
	} else {
		var l *directory.List
		if l, err = g.list(); err == nil {
			var a joinAnswer
			if err = callPeer(ctx, g, l, ask.At, http.MethodGet, joinsPath, nil, &a); err == nil {
				err = join.ErrUnknown
				for _, r := range a.Requests {
					if r.ID == ask.ID {
						w, err = r, nil
					}
				}
			}
		}
	}
	if err != nil {
		return w, err
	}
	// The fingerprint of the bytes received, not the one they claim.
	fp, err := directory.Fingerprint(w.Draft)
	if err != nil || fp != strings.ToLower(strings.TrimSpace(ask.Fingerprint)) {
		return w, errors.New("the request's list is not the one you read: check the fingerprint")
	}
	base, err := door.Base(ctx)
	if err != nil {
		return w, err
	}
	if _, err := join.Check(base, w.Draft); err != nil {
		return w, err
	}
	sig, err := directory.Signature(w.Draft, g.signing)
	if err != nil {
		return w, err
	}
	if ask.At == hospital {
		return door.Sign(ctx, ask.ID, hospital, sig)
	}
	l, err := g.list()
	if err != nil {
		return w, err
	}
	body, _ := json.Marshal(signAsk{ID: ask.ID, Signature: sig})
	var a joinAnswer
	if err := callPeer(ctx, g, l, ask.At, http.MethodPost, joinSign, body, &a); err != nil {
		return w, err
	}
	if a.Request != nil {
		w = *a.Request
	}
	if a.Problem != "" {
		return w, errors.New(a.Problem)
	}
	return w, nil
}

// --- the commands -------------------------------------------------------

// askGateway calls this gateway's own peer port.
func askGateway(ctx context.Context, g *gatewayNetwork, hospital, method, path string, body []byte) (joinAnswer, error) {
	var a joinAnswer
	raw, err := g.peer.Call(ctx, hospital, g.address, method, path, body, 4<<20)
	if err != nil {
		return a, err
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, err
	}
	if a.Problem != "" {
		return a, errors.New(a.Problem)
	}
	return a, nil
}

func describe(out io.Writer, w join.Waiting) {
	fmt.Fprintf(out, "request %s at %s: %s wants to join\n  address %s, range %s\n  list fingerprint %s\n  signed by %d of the %d needed: %s (may sign: %s)\n  state: %s",
		w.ID, w.At, w.Name, w.Address, w.Range, w.Fingerprint, len(w.SignedBy), w.Need, strings.Join(w.SignedBy, ", "), strings.Join(w.Signers, ", "), w.State)
	if w.State == join.Proposed {
		fmt.Fprintf(out, ", agreed at position %d: %s %s", w.Position, w.Answer, w.Reason)
	}
	fmt.Fprintln(out)
}

// gatewayCommand loads the gateway's identity, for a command on the gateway.
func gatewayCommand(configPath string, stderr io.Writer) (*config.Config, *gatewayNetwork, error) {
	c, err := config.Load(configPath)
	if err != nil {
		return nil, nil, err
	}
	g, err := loadNetwork(c, slog.New(slog.NewTextHandler(stderr, nil)))
	if err != nil {
		return nil, nil, err
	}
	if g == nil {
		return nil, nil, errors.New("this node does not talk to other hospitals: run it on the gateway")
	}
	return c, g, nil
}

func listRequests(configPath string, out, stderr io.Writer) error {
	c, g, err := gatewayCommand(configPath, stderr)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a, err := askGateway(ctx, g, c.Hospital, http.MethodGet, requestsMy, nil)
	if err != nil {
		return err
	}
	if len(a.Requests) == 0 {
		fmt.Fprintln(out, "no join requests")
	}
	for _, w := range a.Requests {
		describe(out, w)
	}
	return nil
}

// showAgreed prints the list this gateway trusts now, as "show" does.
func showAgreed(configPath string, out, stderr io.Writer) error {
	c, g, err := gatewayCommand(configPath, stderr)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	raw, err := g.peer.Call(ctx, c.Hospital, g.address, http.MethodGet, agreedPath, nil, 1<<20)
	if err != nil {
		return err
	}
	l, err := directory.Load(raw)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "trusted now: version %d, hospitals %s\n", l.Version(), strings.Join(l.Hospitals(), ", "))
	return nil
}

func approveRequest(configPath, at, id, fingerprint string, out, stderr io.Writer) error {
	c, g, err := gatewayCommand(configPath, stderr)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), agree.Wait+30*time.Second)
	defer cancel()
	body, _ := json.Marshal(signAsk{At: at, ID: id, Fingerprint: fingerprint})
	a, err := askGateway(ctx, g, c.Hospital, http.MethodPost, approvePath, body)
	if a.Request != nil && a.Request.ID != "" {
		describe(out, *a.Request)
	}
	return err
}

const joinUsage = `usage, on the new hospital's own PC, already on Nebula with its guest certificate:
  hospital join -name D -via 10.42.1.1:7443 -code <invitation> -keys <folder> -ca <its ca.crt> -address 10.42.4.1 -range 10.42.4.0/24`

// runJoin is "hospital join": it sends public parts only. The keys are made
// in -keys (directory keygen) if they are not there, and never leave it.
func runJoin(ctx context.Context, args []string, out, stderr io.Writer) error {
	flags := flag.NewFlagSet("hospital join", flag.ContinueOnError)
	flags.SetOutput(stderr)
	name := flags.String("name", "", "this hospital's name")
	via := flags.String("via", "", "the inviting hospital's join door, Nebula address:7443")
	code := flags.String("code", "", "the invitation code")
	keys := flags.String("keys", "", "folder of this hospital's keys")
	caFile := flags.String("ca", "", "this hospital's Nebula authority certificate (ca.crt)")
	address := flags.String("address", "", "this hospital's Nebula address")
	rng := flags.String("range", "", "this hospital's Nebula range")
	if err := flags.Parse(args); err != nil {
		return err
	}
	for _, v := range []string{*name, *via, *code, *keys, *caFile, *address, *rng} {
		if v == "" || flags.NArg() > 0 {
			return errors.New(joinUsage)
		}
	}
	r, err := joinRequest(*name, *code, *keys, *caFile, *address, *rng, stderr)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(r)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+*via+"/join", bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("refused: %s", strings.TrimSpace(string(answer)))
	}
	var w join.Waiting
	if err := json.Unmarshal(answer, &w); err != nil {
		return err
	}
	describe(out, w)
	fmt.Fprintf(out, "Read this fingerprint to each hospital's administrator by phone: %s\n", w.Fingerprint)
	return nil
}

// joinRequest builds the request from public files only.
func joinRequest(name, code, keys, caFile, address, rng string, stderr io.Writer) (join.Request, error) {
	r := join.Request{Code: code, Name: name, Address: address, Range: rng}
	keyFile := filepath.Join(keys, name+".key")
	if _, err := os.Stat(keyFile); errors.Is(err, os.ErrNotExist) {
		if err := runDirectory([]string{"keygen", "-name", name, "-out", keys}, io.Discard, stderr); err != nil {
			return r, err
		}
	}
	signing, sealingPub, err := publicKeys(keyFile)
	if err != nil {
		return r, err
	}
	r.SigningKey = base64.StdEncoding.EncodeToString(signing)
	r.SealingKey = base64.StdEncoding.EncodeToString(sealingPub)
	ca, err := readSmall(caFile, 64<<10)
	if err != nil {
		return r, err
	}
	if bytes.Contains(ca, []byte("PRIVATE KEY")) {
		return r, errors.New(caFile + " holds a private key: give the certificate, ca.crt")
	}
	r.NebulaCA = string(ca)
	return r, nil
}

// publicKeys reads the public halves from a key file made by keygen.
func publicKeys(path string) (signing ed25519.PublicKey, sealing []byte, err error) {
	_, private, err := readSigningKey(path)
	if err != nil {
		return nil, nil, err
	}
	s, err := readSealingKey(path)
	if err != nil {
		return nil, nil, err
	}
	return private.Public().(ed25519.PublicKey), s.PublicKey().Bytes(), nil
}
