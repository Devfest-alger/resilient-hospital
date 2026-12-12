package simulator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
)

var (
	// ErrUnknown: a hospital or node that the demo setup does not name.
	ErrUnknown = errors.New("not in the demo setup")
	// ErrBadRequest: known names, but an action that makes no sense.
	ErrBadRequest = errors.New("bad request")
)

// Controller breaks and repairs the demo. Every name it gets is looked up in
// Topo first; only names from there reach Podman.
type Controller struct {
	Topo   *Topology
	Podman Runner
	Log    *ActionLog
	Hub    *Hub

	mu           sync.Mutex // one action at a time
	delayDevices map[string]string
}

func (c *Controller) hospital(name string) (*Hospital, error) {
	h, ok := c.Topo.Hospitals[name]
	if !ok {
		return nil, fmt.Errorf("hospital %.40q: %w", name, ErrUnknown)
	}
	return h, nil
}

func (c *Controller) node(hospital, name string) (*Hospital, *Node, error) {
	h, err := c.hospital(hospital)
	if err != nil {
		return nil, nil, err
	}
	n, ok := h.Nodes[name]
	if !ok {
		return nil, nil, fmt.Errorf("node %.40q of hospital %s: %w", name, h.Name, ErrUnknown)
	}
	return h, n, nil
}

// act runs one action, then logs it with its time and puts it on the stream.
// Once started, an action runs to its end even if the caller hangs up: a link
// cut on one side only is a state nobody asked for. Podman's own timeout
// still bounds every command.
func (c *Controller) act(ctx context.Context, action, target, detail string, do func(context.Context) error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := Entry{Time: time.Now().UTC(), Action: action, Target: target, Detail: detail}
	err := do(context.WithoutCancel(ctx))
	if err != nil {
		e.Error = err.Error()
	}
	text := action + " " + target
	if detail != "" {
		text += " (" + detail + ")"
	}
	if err != nil {
		text += ": failed: " + err.Error()
	}
	if logErr := c.Log.Add(e); logErr != nil {
		err = errors.Join(err, fmt.Errorf("the action log: %w", logErr))
	}
	c.Hub.Publish(Event{Time: e.Time, Type: "action", Text: text})
	return err
}

func (c *Controller) podman(ctx context.Context, args ...string) (Output, error) {
	return c.Podman.Run(ctx, args)
}

// Container is one container of the demo and its state.
type Container struct {
	Name  string `json:"container"`
	State string `json:"state"`
}

// Containers asks podman for every container of the demo, by compose service.
func (c *Controller) Containers(ctx context.Context) (map[string]Container, error) {
	out, err := c.podman(ctx, "ps", "-a", "--format", "json")
	if err != nil {
		return nil, err
	}
	var rows []struct {
		Names  []string
		State  string
		Labels map[string]string
	}
	if err := json.Unmarshal(out.Stdout, &rows); err != nil {
		return nil, fmt.Errorf("podman ps: %w", err)
	}
	services := map[string]bool{}
	fixed := map[string]string{} // container: service
	for _, h := range c.Topo.Hospitals {
		for _, n := range h.Nodes {
			services[n.Service] = true
			if n.Container != "" {
				fixed[n.Container] = n.Service
			}
		}
	}
	got := map[string]Container{}
	for _, r := range rows {
		if len(r.Names) == 0 || !safeName.MatchString(r.Names[0]) {
			continue
		}
		name := r.Names[0]
		service, ok := fixed[name]
		if !ok {
			service = r.Labels["com.docker.compose.service"]
			if !services[service] || !slices.Contains(c.Topo.Projects, r.Labels["com.docker.compose.project"]) {
				continue
			}
		}
		got[service] = Container{Name: name, State: r.State}
	}
	return got, nil
}

// containersOf finds the containers of these nodes. A node whose container
// does not exist is an error, unless missingOK.
func (c *Controller) containersOf(ctx context.Context, missingOK bool, nodes ...*Node) ([]string, error) {
	var names []string
	var all map[string]Container
	for _, n := range nodes {
		if n.Container != "" {
			names = append(names, n.Container)
			continue
		}
		if all == nil {
			var err error
			if all, err = c.Containers(ctx); err != nil {
				return nil, err
			}
		}
		got, ok := all[n.Service]
		if !ok {
			if missingOK {
				continue
			}
			return nil, fmt.Errorf("%s/%s has no container: is the demo up?", n.Hospital, n.Name)
		}
		names = append(names, got.Name)
	}
	return names, nil
}

// machine is a node's containers: a gateway and its Nebula share one network.
func machine(h *Hospital, n *Node) []string {
	if n.Name == config.Gateway && h.Nebula != "" {
		return []string{h.Nebula}
	}
	return nil
}

// StopNode stops one node, like switching off its machine politely.
func (c *Controller) StopNode(ctx context.Context, hospital, name string) error {
	h, n, err := c.node(hospital, name)
	if err != nil {
		return err
	}
	return c.act(ctx, "stop", h.Name+"/"+n.Name, "", func(ctx context.Context) error {
		names, err := c.containersOf(ctx, false, n)
		if err != nil {
			return err
		}
		// Nebula first: it lives in the gateway's network.
		_, err = c.podman(ctx, append([]string{"stop", "--time", "5"}, append(machine(h, n), names...)...)...)
		return err
	})
}

// StartNode starts one node again.
func (c *Controller) StartNode(ctx context.Context, hospital, name string) error {
	h, n, err := c.node(hospital, name)
	if err != nil {
		return err
	}
	return c.act(ctx, "start", h.Name+"/"+n.Name, "", func(ctx context.Context) error {
		return c.start(ctx, h, n)
	})
}

func (c *Controller) start(ctx context.Context, h *Hospital, nodes ...*Node) error {
	names, err := c.containersOf(ctx, false, nodes...)
	if err != nil {
		return err
	}
	if _, err := c.podman(ctx, append([]string{"start"}, names...)...); err != nil {
		return err
	}
	// The gateway first, then its Nebula, which joins the gateway's network.
	for _, n := range nodes {
		if m := machine(h, n); m != nil {
			if _, err := c.podman(ctx, append([]string{"start"}, m...)...); err != nil {
				return err
			}
		}
	}
	return nil
}

func (h *Hospital) ordered() []*Node {
	var out []*Node
	for _, name := range h.NodeNames() {
		out = append(out, h.Nodes[name])
	}
	// The gateway first: departments find it when they start.
	slices.SortStableFunc(out, func(a, b *Node) int {
		return boolInt(b.Name == config.Gateway) - boolInt(a.Name == config.Gateway)
	})
	return out
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// StopHospital stops every machine of one hospital.
func (c *Controller) StopHospital(ctx context.Context, hospital string) error {
	h, err := c.hospital(hospital)
	if err != nil {
		return err
	}
	return c.act(ctx, "stop", h.Name, "whole hospital", func(ctx context.Context) error {
		names, err := c.containersOf(ctx, false, h.ordered()...)
		if err != nil {
			return err
		}
		if h.Nebula != "" {
			names = append([]string{h.Nebula}, names...)
		}
		_, err = c.podman(ctx, append([]string{"stop", "--time", "5"}, names...)...)
		return err
	})
}

// StartHospital starts every machine of one hospital, the gateway first.
func (c *Controller) StartHospital(ctx context.Context, hospital string) error {
	h, err := c.hospital(hospital)
	if err != nil {
		return err
	}
	return c.act(ctx, "start", h.Name, "whole hospital", func(ctx context.Context) error {
		return c.start(ctx, h, h.ordered()...)
	})
}

// PowerCut kills a machine at once, like pulling its plug (SIGKILL). On a
// gateway it first starts a write to the agreed list, so the cut can fall in
// the middle of it.
func (c *Controller) PowerCut(ctx context.Context, hospital, name string) error {
	h, n, err := c.node(hospital, name)
	if err != nil {
		return err
	}
	detail := "SIGKILL"
	if n.Name == config.Gateway {
		detail = "SIGKILL after launching a synthetic write; overlap is not guaranteed"
	}
	return c.act(ctx, "power-cut", h.Name+"/"+n.Name, detail, func(ctx context.Context) error {
		names, err := c.containersOf(ctx, false, n)
		if err != nil {
			return err
		}
		if n.Name == config.Gateway {
			text := "invented simulator power cut " + time.Now().UTC().Format(time.RFC3339Nano)
			// A detached write races the kill. Its launch must succeed, but
			// without a storage failpoint this cannot guarantee mid-write overlap.
			if _, err := c.podman(ctx, "exec", "-d", names[0], "/hospital", "agree", "test", "-text", text, "-config", n.Config); err != nil {
				return fmt.Errorf("launch synthetic write: %w", err)
			}
		}
		_, err = c.podman(ctx, append([]string{"kill", "--signal", "KILL"}, append(machine(h, n), names...)...)...)
		return err
	})
}

// DeleteHospital destroys a hospital: its containers and every volume of its
// data. confirm must repeat the hospital's name.
func (c *Controller) DeleteHospital(ctx context.Context, hospital, confirm string) error {
	h, err := c.hospital(hospital)
	if err != nil {
		return err
	}
	if confirm != h.Name {
		return fmt.Errorf("delete: confirm must repeat the hospital's name: %w", ErrBadRequest)
	}
	return c.act(ctx, "delete", h.Name, "containers and volumes "+strings.Join(h.Volumes, ", "), func(ctx context.Context) error {
		names, err := c.containersOf(ctx, true, h.ordered()...)
		if err != nil {
			return err
		}
		if h.Nebula != "" {
			names = append([]string{h.Nebula}, names...)
		}
		if _, err := c.podman(ctx, append([]string{"rm", "--force", "--time", "0"}, names...)...); err != nil {
			return err
		}
		if len(h.Volumes) == 0 {
			return nil
		}
		_, err = c.podman(ctx, append([]string{"volume", "rm", "--force"}, h.Volumes...)...)
		return err
	})
}

// pair checks two different hospitals that both have a Nebula machine.
func (c *Controller) pair(a, b string) (*Hospital, *Hospital, error) {
	ha, err := c.hospital(a)
	if err != nil {
		return nil, nil, err
	}
	hb, err := c.hospital(b)
	if err != nil {
		return nil, nil, err
	}
	if ha == hb {
		return nil, nil, fmt.Errorf("a hospital has no link to itself: %w", ErrBadRequest)
	}
	for _, h := range []*Hospital{ha, hb} {
		if h.Nebula == "" || !h.Underlay.IsValid() {
			return nil, nil, fmt.Errorf("hospital %s has no Nebula machine in the demo setup: %w", h.Name, ErrBadRequest)
		}
	}
	return ha, hb, nil
}

// nft builds a packet filter script, one argument per word. Every word is a
// fixed keyword, a table name made from an allowed name, an address parsed
// by netip, or a number.
type nft []string

func (s *nft) cmd(words ...string) {
	if len(*s) > 0 {
		*s = append(*s, ";")
	}
	*s = append(*s, words...)
}

// remove deletes a table if it exists: adding first makes the delete safe.
func (s *nft) remove(table string) {
	s.cmd("add", "table", "inet", table)
	s.cmd("delete", "table", "inet", table)
}

// drop makes table anew, dropping what comes from and goes to addr. extra
// words come before "drop", such as a random share.
func (s *nft) drop(table string, addr netip.Addr, extra ...string) {
	s.remove(table)
	s.cmd("add", "table", "inet", table)
	s.cmd("add", "chain", "inet", table, "in", "{", "type", "filter", "hook", "input", "priority", "0", ";", "policy", "accept", ";", "}")
	s.cmd("add", "chain", "inet", table, "out", "{", "type", "filter", "hook", "output", "priority", "0", ";", "policy", "accept", ";", "}")
	s.cmd(append(append([]string{"add", "rule", "inet", table, "in", "ip", "saddr", addr.String()}, extra...), "drop")...)
	s.cmd(append(append([]string{"add", "rule", "inet", table, "out", "ip", "daddr", addr.String()}, extra...), "drop")...)
}

func table(kind, other string) string { return "sim_" + kind + "_" + strings.ToLower(other) }

// onHospital runs a script on a hospital's Nebula machine, which shares the
// gateway's network.
func (c *Controller) onHospital(ctx context.Context, h *Hospital, script nft) error {
	_, err := c.podman(ctx, append([]string{"exec", h.Nebula, "nft"}, script...)...)
	return err
}

// CutHospitals drops all traffic between two hospitals, on both machines.
// The third hospital still reaches both.
func (c *Controller) CutHospitals(ctx context.Context, a, b string) error {
	ha, hb, err := c.pair(a, b)
	if err != nil {
		return err
	}
	return c.act(ctx, "cut", ha.Name+"-"+hb.Name, "", func(ctx context.Context) error {
		for _, side := range [][2]*Hospital{{ha, hb}, {hb, ha}} {
			var s nft
			s.drop(table("cut", side[1].Name), side[1].Underlay)
			if err := c.onHospital(ctx, side[0], s); err != nil {
				return err
			}
		}
		return nil
	})
}

// RestoreHospitals removes the cut and the loss between two hospitals.
func (c *Controller) RestoreHospitals(ctx context.Context, a, b string) error {
	ha, hb, err := c.pair(a, b)
	if err != nil {
		return err
	}
	return c.act(ctx, "restore", ha.Name+"-"+hb.Name, "", func(ctx context.Context) error {
		var errs []error
		for _, side := range [][2]*Hospital{{ha, hb}, {hb, ha}} {
			var s nft
			s.remove(table("cut", side[1].Name))
			s.remove(table("loss", side[1].Name))
			errs = append(errs, c.onHospital(ctx, side[0], s))
			errs = append(errs, c.delay(ctx, side[0], side[1], 0))
		}
		return errors.Join(errs...)
	})
}

// LossHospitals drops this share of the packets between two hospitals, at
// random, both ways. Restore removes it.
func (c *Controller) LossHospitals(ctx context.Context, a, b string, percent int) error {
	ha, hb, err := c.pair(a, b)
	if err != nil {
		return err
	}
	if percent < 1 || percent > 99 {
		return fmt.Errorf("loss: percent from 1 to 99, or cut the link: %w", ErrBadRequest)
	}
	p := strconv.Itoa(percent)
	return c.act(ctx, "loss", ha.Name+"-"+hb.Name, p+"%", func(ctx context.Context) error {
		for _, side := range [][2]*Hospital{{ha, hb}, {hb, ha}} {
			var s nft
			s.drop(table("loss", side[1].Name), side[1].Underlay, "numgen", "random", "mod", "100", "<", p)
			if err := c.onHospital(ctx, side[0], s); err != nil {
				return err
			}
		}
		return nil
	})
}

// departments checks two different nodes of one hospital that has its own
// network, such as hospital A.
func (c *Controller) departments(hospital, x, y string) (*Hospital, *Node, *Node, error) {
	h, nx, err := c.node(hospital, x)
	if err != nil {
		return nil, nil, nil, err
	}
	_, ny, err := c.node(hospital, y)
	if err != nil {
		return nil, nil, nil, err
	}
	if nx == ny {
		return nil, nil, nil, fmt.Errorf("a node has no link to itself: %w", ErrBadRequest)
	}
	if !h.Internal.IsValid() || c.Topo.HelperImage == "" {
		return nil, nil, nil, fmt.Errorf("hospital %s has no network of its own in the demo setup: %w", h.Name, ErrBadRequest)
	}
	return h, nx, ny, nil
}

// address finds a node's address on its hospital's own network. An answer
// outside that network is refused.
func (c *Controller) address(ctx context.Context, h *Hospital, n *Node, container string) (netip.Addr, error) {
	if n.Fixed.IsValid() {
		return n.Fixed, nil
	}
	out, err := c.podman(ctx, "inspect", "--format", "{{json .NetworkSettings.Networks}}", container)
	if err != nil {
		return netip.Addr{}, err
	}
	var nets map[string]struct{ IPAddress string }
	if err := json.Unmarshal(out.Stdout, &nets); err != nil {
		return netip.Addr{}, fmt.Errorf("podman inspect %s: %w", container, err)
	}
	for _, v := range nets {
		if a, err := netip.ParseAddr(v.IPAddress); err == nil && h.Internal.Contains(a) {
			return a, nil
		}
	}
	return netip.Addr{}, fmt.Errorf("%s/%s has no address in %s", h.Name, n.Name, h.Internal)
}

// linkDepartments cuts (or, with cut false, restores) the link between two
// nodes of one hospital. A helper container with the packet filter joins
// each node's network, because the node's own image has no tools.
func (c *Controller) linkDepartments(ctx context.Context, hospital, x, y string, cut bool) error {
	h, nx, ny, err := c.departments(hospital, x, y)
	if err != nil {
		return err
	}
	action := "restore"
	if cut {
		action = "cut"
	}
	return c.act(ctx, action, h.Name+"/"+nx.Name+"-"+ny.Name, "", func(ctx context.Context) error {
		names, err := c.containersOf(ctx, false, nx, ny)
		if err != nil {
			return err
		}
		var addrs [2]netip.Addr
		if cut {
			for i, n := range []*Node{nx, ny} {
				if addrs[i], err = c.address(ctx, h, n, names[i]); err != nil {
					return err
				}
			}
		}
		var errs []error
		for i, other := range []*Node{ny, nx} {
			var s nft
			if cut {
				s.drop(table("cut", other.Name), addrs[1-i])
			} else {
				s.remove(table("cut", other.Name))
			}
			args := append([]string{"run", "--rm", "--network", "container:" + names[i], "--cap-add", "NET_ADMIN", "--entrypoint", "nft", c.Topo.HelperImage}, s...)
			if _, err := c.podman(ctx, args...); err != nil {
				errs = append(errs, err)
				if cut {
					break
				}
			}
		}
		return errors.Join(errs...)
	})
}

// CutDepartments drops all traffic between two nodes of one hospital.
func (c *Controller) CutDepartments(ctx context.Context, hospital, x, y string) error {
	return c.linkDepartments(ctx, hospital, x, y, true)
}

// RestoreDepartments removes that cut.
func (c *Controller) RestoreDepartments(ctx context.Context, hospital, x, y string) error {
	return c.linkDepartments(ctx, hospital, x, y, false)
}

// DuplicateReport says whether the agreed lists hold an entry twice, and
// whether every gateway that answered holds the same list.
type DuplicateReport struct {
	Hospitals  map[string]AgreedList `json:"hospitals"`
	Duplicates int                   `json:"duplicates"`
	Same       bool                  `json:"same"`
}

// AgreedList is what one gateway holds.
type AgreedList struct {
	Entries    int `json:"entries"`
	Duplicates int `json:"duplicates"`
	// Missing counts the distinct entries another answering gateway holds
	// and this one does not: entries lost here, for the report (#123).
	Missing int    `json:"missing"`
	Error   string `json:"error,omitempty"`
}

// Duplicates reads every gateway's agreed list ("hospital agree list").
func (c *Controller) Duplicates(ctx context.Context) (DuplicateReport, error) {
	r := DuplicateReport{Hospitals: map[string]AgreedList{}, Same: true}
	var first []string
	answered := 0
	held := map[string]map[string]bool{} // hospital: the hashes it holds
	for _, name := range c.Topo.Names() {
		h := c.Topo.Hospitals[name]
		gw, ok := h.Nodes[config.Gateway]
		if !ok || gw.Container == "" {
			continue
		}
		out, err := c.podman(ctx, "exec", gw.Container, "/hospital", "agree", "list", "-config", gw.Config)
		if err != nil {
			r.Hospitals[name] = AgreedList{Error: "no answer"}
			r.Same = false
			continue
		}
		var hashes []string
		seen := map[string]bool{}
		l := AgreedList{}
		for line := range strings.SplitSeq(strings.TrimSpace(string(out.Stdout)), "\n") {
			f := strings.Fields(line)
			if len(f) < 2 {
				continue
			}
			l.Entries++
			if seen[f[1]] {
				l.Duplicates++
			}
			seen[f[1]] = true
			hashes = append(hashes, f[1])
		}
		held[name] = seen
		r.Hospitals[name] = l
		r.Duplicates += l.Duplicates
		if answered > 0 && !slices.Equal(first, hashes) {
			r.Same = false
		}
		if answered == 0 {
			first = hashes
		}
		answered++
	}
	if answered == 0 {
		return r, errors.New("no gateway answered")
	}
	all := map[string]bool{}
	for _, seen := range held {
		maps.Copy(all, seen)
	}
	for name, seen := range held {
		l := r.Hospitals[name]
		l.Missing = len(all) - len(seen)
		r.Hospitals[name] = l
	}
	return r, nil
}
