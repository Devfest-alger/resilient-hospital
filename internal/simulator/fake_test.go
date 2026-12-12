package simulator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// fake stands in for podman only: it keeps which containers run and which
// packet filter tables exist, and answers the few commands the controller
// sends. Everything else in the tests is the real code.
type fake struct {
	mu      sync.Mutex
	log     [][]string
	state   map[string]string          // container: running or exited
	tables  map[string]map[string]bool // container: nft tables
	logs    map[string]string          // container: what "podman logs" prints next
	entries map[string][]string        // gateway: "agree list" lines
	leader  string
	volumes map[string]bool
	fail    map[string]error  // first argument: the error to return
	labels  map[string]string // container: compose service, for departments
}

func newFake() *fake {
	f := &fake{
		state:   map[string]string{},
		tables:  map[string]map[string]bool{},
		logs:    map[string]string{},
		entries: map[string][]string{},
		leader:  "B",
		volumes: map[string]bool{},
		fail:    map[string]error{},
		labels:  map[string]string{},
	}
	for _, h := range []string{"a", "b", "c"} {
		f.state["hospitals-"+h+"-gateway"] = "running"
		f.state["hospitals-"+h+"-nebula"] = "running"
		f.entries["hospitals-"+h+"-gateway"] = []string{"1 aa 10 bytes accepted", "2 bb 10 bytes accepted"}
	}
	for _, d := range []string{"admission", "maternity", "laboratory", "pharmacy", "radiology", "surgery"} {
		c := "hospitals-a-" + d + "-1"
		f.state[c] = "running"
		f.labels[c] = "a-" + d
	}
	return f
}

func (f *fake) calls() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.log)
}

func (f *fake) set(container, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state[container] = state
}

func (f *fake) hasTable(container, table string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tables[container][table]
}

// cut says whether the gateway's machine drops the other hospital's traffic.
func (f *fake) cut(nebula, peer string) bool {
	return f.tables[nebula]["sim_cut_"+strings.ToLower(peer)]
}

func (f *fake) Run(_ context.Context, args []string) (Output, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, slices.Clone(args))
	if len(args) == 0 {
		return Output{}, errors.New("no arguments")
	}
	if err := f.fail[args[0]]; err != nil {
		return Output{}, err
	}
	switch args[0] {
	case "ps":
		type row struct {
			Names  []string
			State  string
			Labels map[string]string
		}
		var rows []row
		for c, s := range f.state {
			labels := map[string]string{"com.docker.compose.project": "hospitals"}
			if svc, ok := f.labels[c]; ok {
				labels["com.docker.compose.service"] = svc
			} else {
				// hospitals-a-gateway -> a-gateway
				labels["com.docker.compose.service"] = strings.TrimPrefix(c, "hospitals-")
			}
			rows = append(rows, row{[]string{c}, s, labels})
		}
		raw, _ := json.Marshal(rows)
		return Output{Stdout: raw}, nil
	case "stop", "kill", "start", "rm":
		for _, c := range args[1:] {
			if strings.HasPrefix(c, "-") || c == "KILL" || c == "5" || c == "0" {
				continue
			}
			if _, ok := f.state[c]; !ok {
				return Output{}, fmt.Errorf("no container %s", c)
			}
			switch args[0] {
			case "start":
				f.state[c] = "running"
			case "rm":
				delete(f.state, c)
			default:
				f.state[c] = "exited"
			}
		}
		return Output{}, nil
	case "volume":
		for _, v := range args[3:] {
			f.volumes[v] = true // removed
		}
		return Output{}, nil
	case "inspect":
		c := args[len(args)-1]
		ip := map[string]string{"hospitals-a-maternity-1": "10.89.45.3", "hospitals-a-laboratory-1": "10.89.45.4"}[c]
		raw, _ := json.Marshal(map[string]map[string]string{"hospital-a": {"IPAddress": ip}})
		return Output{Stdout: raw}, nil
	case "run": // the helper: run --rm --network container:<c> ... nft <script>
		target := strings.TrimPrefix(args[3], "container:")
		f.nft(target, args[slices.Index(args, "nft")+1:])
		return Output{}, nil
	case "logs":
		c := args[len(args)-1]
		out := f.logs[c]
		f.logs[c] = ""
		return Output{Stderr: []byte(out)}, nil
	case "exec":
		rest := args[1:]
		if rest[0] == "-d" {
			rest = rest[1:]
		}
		c := rest[0]
		if f.state[c] != "running" {
			return Output{}, fmt.Errorf("container %s is not running", c)
		}
		if rest[1] == "ip" {
			return Output{Stdout: []byte(`[{"dev":"eth1"}]`)}, nil
		}
		if rest[1] == "tc" {
			return Output{}, nil
		}
		if rest[1] == "nft" {
			f.nft(c, rest[2:])
			return Output{}, nil
		}
		if rest[1] != "/hospital" {
			return Output{}, fmt.Errorf("unexpected program %q", rest[1])
		}
		me := strings.ToUpper(strings.TrimSuffix(strings.TrimPrefix(c, "hospitals-"), "-gateway"))
		nebula := "hospitals-" + strings.ToLower(me) + "-nebula"
		switch strings.Join(rest[2:4], " ") {
		case "peers -config":
			var b strings.Builder
			for _, other := range []string{"A", "B", "C"} {
				if other == me {
					continue
				}
				peerNebula := "hospitals-" + strings.ToLower(other) + "-nebula"
				if f.cut(nebula, other) || f.cut(peerNebula, me) || f.state[peerNebula] != "running" {
					fmt.Fprintf(&b, "%s unreachable, last seen 10:00:00, 2 waiting\n", other)
				} else {
					fmt.Fprintf(&b, "%s reachable, last seen 10:00:05, 0 waiting\n", other)
				}
			}
			return Output{Stdout: []byte(b.String())}, nil
		case "agree status":
			return Output{Stdout: fmt.Appendf(nil, "hospital %s: leader %s, last position %d\n", me, f.leader, len(f.entries[c]))}, nil
		case "agree list":
			return Output{Stdout: []byte(strings.Join(f.entries[c], "\n") + "\n")}, nil
		case "agree test":
			return Output{Stdout: []byte("agreed, position 3: accepted\n")}, nil
		}
	}
	return Output{}, fmt.Errorf("fake podman: unexpected %q", args)
}

// nft applies the controller's scripts: a table with rules is made, a table
// added and deleted at once is gone.
func (f *fake) nft(container string, tokens []string) {
	if f.tables[container] == nil {
		f.tables[container] = map[string]bool{}
	}
	for cmd := range strings.SplitSeq(strings.Join(tokens, " "), " ; ") {
		w := strings.Fields(cmd)
		if len(w) >= 4 && w[0] == "delete" && w[1] == "table" {
			delete(f.tables[container], w[3])
		}
		if len(w) >= 4 && w[0] == "add" && w[1] == "rule" {
			f.tables[container][w[3]] = true
		}
	}
}
