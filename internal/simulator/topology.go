package simulator

import (
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
	"go.yaml.in/yaml/v3"
)

// Topology is the allow-list: the hospitals, nodes, containers and volumes
// that the demo's compose files name. Nothing else is ever acted on.
type Topology struct {
	Hospitals map[string]*Hospital
	// Projects are the compose project names, to find containers by label.
	Projects []string
	// HelperImage has the packet filter (nft). It runs beside a department,
	// whose own image has no tools.
	HelperImage string
}

// Hospital is one hospital of the demo.
type Hospital struct {
	Name string // A, B, C
	// Nebula is the container of the hospital's Nebula, in the gateway's
	// network. Empty when the hospital has none.
	Nebula   string
	Underlay netip.Addr   // the gateway's address on the shared "internet"
	Internal netip.Prefix // the hospital's own network, where its departments are
	Nodes    map[string]*Node
	Volumes  []string // every node's data: deleting them destroys the hospital
}

// Node is one running copy of the hospital program.
type Node struct {
	Hospital string
	Name     string // gateway, or a department
	Service  string // the compose service
	// Container is fixed by the compose file, or empty: then it is found by
	// its compose labels.
	Container string
	Config    string // the configuration file inside the container
	Fixed     netip.Addr
}

// Names lists the hospitals in order.
func (t *Topology) Names() []string { return slices.Sorted(maps.Keys(t.Hospitals)) }

// NodeNames lists the hospital's nodes in order.
func (h *Hospital) NodeNames() []string { return slices.Sorted(maps.Keys(h.Nodes)) }

var (
	// A container, volume or image name podman accepts, and nothing that
	// could be read as an option.
	safeName   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	safeImage  = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,200}(:[A-Za-z0-9._-]{1,128})?$`)
	safePath   = regexp.MustCompile(`^(/[A-Za-z0-9_.-]+)+$`)
	serviceRe  = regexp.MustCompile(`^([a-z])-([a-z]+)$`)
	namedMount = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_-]*):`)
)

type composeFile struct {
	Name     string                    `yaml:"name"`
	Services map[string]composeService `yaml:"services"`
	Networks map[string]struct {
		IPAM struct {
			Config []struct {
				Subnet string `yaml:"subnet"`
			} `yaml:"config"`
		} `yaml:"ipam"`
	} `yaml:"networks"`
	Volumes map[string]struct {
		Name string `yaml:"name"`
	} `yaml:"volumes"`
}

type composeService struct {
	ContainerName string    `yaml:"container_name"`
	Image         string    `yaml:"image"`
	Command       []string  `yaml:"command"`
	Volumes       []string  `yaml:"volumes"`
	Networks      yaml.Node `yaml:"networks"`
}

// service is a service merged across the files, as compose does.
type service struct {
	container, image string
	command, volumes []string
	networks         map[string]netip.Addr // network: fixed address, or invalid
}

// LoadTopology reads the compose files, in order, as "podman compose -f a -f b".
func LoadTopology(files []string) (*Topology, error) {
	services := map[string]*service{}
	volumes := map[string]string{}
	subnets := map[string]netip.Prefix{}
	t := &Topology{Hospitals: map[string]*Hospital{}}
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read the demo setup: %w", err)
		}
		var f composeFile
		if err := yaml.Unmarshal(raw, &f); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if f.Name != "" {
			if !safeName.MatchString(f.Name) {
				return nil, fmt.Errorf("%s: project name %q", path, f.Name)
			}
			t.Projects = append(t.Projects, f.Name)
		}
		for key, v := range f.Volumes {
			if v.Name != "" {
				volumes[key] = v.Name
			}
		}
		for key, n := range f.Networks {
			for _, c := range n.IPAM.Config {
				if p, err := netip.ParsePrefix(c.Subnet); err == nil {
					subnets[key] = p
				}
			}
		}
		for name, cs := range f.Services {
			s := services[name]
			if s == nil {
				s = &service{networks: map[string]netip.Addr{}}
				services[name] = s
			}
			if cs.ContainerName != "" {
				s.container = cs.ContainerName
			}
			if cs.Image != "" {
				s.image = cs.Image
			}
			if len(cs.Command) > 0 {
				s.command = cs.Command
			}
			s.volumes = append(s.volumes, cs.Volumes...)
			if err := addNetworks(s.networks, &cs.Networks); err != nil {
				return nil, fmt.Errorf("%s: service %s: %w", path, name, err)
			}
		}
	}

	for name, s := range services {
		m := serviceRe.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		hospital, kind := strings.ToUpper(m[1]), m[2]
		if kind != "nebula" && kind != config.Gateway && !slices.Contains(config.Departments, kind) {
			continue
		}
		if s.container != "" && !safeName.MatchString(s.container) {
			return nil, fmt.Errorf("service %s: container name %q is not allowed", name, s.container)
		}
		h := t.Hospitals[hospital]
		if h == nil {
			h = &Hospital{Name: hospital, Nodes: map[string]*Node{}}
			t.Hospitals[hospital] = h
		}
		if kind == "nebula" {
			if s.container == "" {
				return nil, fmt.Errorf("service %s: Nebula needs a fixed container name", name)
			}
			if !safeImage.MatchString(s.image) {
				return nil, fmt.Errorf("service %s: image %q is not allowed", name, s.image)
			}
			h.Nebula, t.HelperImage = s.container, s.image
			continue
		}
		n := &Node{Hospital: hospital, Name: kind, Service: name, Container: s.container}
		if i := slices.Index(s.command, "-config"); i >= 0 && i+1 < len(s.command) {
			n.Config = s.command[i+1]
		}
		if !safePath.MatchString(n.Config) || strings.Contains(n.Config, "..") {
			return nil, fmt.Errorf("service %s: configuration path %q is not allowed", name, n.Config)
		}
		for _, mount := range s.volumes {
			if m := namedMount.FindStringSubmatch(mount); m != nil {
				v, ok := volumes[m[1]]
				if !ok {
					continue
				}
				if !safeName.MatchString(v) {
					return nil, fmt.Errorf("service %s: volume name %q is not allowed", name, v)
				}
				h.Volumes = append(h.Volumes, v)
			}
		}
		h.Nodes[kind] = n
	}
	if len(t.Hospitals) == 0 {
		return nil, errors.New("the demo setup names no hospital")
	}

	// The shared "internet" is the network where several gateways have fixed
	// addresses. A hospital's own network is the one its departments join.
	gateways := map[string]int{}
	for _, h := range t.Hospitals {
		for net, a := range networksOf(services, h, config.Gateway) {
			if a.IsValid() {
				gateways[net]++
			}
		}
	}
	for _, h := range t.Hospitals {
		slices.Sort(h.Volumes)
		h.Volumes = slices.Compact(h.Volumes)
		for net, a := range networksOf(services, h, config.Gateway) {
			if gateways[net] > 1 && a.IsValid() {
				h.Underlay = a
			}
		}
		for _, n := range h.Nodes {
			if n.Name == config.Gateway {
				continue
			}
			for net := range services[n.Service].networks {
				if p, ok := subnets[net]; ok {
					h.Internal = p
				}
			}
		}
		if gw, ok := h.Nodes[config.Gateway]; ok && h.Internal.IsValid() {
			for _, a := range services[gw.Service].networks {
				if h.Internal.Contains(a) {
					gw.Fixed = a
				}
			}
		}
	}
	slices.Sort(t.Projects)
	t.Projects = slices.Compact(t.Projects)
	return t, nil
}

func networksOf(services map[string]*service, h *Hospital, node string) map[string]netip.Addr {
	n, ok := h.Nodes[node]
	if !ok {
		return nil
	}
	return services[n.Service].networks
}

// addNetworks reads a service's networks, a list or a map with addresses.
func addNetworks(to map[string]netip.Addr, n *yaml.Node) error {
	switch n.Kind {
	case 0:
		return nil
	case yaml.SequenceNode:
		var names []string
		if err := n.Decode(&names); err != nil {
			return err
		}
		for _, name := range names {
			if _, ok := to[name]; !ok {
				to[name] = netip.Addr{}
			}
		}
	case yaml.MappingNode:
		var m map[string]*struct {
			IPv4 string `yaml:"ipv4_address"`
		}
		if err := n.Decode(&m); err != nil {
			return err
		}
		for name, v := range m {
			a := netip.Addr{}
			if v != nil && v.IPv4 != "" {
				var err error
				if a, err = netip.ParseAddr(v.IPv4); err != nil {
					return fmt.Errorf("network %s: %w", name, err)
				}
			}
			if a.IsValid() || !to[name].IsValid() {
				to[name] = a
			}
		}
	default:
		return errors.New("networks: not a list or a map")
	}
	return nil
}
