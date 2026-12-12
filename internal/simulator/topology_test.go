package simulator

import (
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

var demoCompose = []string{"../../demo/hospital-a/compose.yaml", "../../demo/network/compose.yaml"}

func demoTopology(t *testing.T) *Topology {
	t.Helper()
	topo, err := LoadTopology(demoCompose)
	if err != nil {
		t.Fatalf("LoadTopology: %v", err)
	}
	return topo
}

// The allow-list is the demo's own Podman setup, read from demo/.
func TestTopologyReadsTheDemo(t *testing.T) {
	topo := demoTopology(t)
	if got := topo.Names(); !slices.Equal(got, []string{"A", "B", "C"}) {
		t.Fatalf("hospitals %v, want A B C", got)
	}
	a := topo.Hospitals["A"]
	want := []string{"admission", "gateway", "laboratory", "maternity", "pharmacy", "radiology", "surgery"}
	if got := a.NodeNames(); !slices.Equal(got, want) {
		t.Fatalf("A's nodes %v, want %v", got, want)
	}
	if b := topo.Hospitals["B"].NodeNames(); !slices.Equal(b, []string{"gateway"}) {
		t.Fatalf("B's nodes %v, want gateway only", b)
	}
	gw := a.Nodes["gateway"]
	if gw.Container != "hospitals-a-gateway" || gw.Config != "/etc/hospital/config.yaml" {
		t.Errorf("A's gateway %+v", gw)
	}
	if a.Nebula != "hospitals-a-nebula" {
		t.Errorf("A's Nebula %q", a.Nebula)
	}
	if a.Underlay != netip.MustParseAddr("10.89.44.11") || topo.Hospitals["C"].Underlay != netip.MustParseAddr("10.89.44.13") {
		t.Errorf("underlay addresses %v %v", a.Underlay, topo.Hospitals["C"].Underlay)
	}
	if a.Internal != netip.MustParsePrefix("10.89.45.0/24") {
		t.Errorf("A's own network %v", a.Internal)
	}
	if !slices.Contains(a.Volumes, "hospital-a-maternity") || !slices.Contains(topo.Hospitals["B"].Volumes, "hospital-b-gateway") {
		t.Errorf("volumes A %v B %v", a.Volumes, topo.Hospitals["B"].Volumes)
	}
	if slices.Contains(a.Volumes, "hospital-b-gateway") {
		t.Error("A would delete B's volume")
	}
	if topo.HelperImage != "localhost/nebula-perimeter:1.12.0" {
		t.Errorf("helper image %q", topo.HelperImage)
	}
}

// A compose file with a hostile service or volume name is refused, so such a
// name can never reach a podman command.
func TestTopologyRefusesHostileNames(t *testing.T) {
	for name, compose := range map[string]string{
		"container": "name: x\nservices:\n  a-gateway:\n    container_name: \"x; rm -rf /\"\n    command: [\"-config\", \"/etc/h.yaml\"]\n",
		"volume":    "name: x\nservices:\n  a-gateway:\n    command: [\"-config\", \"/etc/h.yaml\"]\n    volumes: [\"v:/data\"]\nvolumes:\n  v: { name: \"--all\" }\n",
		"config":    "name: x\nservices:\n  a-gateway:\n    command: [\"-config\", \"../../etc/h.yaml\"]\n",
		"image":     "name: x\nservices:\n  a-gateway:\n    command: [\"-config\", \"/etc/h.yaml\"]\n  a-nebula:\n    container_name: nebula\n    image: \"--privileged\"\n",
	} {
		path := filepath.Join(t.TempDir(), "compose.yaml")
		if err := os.WriteFile(path, []byte(compose), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadTopology([]string{path}); err == nil {
			t.Errorf("%s: a hostile name was accepted", name)
		}
	}
}
