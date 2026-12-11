// Command stranger is the attack of issue #22, for check.sh: it runs on a
// machine that holds a valid Nebula certificate, and calls a hospital's peer
// port with a key the signed list does not hold. It prints "refused" or
// "accepted", and claims to be the hospital whose machine it runs on.
//
//	stranger <host:port> <claimed name>
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net/http"
	"os"
	"time"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: stranger <host:port> <claimed name>")
		os.Exit(2)
	}
	cert, err := stranger(os.Args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	client := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{cert},
			// The attacker does not care who answers.
			InsecureSkipVerify: true,
		}},
	}
	req, err := http.NewRequest(http.MethodGet, "https://"+os.Args[1]+"/peer/hello", nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	req.Header.Set("Hospital-Name", os.Args[2])
	resp, err := client.Do(req)
	if err != nil {
		fmt.Println("refused:", err)
		return
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Println("refused:", resp.Status)
		return
	}
	fmt.Println("accepted")
}

// stranger makes a new key and a certificate that names the claimed hospital.
func stranger(name string) (tls.Certificate, error) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, pub, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}
