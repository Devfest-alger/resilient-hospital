package node

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
	"github.com/Devfest-alger/resilient-hospital/internal/nodetls"
)

// cluster is hospital A with real nodes, which can be stopped and started
// again from the same folder and address.
type cluster struct {
	t       *testing.T
	cfgs    map[string]*config.Config
	addrs   map[string]string
	held    map[string]net.Listener // ports of nodes not started yet
	nodes   map[string]*Node
	running map[string]func()
}

func newCluster(t *testing.T, names ...string) *cluster {
	t.Helper()
	c := &cluster{t, map[string]*config.Config{}, map[string]string{}, map[string]net.Listener{}, map[string]*Node{}, map[string]func(){}}
	prints := map[string]string{}
	for _, n := range names {
		dir := filepath.Join(t.TempDir(), n)
		fp, _, err := nodetls.Generate(dir, n)
		if err != nil {
			t.Fatal(err)
		}
		prints[n] = fp
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		// Kept open until the node starts: a port released here can be taken
		// by another connection before it is asked for again.
		c.addrs[n], c.held[n] = ln.Addr().String(), ln
		c.cfgs[n] = &config.Config{Hospital: "A", Data: dir, Siblings: map[string]config.Sibling{}}
		if n == "gateway" {
			c.cfgs[n].Gateway = true
		} else {
			c.cfgs[n].Departments = []string{n}
		}
	}
	for _, n := range names {
		for _, o := range names {
			if o != n {
				c.cfgs[n].Siblings[o] = config.Sibling{URL: "https://" + c.addrs[o], Fingerprint: prints[o]}
			}
		}
	}
	for _, n := range names {
		c.start(n)
	}
	return c
}

func (c *cluster) start(name string) {
	c.t.Helper()
	ln := c.held[name]
	delete(c.held, name)
	if ln == nil {
		ln = c.listen(name)
	}
	ctx, cancel := context.WithCancel(context.Background())
	node, err := Open(ctx, c.cfgs[name], nil, Options{Every: 10 * time.Millisecond, MaxWait: 50 * time.Millisecond})
	if err != nil {
		c.t.Fatal(err)
	}
	h, tc := node.NodePort()
	srv := &http.Server{Handler: h}
	go srv.Serve(tls.NewListener(ln, tc))
	done := make(chan struct{})
	go func() { defer close(done); node.Run(ctx) }()
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			cancel()
			srv.Close()
			<-done
			node.Close()
		}
	}
	c.t.Cleanup(stop)
	c.nodes[name], c.running[name] = node, stop
}

// listen takes a stopped node's port again, waiting if something holds it for
// a moment.
func (c *cluster) listen(name string) net.Listener {
	c.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		ln, err := net.Listen("tcp", c.addrs[name])
		if err == nil {
			return ln
		}
		if !errors.Is(err, syscall.EADDRINUSE) || time.Now().After(deadline) {
			c.t.Fatal(err)
		}
	}
}

func (c *cluster) stop(name string) { c.running[name]() }

// eventually waits until ok holds.
func (c *cluster) eventually(what string, ok func() bool) {
	c.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			c.t.Fatal(what)
		}
	}
}

func age(n int) *int { return &n }

// A port can be taken for a moment while its node is stopped, by another
// test's outgoing connection. The restart waits for it.
func TestARestartWaitsForAPortTakenForAMoment(t *testing.T) {
	c := newCluster(t, "gateway", "maternity")
	c.stop("maternity")
	thief, err := net.Listen("tcp", c.addrs["maternity"])
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(200*time.Millisecond, func() { thief.Close() })
	c.start("maternity")
}

// Done when: admission stopped, maternity opens a provisional patient. When
// admission is back and confirms her, the mark disappears in maternity.
func TestProvisionalPatientWhileAdmissionIsDown(t *testing.T) {
	c := newCluster(t, "gateway", "admission", "maternity", "pharmacy")
	ctx := context.Background()
	c.stop("admission")

	p, err := c.nodes["maternity"].Hospital.Provisional(ctx, "midwife-1", hospital.Identity{Sex: "F", ApproxAge: age(27)})
	if err != nil {
		t.Fatalf("maternity alone: %v", err)
	}
	c.eventually("the pharmacy never saw the provisional patient", func() bool {
		d, err := c.nodes["pharmacy"].Hospital.Get(ctx, p.ID)
		return err == nil && !d.Confirmed
	})

	c.start("admission")
	c.eventually("admission never received her", func() bool {
		_, err := c.nodes["admission"].Hospital.Get(ctx, p.ID)
		return err == nil
	})
	if _, err := c.nodes["admission"].Hospital.Confirm(ctx, "clerk-1", p.ID,
		hospital.Identity{NameFR: "Amina Benali", Sex: "F", BirthDate: "1998-03-14"}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"maternity", "pharmacy"} {
		c.eventually(n+" still shows the identity as not confirmed", func() bool {
			d, err := c.nodes[n].Hospital.Get(ctx, p.ID)
			return err == nil && d.Confirmed && d.NameFR == "Amina Benali"
		})
	}
}

// Done when: two registrations during an outage show as a possible
// duplicate, and nothing merges.
func TestTwoRegistrationsDuringAnOutage(t *testing.T) {
	c := newCluster(t, "gateway", "admission", "maternity")
	ctx := context.Background()
	c.stop("maternity")
	a, err := c.nodes["admission"].Hospital.Register(ctx, "clerk-1",
		hospital.Identity{NameFR: "Amina Benali", Sex: "F", BirthDate: "1998-03-14"})
	if err != nil {
		t.Fatal(err)
	}
	c.stop("admission")
	c.start("maternity")
	m, err := c.nodes["maternity"].Hospital.Provisional(ctx, "midwife-1",
		hospital.Identity{NameFR: "Amina BENALI", Sex: "F", ApproxAge: age(28)})
	if err != nil {
		t.Fatal(err)
	}
	c.start("admission")
	for _, n := range []string{"admission", "maternity"} {
		c.eventually(n+" does not show the possible duplicate", func() bool {
			d, err := c.nodes[n].Hospital.Get(ctx, m.ID)
			return err == nil && len(d.Duplicates) == 1 && d.Duplicates[0].ID == a.ID
		})
		d, _ := c.nodes[n].Hospital.Get(ctx, a.ID)
		if len(d.Linked) != 0 {
			t.Errorf("%s: the records were linked by themselves", n)
		}
		var count int
		if err := c.nodes[n].DB.QueryRow(`SELECT COUNT(*) FROM patients`).Scan(&count); err != nil || count != 2 {
			t.Errorf("%s: %d patients, %v", n, count, err)
		}
	}
}
