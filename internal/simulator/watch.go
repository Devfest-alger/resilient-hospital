package simulator

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
)

// Watcher reads the hospitals and puts every change on the stream.
type Watcher struct {
	Ctl *Controller
	// Containers is how often podman is asked which containers run. Zero: 1 s,
	// so a stopped department is on the stream within about 2 s.
	Containers time.Duration
	// Gateways is how often each gateway is asked for its network status,
	// its agreement and its log. Zero: 5 s. Each ask is a request to the
	// gateway's own peer port, which allows 3600 an hour: two every 5 s is
	// 1440.
	Gateways time.Duration
	// Screens are read for the departments' status, every 2 s.
	Screens map[string]Screen

	mu   sync.Mutex
	last map[string]string // what was last published, by key
}

func (w *Watcher) every(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return d
}

// Run watches until ctx ends.
func (w *Watcher) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Go(func() { loop(ctx, w.every(w.Containers, time.Second), w.containers) })
	wg.Go(func() {
		since := map[string]time.Time{}
		loop(ctx, w.every(w.Gateways, 5*time.Second), func(ctx context.Context) { w.gateways(ctx, since) })
	})
	if len(w.Screens) > 0 {
		clients := map[string]*http.Client{}
		for h, s := range w.Screens {
			c, err := screenClient(s)
			if err != nil {
				w.Ctl.Hub.Publish(Event{Type: "log", Hospital: h, Text: "cannot read the screens: " + err.Error()})
				continue
			}
			clients[h] = c
		}
		wg.Go(func() { loop(ctx, 2*time.Second, func(ctx context.Context) { w.screens(ctx, clients) }) })
	}
	wg.Wait()
}

func loop(ctx context.Context, every time.Duration, do func(context.Context)) {
	for {
		do(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// changed publishes e when the value under key is new.
func (w *Watcher) changed(key, value string, e Event) {
	w.mu.Lock()
	if w.last == nil {
		w.last = map[string]string{}
	}
	old, seen := w.last[key]
	w.last[key] = value
	w.mu.Unlock()
	if !seen || old != value {
		w.Ctl.Hub.Publish(e)
	}
}

func (w *Watcher) containers(ctx context.Context) {
	all, err := w.Ctl.Containers(ctx)
	if err != nil {
		w.changed("podman", "error", Event{Type: "log", Text: "podman does not answer"})
		return
	}
	w.changed("podman", "ok", Event{Type: "log", Text: "podman answers"})
	for _, h := range w.Ctl.Topo.Names() {
		hosp := w.Ctl.Topo.Hospitals[h]
		for _, n := range hosp.NodeNames() {
			state := "missing"
			if c, ok := all[hosp.Nodes[n].Service]; ok {
				state = c.State
			}
			w.changed("node "+h+"/"+n, state, Event{Type: "node", Hospital: h, Node: n, State: state})
		}
	}
}

var (
	peerLine   = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9-]{0,31}) (reachable|unreachable), .*, (\d+) waiting$`)
	statusLine = regexp.MustCompile(`^hospital ([A-Za-z][A-Za-z0-9-]{0,31}): leader ([A-Za-z][A-Za-z0-9-]{0,31}|nobody), last position (\d+)(, catching up)?$`)
	logMessage = regexp.MustCompile(`msg="([^"]{1,200})"|msg=(\S{1,200})`)
)

func (w *Watcher) gateways(ctx context.Context, since map[string]time.Time) {
	for _, name := range w.Ctl.Topo.Names() {
		gw, ok := w.Ctl.Topo.Hospitals[name].Nodes[config.Gateway]
		if !ok || gw.Container == "" {
			continue
		}
		if out, err := w.Ctl.podman(ctx, "exec", gw.Container, "/hospital", "peers", "-config", gw.Config); err == nil {
			for line := range strings.SplitSeq(strings.TrimSpace(string(out.Stdout)), "\n") {
				m := peerLine.FindStringSubmatch(strings.TrimSpace(line))
				if m == nil {
					continue
				}
				w.changed("reach "+name+">"+m[1], m[2], Event{Type: "reachability", Hospital: name, Peer: m[1], State: m[2]})
				w.changed("queue "+name+">"+m[1], m[3], Event{Type: "queue", Hospital: name, Peer: m[1], Value: m[3], Text: m[3] + " messages waiting"})
			}
		}
		if out, err := w.Ctl.podman(ctx, "exec", gw.Container, "/hospital", "agree", "status", "-config", gw.Config); err == nil {
			if m := statusLine.FindStringSubmatch(strings.TrimSpace(string(out.Stdout))); m != nil {
				w.changed("leader "+name, m[2], Event{Type: "leader", Hospital: name, Value: m[2]})
				state := "voting"
				if m[4] != "" {
					state = "catching up"
				}
				w.changed("position "+name, m[3]+state, Event{Type: "agreement", Hospital: name, Value: m[3], State: state})
			}
		}
		from, ok := since[gw.Container]
		if !ok {
			from = time.Now().Add(-time.Second)
		}
		now := time.Now()
		out, err := w.Ctl.podman(ctx, "logs", "--since", from.UTC().Format(time.RFC3339Nano), gw.Container)
		if err != nil {
			continue
		}
		since[gw.Container] = now
		for _, raw := range [][]byte{out.Stdout, out.Stderr} {
			for line := range strings.SplitSeq(string(raw), "\n") {
				if e, ok := classify(line); ok {
					e.Hospital = name
					w.Ctl.Hub.Publish(e)
				}
			}
		}
	}
}

// classify turns one log line of the hospital program into an event, or
// says it is not one the stream shows.
func classify(line string) (Event, bool) {
	line = strings.TrimSpace(line)
	if len(line) > 500 {
		line = line[:500]
	}
	m := logMessage.FindStringSubmatch(line)
	if m == nil {
		return Event{}, false
	}
	msg := m[1] + m[2]
	e := Event{Text: line}
	switch {
	case strings.Contains(msg, "refused"):
		e.Type = "refusal"
	case strings.HasPrefix(msg, "message"):
		e.Type = "message"
	case strings.Contains(msg, "audit"):
		e.Type = "audit"
	case strings.Contains(msg, "agreement") || strings.Contains(msg, "catching up") || strings.Contains(msg, "caught up") || msg == "raft":
		e.Type = "agreement"
	case strings.Contains(line, "level=WARN") || strings.Contains(line, "level=ERROR"):
		e.Type = "log"
	default:
		return Event{}, false
	}
	return e, true
}

func screenClient(s Screen) (*http.Client, error) {
	pem, err := os.ReadFile(s.CA)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("%s holds no certificate", s.CA)
	}
	return &http.Client{
		Timeout:   3 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}},
		// The status is one page: never follow a redirect elsewhere.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

// screens reads each gateway's view of its departments (#9's banner data,
// which needs no sign-in).
func (w *Watcher) screens(ctx context.Context, clients map[string]*http.Client) {
	for h, client := range clients {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(w.Screens[h].URL, "/")+"/api/departments/status", nil)
		if err != nil {
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		var got struct {
			Data []struct {
				Name      string `json:"name"`
				Reachable bool   `json:"reachable"`
			} `json:"data"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&got)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			continue
		}
		for _, d := range got.Data {
			if d.Name != config.Gateway && !slices.Contains(config.Departments, d.Name) {
				continue
			}
			state := "unreachable"
			if d.Reachable {
				state = "reachable"
			}
			w.changed("department "+h+"/"+d.Name, state, Event{Type: "department", Hospital: h, Node: d.Name, State: state, Text: "seen from the gateway"})
		}
	}
}
