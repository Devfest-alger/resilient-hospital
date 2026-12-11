package feed

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/store"
)

// snapshot copies n's database as a backup would, and opens the copy as
// the same node on a new machine.
func snapshot(t *testing.T, n *tnode) *tnode {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), store.File)
	if _, err := n.db.ExecContext(ctx, `VACUUM INTO ?`, path); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	m := *n
	m.db = db
	return &m
}

// restore gives a snapshot its new life, as "hospital backup restore" does.
func restore(t *testing.T, n *tnode) *tnode {
	t.Helper()
	ctx := context.Background()
	source, err := NewLife(ctx, n.db)
	if err != nil {
		t.Fatal(err)
	}
	log, err := OpenLog(ctx, n.db, "A", n.name, nil)
	if err != nil {
		t.Fatal(err)
	}
	if log.Source() != source {
		t.Fatalf("opened as %s, want %s", log.Source(), source)
	}
	n.log = log
	return n
}

func TestNewLifeServesOnlyItsOwnEvents(t *testing.T) {
	ctx := context.Background()
	m := newNode(t, "maternity")
	m.write(t, 3, "pharmacy")
	old := m.log.Source()
	m = restore(t, m)
	if m.log.Source() == old {
		t.Fatal("the life number did not change")
	}
	if got, _ := m.log.Events(ctx, 0, 10); len(got) != 0 {
		t.Fatalf("the new life serves %d events of the old one", len(got))
	}
	fresh := m.write(t, 1, "pharmacy")
	if fresh[0].Seq != 4 {
		t.Fatalf("first seq of the new life = %d, want 4: numbers never go back", fresh[0].Seq)
	}
	page, err := m.log.Page(ctx, "pharmacy", 0, 10)
	if err != nil || len(page.Events) != 1 || page.Events[0].ID != fresh[0].ID {
		t.Fatalf("page = %+v, %v; want only the new event", page, err)
	}
	// Opening again keeps the same life and the same start.
	again, err := OpenLog(ctx, m.db, "A", "maternity", nil)
	if err != nil || again.Source() != m.log.Source() || again.first != 4 {
		t.Fatalf("reopen: %v first %d, %v", again, again.first, err)
	}
}

// A sibling that read the old life goes on reading the new one, with no
// error and no event twice.
func TestRestoredSiblingIsReadOnce(t *testing.T) {
	maternity, pharmacy := newNode(t, "maternity"), newNode(t, "pharmacy")
	before := maternity.write(t, 3, "pharmacy")
	backup := snapshot(t, maternity)
	after := maternity.write(t, 2, "pharmacy") // saved after the backup
	net := newProxy(t, serve(t, maternity, 0, false, pharmacy).Listener.Addr().String())
	r := newReader(pharmacy, sibling(pharmacy, maternity, net.url()))
	var seen applied
	r.Apply = seen.apply
	pullAll(t, r, r.Siblings[0])

	// The maternity's disk is lost; it is restored from the backup.
	restored := restore(t, backup)
	fresh := restored.write(t, 1, "pharmacy")
	net.setTarget(serve(t, restored, 0, false, pharmacy).Listener.Addr().String())
	pullAll(t, r, r.Siblings[0])

	want := append(append(append([]Event{}, before...), after...), fresh...)
	sameEvents(t, received(t, pharmacy), want)
	if got := seen.get(); len(got) != len(want) {
		t.Fatalf("applied %d events, want %d", len(got), len(want))
	}
}

// After a restore, the department recovers from the gateway only what it
// wrote after the backup: what it already holds is not applied twice.
func TestRestoreRecoversOnlyWhatIsMissing(t *testing.T) {
	ctx := context.Background()
	gateway, maternity := newNode(t, "gateway"), newNode(t, "maternity")
	maternity.write(t, 3, "laboratory")
	backup := snapshot(t, maternity)
	lost := maternity.write(t, 2, "laboratory")

	g := newReader(gateway, sibling(gateway, maternity, serve(t, maternity, 0, false, gateway).URL))
	pullAll(t, g, g.Siblings[0])

	restored := restore(t, backup)
	copies := serve(t, gateway, 0, true, restored)
	r := newReader(restored)
	var seen applied
	r.Apply = seen.apply
	for {
		more, err := r.RestoreOnce(ctx, sibling(restored, gateway, copies.URL))
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			break
		}
	}
	sameEvents(t, received(t, restored), lost)
	if got := seen.get(); len(got) != 2 {
		t.Fatalf("applied %d events, want only the 2 written after the backup", len(got))
	}
}

func TestNewLifeOnTheGatewayNeedsNoRebuild(t *testing.T) {
	g := newNode(t, "gateway")
	g = restore(t, g)
	var v string
	if err := g.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, restoreKey).Scan(&v); err == nil {
		t.Fatal("a restored gateway waits for a copy from itself")
	}
}
