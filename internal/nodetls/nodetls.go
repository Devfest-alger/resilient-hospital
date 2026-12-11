// Package nodetls connects the nodes of one hospital with mutual TLS. Each
// node has its own key. A node accepts another only if that node's public
// key is pinned in its configuration: there is no certificate authority to
// run or to lose. All cryptography comes from Go's standard library.
package nodetls

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

// Files of a node's identity, inside its data folder. The key never leaves
// the machine and is never committed.
const (
	CertFile = "node.crt"
	KeyFile  = "node.key"
)

// Fingerprint names a public key: "sha256:" and the hex SHA-256 of the
// certificate's SubjectPublicKeyInfo. It stays the same if the certificate
// is renewed with the same key.
func Fingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Generate makes a key and a self-signed certificate in dir, unless both
// already exist. It returns the fingerprint to give to the other nodes, and
// whether a new key was made. It never replaces an existing key.
func Generate(dir, name string) (fingerprint string, created bool, err error) {
	certPath, keyPath := filepath.Join(dir, CertFile), filepath.Join(dir, KeyFile)
	_, certErr := os.Stat(certPath)
	_, keyErr := os.Stat(keyPath)
	switch {
	case certErr == nil && keyErr == nil:
		cert, err := Load(dir)
		if err != nil {
			return "", false, err
		}
		return Fingerprint(cert.Leaf), false, nil
	case !errors.Is(certErr, fs.ErrNotExist) || !errors.Is(keyErr, fs.ErrNotExist):
		return "", false, fmt.Errorf("only part of the key pair is in %s: restore both files, or remove both to make a new identity", dir)
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", false, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return "", false, err
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return "", false, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", false, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", false, err
	}
	if err := writeNew(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return "", false, err
	}
	if err := writeNew(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return "", false, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return "", false, err
	}
	return Fingerprint(cert), true, nil
}

// writeNew writes a file that must not exist yet, and flushes it to disk.
func writeNew(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Load reads the node's key pair from dir.
func Load(dir string) (tls.Certificate, error) {
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, CertFile), filepath.Join(dir, KeyFile))
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("read this node's key (make it with \"hospital keygen\"): %w", err)
	}
	if cert.Leaf == nil {
		if cert.Leaf, err = x509.ParseCertificate(cert.Certificate[0]); err != nil {
			return tls.Certificate{}, err
		}
	}
	return cert, nil
}

// ServerConfig accepts a client only if its key is one of the pinned
// fingerprints in names (fingerprint → sibling name).
func ServerConfig(own tls.Certificate, names map[string]string) *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{own},
		MinVersion:   tls.VersionTLS13,
		// The chain is not checked against an authority: the pin replaces it.
		ClientAuth:       tls.RequireAnyClientCert,
		VerifyConnection: pinned(func(fp string) bool { _, ok := names[fp]; return ok }),
	}
}

// ClientConfig accepts a server only if its key has the fingerprint want.
func ClientConfig(own tls.Certificate, want string) *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{own},
		MinVersion:   tls.VersionTLS13,
		// There is no authority and no host name to check: VerifyConnection
		// checks the pinned key instead, on every connection, resumed or not.
		InsecureSkipVerify: true, //nolint:gosec // replaced by the pin below
		VerifyConnection:   pinned(func(fp string) bool { return fp == want }),
	}
}

// pinned refuses a connection unless the peer's key is allowed. The TLS
// handshake has already proved that the peer holds that key's private half.
func pinned(allowed func(fingerprint string) bool) func(tls.ConnectionState) error {
	return func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 {
			return errors.New("the other node sent no certificate")
		}
		if fp := Fingerprint(cs.PeerCertificates[0]); !allowed(fp) {
			return fmt.Errorf("unknown node key %s", fp)
		}
		return nil
	}
}

// PeerName returns the sibling name of the other side of a connection, from
// its pinned key. ok is false when it is unknown: deny.
func PeerName(cs *tls.ConnectionState, names map[string]string) (name string, ok bool) {
	if cs == nil || len(cs.PeerCertificates) == 0 {
		return "", false
	}
	name, ok = names[Fingerprint(cs.PeerCertificates[0])]
	return name, ok
}
