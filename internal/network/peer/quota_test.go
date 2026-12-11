package peer

import (
	"crypto/ed25519"
	"crypto/tls"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// clock is a time the test moves.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) move(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// limited is B's peer port, which lets each hospital make n requests an hour.
func limited(t *testing.T, n int, log *logs) (address string, c *clock) {
	t.Helper()
	p := node(t, "B", &book{list: list(t, "A", "B", "C")}, log)
	p.LimitRequests(n)
	c = &clock{t: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)}
	p.quota.now = c.now
	return serve(t, p), c
}

// hello is one request from the hospital that holds signer.
func hello(t *testing.T, address string, signer ed25519.PrivateKey) *http.Response {
	t.Helper()
	cert, err := certificate("anyone", signer)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		InsecureSkipVerify: true, MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}}}}
	defer client.CloseIdleConnections()
	resp, err := client.Get("https://" + address + "/peer/hello")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

// A hospital that asks too often is refused and logged, and the others are
// not affected.
func TestRequestsAboveTheHourlyLimitAreRefusedAndLogged(t *testing.T) {
	var log logs
	address, c := limited(t, 5, &log)

	for i := 1; i <= 5; i++ {
		if got := hello(t, address, key("A")).StatusCode; got != http.StatusOK {
			t.Fatalf("request %d of A: %d, want 200", i, got)
		}
	}
	refused := hello(t, address, key("A"))
	if refused.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("request 6 of A: %d, want 429", refused.StatusCode)
	}
	if refused.Header.Get("Retry-After") != "3601" {
		t.Errorf("Retry-After %q, want 3601: an hour from the first request, and a second", refused.Header.Get("Retry-After"))
	}
	if out := log.String(); !strings.Contains(out, "too many requests") || !strings.Contains(out, "from=A") {
		t.Errorf("the refusal is not logged with the hospital's name: %q", out)
	}

	// Another hospital has its own hour.
	if got := hello(t, address, key("C")).StatusCode; got != http.StatusOK {
		t.Errorf("C was refused because A asked too often: %d", got)
	}

	// The hour moves on: the first requests are forgotten.
	c.move(time.Hour + time.Second)
	if got := hello(t, address, key("A")).StatusCode; got != http.StatusOK {
		t.Errorf("A is still refused an hour later: %d", got)
	}
}

// A hospital cannot get a new budget by asking in another way: the key names
// it, whatever it announces.
func TestTheLimitFollowsTheKeyNotTheName(t *testing.T) {
	var log logs
	address, _ := limited(t, 2, &log)
	for i := 0; i < 2; i++ {
		hello(t, address, key("A"))
	}
	if status, err := call(t, address, key("A"), "A", 0); err != nil || status != http.StatusTooManyRequests {
		t.Fatalf("A with its own name: %d, %v", status, err)
	}
	// Announcing C is refused as a lie, and C's budget stays whole.
	if status, _ := call(t, address, key("A"), "C", 0); status != http.StatusForbidden {
		t.Errorf("A announcing C: %d, want 403", status)
	}
	if got := hello(t, address, key("C")).StatusCode; got != http.StatusOK {
		t.Errorf("C lost its budget to A's lie: %d", got)
	}
}

// A flood cannot fill the disk with log lines, and refused requests do not
// extend the wait.
func TestAFloodIsLoggedOncePerMinute(t *testing.T) {
	var log logs
	address, c := limited(t, 1, &log)
	hello(t, address, key("A"))
	for i := 0; i < 60; i++ {
		if got := hello(t, address, key("A")).StatusCode; got != http.StatusTooManyRequests {
			t.Fatalf("flood request %d: %d", i, got)
		}
	}
	if n := strings.Count(log.String(), "too many requests"); n != 1 {
		t.Fatalf("%d log lines for one flood, want 1", n)
	}

	c.move(time.Minute)
	hello(t, address, key("A"))
	out := log.String()
	if n := strings.Count(out, "too many requests"); n != 2 || !strings.Contains(out, "refused=60") {
		t.Fatalf("after a minute: %d lines, want 2 and the number refused (60) in the second: %q", n, out)
	}

	// The refused requests did not extend the hour: one more refused at the
	// 59th minute still leaves A free once the hour of its first request ends.
	c.move(58 * time.Minute)
	if got := hello(t, address, key("A")).StatusCode; got != http.StatusTooManyRequests {
		t.Fatalf("A at minute 59: %d, want 429", got)
	}
	c.move(3 * time.Minute)
	if got := hello(t, address, key("A")).StatusCode; got != http.StatusOK {
		t.Errorf("the flood extended the wait: %d", got)
	}
}
