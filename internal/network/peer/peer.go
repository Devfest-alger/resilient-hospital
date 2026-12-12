// Package peer is how two hospitals talk: HTTPS inside Nebula, where each side
// proves it holds the signing key the signed list gives that hospital.
//
// Nebula only decides who may connect. Any hospital's authority can issue any
// address, so neither the address nor anything a caller says identifies it.
// The list is read again before every decision: a hospital removed from it is
// cut off at once, and a list that cannot be read means "refused".
package peer

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
)

const (
	// Port is the one the Nebula firewall opens to hospitals.
	Port = "8443"
	// Version of the exchange between hospitals.
	Version = 1

	// announced carries the caller's own claim of its name. It is never
	// believed, only compared with the name its key gives.
	announced = "Hospital-Name"
	maxReply  = 4 << 10
	timeout   = 10 * time.Second
)

// Greeting is what GET /peer/hello answers.
type Greeting struct {
	Name    string `json:"name"`
	Version int    `json:"version"`
}

// Peer is this hospital's side of the exchange.
type Peer struct {
	name string
	cert tls.Certificate
	list func() (*directory.List, error)
	log  *slog.Logger

	routes    map[string]Handler
	protocols map[string]func(conn net.Conn, caller string)
	quota     *quota
	holds     *holds
	opened    *quota

	// cut, for the demo's test page only: every exchange with another
	// hospital fails, as if the network were cut (#24). Its own command still
	// reaches it.
	cut atomic.Bool
}

// ErrCut is the answer while the network is cut on purpose.
var ErrCut = errors.New("peer: the network with other hospitals is cut (test switch)")

// Cut drops, or lets through again, all traffic with other hospitals. It only
// simulates a cut: stopping Nebula is the real one.
func (p *Peer) Cut(on bool) {
	if p.cut.Swap(on) != on {
		p.log.Warn("network with other hospitals", "cut", on)
	}
}

// IsCut reports whether the network is cut on purpose.
func (p *Peer) IsCut() bool { return p.cut.Load() }

func (p *Peer) blocked(other string) bool { return other != p.name && p.cut.Load() }

// Handler answers a request from the hospital called caller.
type Handler func(w http.ResponseWriter, r *http.Request, caller string)

// New refuses a key that the list does not give to name. list reads the
// accepted list anew.
func New(name string, key ed25519.PrivateKey, list func() (*directory.List, error), log *slog.Logger) (*Peer, error) {
	l, err := list()
	if err != nil {
		return nil, fmt.Errorf("signed list: %w", err)
	}
	m, ok := l.HospitalByKey(key.Public().(ed25519.PublicKey))
	if !ok || m.Name != name {
		return nil, fmt.Errorf("the signed list does not give this key to hospital %s", name)
	}
	cert, err := certificate(name, key)
	if err != nil {
		return nil, err
	}
	p := &Peer{name: name, cert: cert, list: list, log: log,
		routes: map[string]Handler{}, protocols: map[string]func(net.Conn, string){},
		quota: newQuota(RequestsPerHour), holds: newHolds(ConnectionsPerHospital), opened: newQuota(NewConnectionsPerHour)}
	p.Handle("GET /peer/hello", p.hello)
	return p, nil
}

// certificate only carries the public key into TLS. Nothing in it is trusted:
// the name and dates are never read by the other side.
func certificate(name string, key ed25519.PrivateKey) (tls.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return tls.Certificate{}, err
	}
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    time.Unix(0, 0),
		NotAfter:     time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// identify names the listed hospital that holds the other side's key. TLS has
// already checked that it holds the private half.
func (p *Peer) identify(state tls.ConnectionState) (string, error) {
	if len(state.PeerCertificates) == 0 {
		return "", errors.New("no certificate")
	}
	key, ok := state.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok {
		return "", errors.New("not an Ed25519 key")
	}
	l, err := p.list()
	if err != nil {
		return "", fmt.Errorf("signed list: %w", err)
	}
	m, ok := l.HospitalByKey(key)
	if !ok {
		return "", errors.New("the key belongs to no hospital in the signed list")
	}
	return m.Name, nil
}

// Handle adds a route to the peer port. Call it before Server.
func (p *Peer) Handle(pattern string, h Handler) { p.routes[pattern] = h }

// LimitRequests sets how many requests one hospital may make to this peer
// port in an hour. Call it before Server. The default is RequestsPerHour.
func (p *Peer) LimitRequests(perHour int) { p.quota = newQuota(perHour) }

// LimitConnections sets how many connections of a protocol one hospital may
// hold open at once, and open in an hour. Call it before Server. The defaults
// are ConnectionsPerHospital and NewConnectionsPerHour.
func (p *Peer) LimitConnections(open, perHour int) {
	p.holds, p.opened = newHolds(open), newQuota(perHour)
}

// HandleProtocol gives connections that ask for protocol to h, which owns the
// connection until it returns. Call it before Server.
func (p *Peer) HandleProtocol(protocol string, h func(conn net.Conn, caller string)) {
	p.protocols[protocol] = h
}

// Server is the peer port. Serve it with ServeTLS(listener, "", ""), on the
// hospital's Nebula address only.
func (p *Peer) Server() *http.Server {
	base := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{p.cert},
		ClientAuth:   tls.RequireAnyClientCert, // checked against the list below
		NextProtos:   []string{"http/1.1"},
	}
	protocols := map[string]func(*http.Server, *tls.Conn, http.Handler){}
	for name, h := range p.protocols {
		base.NextProtos = append(base.NextProtos, name)
		protocols[name] = func(_ *http.Server, conn *tls.Conn, _ http.Handler) {
			caller, err := p.identify(conn.ConnectionState())
			if err == nil && p.blocked(caller) {
				err = ErrCut
			}
			if err != nil {
				p.log.Warn("peer refused", "from", conn.RemoteAddr(), "reason", err)
				return
			}
			leave, ok := p.admit(conn, caller)
			if !ok {
				return
			}
			defer leave()
			h(p.watch(conn, caller), caller)
		}
	}
	config := base.Clone()
	config.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		c := base.Clone()
		from := hello.Conn.RemoteAddr().String()
		// Runs on every connection, resumed ones too.
		c.VerifyConnection = func(state tls.ConnectionState) error {
			caller, err := p.identify(state)
			if err == nil && p.blocked(caller) {
				return ErrCut
			}
			if err != nil {
				p.log.Warn("peer refused", "from", from, "reason", err)
			}
			return err
		}
		return c, nil
	}
	mux := http.NewServeMux()
	for pattern, h := range p.routes {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			caller, ok := p.caller(w, r)
			if ok && p.blocked(caller) {
				http.Error(w, "cut", http.StatusServiceUnavailable)
				return
			}
			if ok && p.allowed(w, caller) {
				h(w, r, caller)
			}
		})
	}
	return &http.Server{
		Handler:           mux,
		TLSConfig:         config,
		TLSNextProto:      protocols,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       timeout,
		WriteTimeout:      timeout,
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    8 << 10,
		ErrorLog:          slog.NewLogLogger(p.log.Handler(), slog.LevelDebug),
	}
}

// allowed counts a request against the hospital's hour. Above the limit it is
// refused with "429 Too Many Requests", which a sender tries again later.
func (p *Peer) allowed(w http.ResponseWriter, caller string) bool {
	v := p.quota.ask(caller)
	if v.ok {
		return true
	}
	if v.log {
		p.log.Warn("peer refused", "from", caller, "reason", "too many requests",
			"limit", p.quota.limit, "refused", v.refused, "wait", v.wait.Round(time.Second))
	}
	w.Header().Set("Retry-After", v.retryAfter())
	http.Error(w, "too many requests", http.StatusTooManyRequests)
	return false
}

// caller identifies who sent a request, or refuses it.
func (p *Peer) caller(w http.ResponseWriter, r *http.Request) (string, bool) {
	// Again for each request: an open connection outlives a change of list.
	caller, err := p.identify(*r.TLS)
	if err != nil {
		p.log.Warn("peer refused", "from", r.RemoteAddr, "reason", err)
		http.Error(w, "refused", http.StatusForbidden)
		return "", false
	}
	if claims := r.Header.Get(announced); claims != "" && claims != caller {
		p.log.Warn("peer refused", "from", r.RemoteAddr, "reason", "announced another name", "caller", caller, "claims", claims)
		http.Error(w, "refused", http.StatusForbidden)
		return "", false
	}
	return caller, true
}

func (p *Peer) hello(w http.ResponseWriter, _ *http.Request, caller string) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(Greeting{p.name, Version}); err != nil {
		p.log.Debug("peer hello", "to", caller, "error", err)
	}
}

// expect is the TLS for calling the hospital called to. Whoever answers must
// hold that hospital's key.
func (p *Peer) expect(to string) *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{p.cert},
		// No authority and no host name: the key alone is checked, below.
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			name, err := p.identify(state)
			if err == nil && name != to {
				err = fmt.Errorf("%s answered", name)
			}
			if err != nil {
				return fmt.Errorf("not hospital %s: %w", to, err)
			}
			return nil
		},
	}
}

// Dial opens a connection to the hospital called to, at address (host:port),
// for a protocol its peer port was given with HandleProtocol.
func (p *Peer) Dial(ctx context.Context, to, address, protocol string) (net.Conn, error) {
	if p.blocked(to) {
		return nil, ErrCut
	}
	config := p.expect(to)
	config.NextProtos = []string{protocol}
	raw, err := (&tls.Dialer{Config: config}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	conn := raw.(*tls.Conn)
	if got := conn.ConnectionState().NegotiatedProtocol; got != protocol {
		conn.Close()
		return nil, fmt.Errorf("hospital %s does not speak %s", to, protocol)
	}
	return p.watch(conn, to), nil
}

// watch closes a long connection once the list no longer gives its key to the
// same hospital. It looks at most once a second, when something moves.
func (p *Peer) watch(conn *tls.Conn, name string) net.Conn {
	state := conn.ConnectionState()
	return &watched{Conn: conn, seen: time.Now(), check: func() error {
		now, err := p.identify(state)
		if err == nil && now != name {
			err = fmt.Errorf("the key is now %s's, not %s's", now, name)
		}
		if err == nil && p.blocked(name) {
			err = ErrCut
		}
		if err != nil {
			p.log.Warn("peer cut off", "hospital", name, "reason", err)
		}
		return err
	}}
}

type watched struct {
	net.Conn
	check func() error
	mu    sync.Mutex
	seen  time.Time
}

func (w *watched) allowed() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if time.Since(w.seen) < time.Second {
		return nil
	}
	if err := w.check(); err != nil {
		w.Conn.Close()
		return err
	}
	w.seen = time.Now()
	return nil
}

func (w *watched) Read(b []byte) (int, error) {
	n, err := w.Conn.Read(b)
	if bad := w.allowed(); bad != nil {
		return 0, bad // after the wait: what arrived is not handed over
	}
	return n, err
}

func (w *watched) Write(b []byte) (int, error) {
	if err := w.allowed(); err != nil {
		return 0, err
	}
	return w.Conn.Write(b)
}

// StatusError is an answer other than 200.
type StatusError struct {
	Hospital string
	Code     int
	Status   string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("hospital %s answered %s", e.Hospital, e.Status)
}

// Call sends one request to the hospital called to, at address (host:port),
// and returns at most max bytes of its answer.
func (p *Peer) Call(ctx context.Context, to, address, method, path string, body []byte, max int64) ([]byte, error) {
	if p.blocked(to) {
		return nil, ErrCut
	}
	transport := &http.Transport{
		TLSClientConfig: p.expect(to),
		DialContext:     (&net.Dialer{Timeout: timeout}).DialContext,
		Proxy:           nil, // never through a proxy
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport:     transport,
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://"+address+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set(announced, p.name)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &StatusError{to, resp.StatusCode, resp.Status}
	}
	got, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(got)) > max {
		return nil, fmt.Errorf("hospital %s: the answer is too long", to)
	}
	return got, nil
}

// Hello asks the hospital called to, at address (host:port), to say who it is.
func (p *Peer) Hello(ctx context.Context, to, address string) (Greeting, error) {
	raw, err := p.Call(ctx, to, address, http.MethodGet, "/peer/hello", nil, maxReply)
	if err != nil {
		return Greeting{}, err
	}
	var got Greeting
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&got); err != nil {
		return Greeting{}, fmt.Errorf("hospital %s: %w", to, err)
	}
	if got.Name != to {
		return Greeting{}, fmt.Errorf("hospital %s says it is %q", to, got.Name)
	}
	return got, nil
}
