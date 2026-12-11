// Package lanhttps puts the hospital's screens behind HTTPS. Each hospital has
// its own certificate authority. A PC trusts that one authority, and then the
// browser shows no warning for any node of the hospital.
//
// The authority key signs server certificates and nothing else. It lives off
// the nodes: each node gets only its own certificate and key.
package lanhttps

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// validHost accepts plain host names only, so a crafted Host header cannot
// send the browser to another site.
var validHost = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

const (
	caLifetime     = 5 * 365 * 24 * time.Hour
	serverLifetime = 365 * 24 * time.Hour
)

// Pair is a certificate and its private key, both PEM.
type Pair struct{ CertPEM, KeyPEM []byte }

func serial() (*big.Int, error) {
	return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
}

func encode(der []byte, key *ecdsa.PrivateKey) (Pair, error) {
	kd, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return Pair{}, err
	}
	return Pair{
		CertPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		KeyPEM:  pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kd}),
	}, nil
}

// NewCA makes the hospital's own authority. It is limited to this hospital's
// screens: it can sign server certificates and cannot sign another authority.
func NewCA(hospital string, now time.Time) (Pair, error) {
	if hospital == "" {
		return Pair{}, errors.New("lanhttps: hospital name is required")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return Pair{}, err
	}
	sn, err := serial()
	if err != nil {
		return Pair{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          sn,
		Subject:               pkix.Name{CommonName: "Hospital " + hospital + " screens CA"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(caLifetime),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return Pair{}, err
	}
	return encode(der, key)
}

// IssueServer signs a certificate for a node. names are DNS names or IP
// addresses that browsers will use to reach it.
func IssueServer(ca Pair, names []string, now time.Time) (Pair, error) {
	if len(names) == 0 {
		return Pair{}, errors.New("lanhttps: at least one name or address is required")
	}
	caCert, caKey, err := parseCA(ca)
	if err != nil {
		return Pair{}, err
	}
	if now.Before(caCert.NotBefore) || now.After(caCert.NotAfter) {
		return Pair{}, errors.New("lanhttps: the authority has expired or is not valid yet")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return Pair{}, err
	}
	sn, err := serial()
	if err != nil {
		return Pair{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: sn,
		Subject:      pkix.Name{CommonName: names[0]},
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(serverLifetime),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if tmpl.NotAfter.After(caCert.NotAfter) {
		tmpl.NotAfter = caCert.NotAfter // never outlive the authority
	}
	for _, n := range names {
		if ip := net.ParseIP(n); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, n)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
	if err != nil {
		return Pair{}, err
	}
	return encode(der, key)
}

func parseCA(p Pair) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	cb, _ := pem.Decode(p.CertPEM)
	kb, _ := pem.Decode(p.KeyPEM)
	if cb == nil || kb == nil {
		return nil, nil, errors.New("lanhttps: the authority is not valid PEM")
	}
	cert, err := x509.ParseCertificate(cb.Bytes)
	if err != nil || !cert.IsCA {
		return nil, nil, errors.New("lanhttps: not an authority certificate")
	}
	k, err := x509.ParsePKCS8PrivateKey(kb.Bytes)
	key, ok := k.(*ecdsa.PrivateKey)
	if err != nil || !ok {
		return nil, nil, errors.New("lanhttps: the authority key must be ECDSA")
	}
	if !key.PublicKey.Equal(cert.PublicKey) {
		return nil, nil, errors.New("lanhttps: the key is not the authority's")
	}
	return cert, key, nil
}

// TLSConfig loads a node's certificate. TLS 1.2 is the oldest version: old
// ward PCs need it, and TLS 1.0 and 1.1 are broken.
func TLSConfig(certFile, keyFile string) (*tls.Config, error) {
	c, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, err
	}
	return &tls.Config{Certificates: []tls.Certificate{c}, MinVersion: tls.VersionTLS12}, nil
}

// WriteFile writes a file that must not already exist. Keys are 0600.
func WriteFile(path string, data []byte, private bool) error {
	mode := os.FileMode(0o644)
	if private {
		mode = 0o600
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Redirect is the handler for the plain HTTP port. It sends GET and HEAD to
// HTTPS and refuses everything else, so a form is never accepted without TLS.
// httpsPort may be empty for 443.
func Redirect(httpsPort string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "use https", http.StatusForbidden)
			return
		}
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		host = strings.Trim(host, "[]")
		if !validHost.MatchString(host) && net.ParseIP(host) == nil {
			http.Error(w, "bad host", http.StatusBadRequest)
			return
		}
		hostPort := host
		if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
			hostPort = "[" + host + "]"
		}
		if httpsPort != "" && httpsPort != "443" {
			hostPort = net.JoinHostPort(host, httpsPort)
		}
		target := url.URL{Scheme: "https", Host: hostPort, Path: r.URL.Path, RawQuery: r.URL.RawQuery}
		http.Redirect(w, r, target.String(), http.StatusPermanentRedirect)
	})
}

// Secure adds the headers every screen needs. HSTS makes browsers refuse plain
// HTTP for a year. The camera is allowed for this site only, and it works only
// because the page is served over HTTPS.
func Secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Strict-Transport-Security", "max-age=31536000")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		h.Set("Permissions-Policy", "camera=(self), microphone=(), geolocation=()")
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

// SessionCookie builds a login cookie that scripts cannot read, that is sent
// only over HTTPS, and that other sites cannot trigger.
func SessionCookie(name, value string, ttl time.Duration) (*http.Cookie, error) {
	if name == "" || value == "" || ttl <= 0 {
		return nil, fmt.Errorf("lanhttps: cookie needs a name, a value and a lifetime")
	}
	return &http.Cookie{
		Name: name, Value: value, Path: "/",
		MaxAge:   int(ttl.Seconds()),
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	}, nil
}
