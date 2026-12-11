// Package peer is how two hospitals talk: HTTPS inside Nebula, where each side
// proves it holds the signing key the signed list gives that hospital.
//
// Nebula only decides who may connect. Any hospital's authority can issue any
// address, so neither the address nor anything a caller says identifies it.
// The list is read again before every decision: a hospital removed from it is
// cut off at once, and a list that cannot be read means "refused".
package peer

import (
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
}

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
	return &Peer{name, cert, list, log}, nil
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

// Server is the peer port. Serve it with ServeTLS(listener, "", ""), on the
// hospital's Nebula address only.
func (p *Peer) Server() *http.Server {
	base := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{p.cert},
		ClientAuth:   tls.RequireAnyClientCert, // checked against the list below
		NextProtos:   []string{"h2", "http/1.1"},
	}
	config := base.Clone()
	config.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		c := base.Clone()
		from := hello.Conn.RemoteAddr().String()
		// Runs on every connection, resumed ones too.
		c.VerifyConnection = func(state tls.ConnectionState) error {
			_, err := p.identify(state)
			if err != nil {
				p.log.Warn("peer refused", "from", from, "reason", err)
			}
			return err
		}
		return c, nil
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /peer/hello", p.hello)
	return &http.Server{
		Handler:           mux,
		TLSConfig:         config,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       timeout,
		WriteTimeout:      timeout,
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    8 << 10,
		ErrorLog:          slog.NewLogLogger(p.log.Handler(), slog.LevelDebug),
	}
}

func (p *Peer) hello(w http.ResponseWriter, r *http.Request) {
	// Again for each request: an open connection outlives a change of list.
	caller, err := p.identify(*r.TLS)
	if err != nil {
		p.log.Warn("peer refused", "from", r.RemoteAddr, "reason", err)
		http.Error(w, "refused", http.StatusForbidden)
		return
	}
	if claims := r.Header.Get(announced); claims != "" && claims != caller {
		p.log.Warn("peer refused", "from", r.RemoteAddr, "reason", "announced another name", "caller", caller, "claims", claims)
		http.Error(w, "refused", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(Greeting{p.name, Version}); err != nil {
		p.log.Debug("peer hello", "to", caller, "error", err)
	}
}

// Hello asks the hospital called to, at address (host:port), to say who it is.
// Whoever answers must hold that hospital's key.
func (p *Peer) Hello(ctx context.Context, to, address string) (Greeting, error) {
	config := &tls.Config{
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
	transport := &http.Transport{
		TLSClientConfig: config,
		DialContext:     (&net.Dialer{Timeout: timeout}).DialContext,
		Proxy:           nil, // never through a proxy
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport:     transport,
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+address+"/peer/hello", nil)
	if err != nil {
		return Greeting{}, err
	}
	req.Header.Set(announced, p.name)
	resp, err := client.Do(req)
	if err != nil {
		return Greeting{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Greeting{}, fmt.Errorf("hospital %s answered %s", to, resp.Status)
	}
	var got Greeting
	d := json.NewDecoder(io.LimitReader(resp.Body, maxReply))
	d.DisallowUnknownFields()
	if err := d.Decode(&got); err != nil {
		return Greeting{}, fmt.Errorf("hospital %s: %w", to, err)
	}
	if got.Name != to {
		return Greeting{}, fmt.Errorf("hospital %s says it is %q", to, got.Name)
	}
	return got, nil
}
