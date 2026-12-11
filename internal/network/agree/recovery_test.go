package agree

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hashicorp/raft"
	raftboltdb "github.com/hashicorp/raft-boltdb/v2"
)

// started writes what a hospital keeps once it has started Raft, before any
// other hospital has: the first list of voters, and nothing agreed.
func (n *net3) started(h string) {
	n.t.Helper()
	dir := filepath.Join(n.dirs[h], Folder)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		n.t.Fatal(err)
	}
	bolt, err := raftboltdb.NewBoltStore(filepath.Join(dir, "raft.db"))
	if err != nil {
		n.t.Fatal(err)
	}
	defer bolt.Close()
	snaps, err := raft.NewFileSnapshotStore(dir, 2, os.Stderr)
	if err != nil {
		n.t.Fatal(err)
	}
	config := raft.DefaultConfig()
	config.LocalID = raft.ServerID(h)
	var c raft.Configuration
	for _, v := range []string{"A", "B", "C"} {
		c.Servers = append(c.Servers, raft.Server{ID: raft.ServerID(v), Address: raft.ServerAddress(v)})
	}
	_, transport := raft.NewInmemTransport(raft.ServerAddress(h))
	if err := raft.BootstrapCluster(config, bolt, bolt, snaps, transport, c); err != nil {
		n.t.Fatal(err)
	}
}

// Done when: A started Raft, then restarted before B and C had. All three
// still start and agree, with no reset by hand.
func TestAPartialFirstStart(t *testing.T) {
	n := hospitals(t, quick)
	n.started("A")
	n.start("A")
	time.Sleep(time.Second) // A tries elections alone: its term grows
	n.start("B")
	n.start("C")
	n.agree("B", "one")
	n.same([]string{"one"}, "A", "B", "C")
	for h, a := range n.up {
		if a.recovering.Load() {
			t.Errorf("%s thinks it lost its disk", h)
		}
	}
}

// Done when: a hospital that lost its disk stays unable to vote while it is
// behind what was agreed, however long, and votes again once it has it all.
func TestNoVoteWhileBehind(t *testing.T) {
	n := hospitals(t, quick, "A", "B", "C")
	var want []string
	for i := range 5 {
		want = append(want, fmt.Sprintf("invented %d", i))
		n.agree("A", want[i])
	}
	n.stop("C")
	n.loseDisk("C")
	held := make(chan struct{})
	n.mu.Lock()
	n.hold["C"] = held
	n.mu.Unlock()
	n.start("C")
	c := n.up["C"]
	n.until("C knows how far it must catch up", func() bool {
		r := c.running.Load()
		saved, _ := c.entries.saved(t.Context())
		return r != nil && r.LastIndex() >= 5 && saved == 0
	})
	// Held well past what catching up usually takes.
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if !c.recovering.Load() {
			t.Fatal("C votes again while it is behind")
		}
	}
	// It refuses to vote: with the leader stopped, the last one and C choose
	// nobody.
	first := n.ready()
	if first == "C" {
		t.Fatal("C leads")
	}
	n.stop(first)
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if h := n.leader(); h != "" {
			t.Fatalf("%s leads while C is behind", h)
		}
	}
	close(held)
	n.start(first)
	n.same(want, "A", "B", "C")
	n.until("C votes again", func() bool { return !c.recovering.Load() })
}
