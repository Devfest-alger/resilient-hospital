package scenario

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// maxResponse bounds one JSON answer from the simulator.
const maxResponse = 1 << 20

// Runner runs scenarios against one simulator.
type Runner struct {
	base string
	http *http.Client
	out  io.Writer
	// Poll is how often a check asks the simulator again. Zero: 500 ms.
	Poll time.Duration
}

// NewRunner talks to the simulator at base, which must be
// http://127.0.0.1:port: the simulator listens there only, and a name such as
// localhost could be pointed elsewhere. Progress is written to out.
func NewRunner(base string, out io.Writer) (*Runner, error) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("simulator %.80q: must be http://127.0.0.1:port, this computer only", base)
	}
	if p, err := strconv.ParseUint(u.Port(), 10, 16); err != nil || p == 0 {
		return nil, fmt.Errorf("simulator %.80q: a port is required", base)
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second, Control: loopbackOnly}
	client := &http.Client{
		Transport: &http.Transport{Proxy: nil, DialContext: dialer.DialContext, MaxIdleConns: 4},
		// A redirect could lead off this computer: it is an answer, not followed.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &Runner{base: "http://" + u.Host, http: client, out: out}, nil
}

// loopbackOnly refuses, at connect time, any address not on this computer.
func loopbackOnly(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	a, err := netip.ParseAddr(host)
	if err != nil || !a.Unmap().IsLoopback() {
		return fmt.Errorf("%s is not this computer", address)
	}
	return nil
}

// Result is how one scenario ended.
type Result struct {
	Name    string
	Passed  bool
	Blocked string // why it did not run, when set
	// Step is the step that broke it, from 1, counting steps then the
	// expected result; 0 when it failed before its first step.
	Step     int
	StepName string
	Err      error
	// Record is what the run saw, for the report (#123); nil when it did
	// not get to its first step.
	Record *Record
}

func (r Result) String() string {
	switch {
	case r.Blocked != "":
		return fmt.Sprintf("BLOCKED %s: %s", r.Name, r.Blocked)
	case r.Passed:
		return "PASS " + r.Name
	case r.Step == 0:
		return fmt.Sprintf("FAIL %s before its first step: %v", r.Name, r.Err)
	default:
		return fmt.Sprintf("FAIL %s at step %d %q: %v", r.Name, r.Step, r.StepName, r.Err)
	}
}

// run is the state of one scenario run.
type run struct {
	r      *Runner
	setup  map[string]map[string]bool // hospital: its nodes
	leader string                     // resolved Leader, once named
	events *stream
}

// Run runs one scenario: it refuses unless the simulator says the demo is
// on, checks every name against the simulator's own list, then runs each
// step in order and stops at the first that fails.
func (r *Runner) Run(ctx context.Context, f *File) Result {
	res := Result{Name: f.Name}
	if f.Blocked != "" {
		res.Blocked = f.Blocked
		return res
	}
	ctx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()
	ru := &run{r: r}
	if err := ru.prepare(ctx, f); err != nil {
		res.Err = err
		return res
	}
	defer ru.events.close()
	rec := ru.begin(ctx)
	res.Record = rec
	defer ru.finish(ctx, rec)
	all := append(append([]Step{}, f.Steps...), f.Expect...)
	for i, s := range all {
		start := time.Now()
		sctx, scancel := context.WithTimeout(ctx, s.within)
		err := ru.step(sctx, s)
		scancel()
		if s.Do != "" && s.Do != "wait" {
			rec.Actions = append(rec.Actions, SentAction{Step: i + 1, Do: s.Do, Hospital: ru.leaderOr(s.Hospital), Error: errText(err)})
		}
		if err != nil && errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("did not finish within %v: %w", s.within, err)
		}
		if err != nil {
			res.Step, res.StepName, res.Err = i+1, s.Name, err
			fmt.Fprintf(r.out, "  FAIL %2d %s: %v\n", i+1, s.Name, err)
			return res
		}
		fmt.Fprintf(r.out, "  ok   %2d %s (%.1fs)\n", i+1, s.Name, time.Since(start).Seconds())
	}
	res.Passed = true
	return res
}

func (ru *run) prepare(ctx context.Context, f *File) error {
	var demo struct {
		Demo bool `json:"demo"`
	}
	if err := ru.r.call(ctx, http.MethodGet, "/api/demo", nil, &demo); err != nil {
		return fmt.Errorf("ask the simulator whether the demo is on: %w", err)
	}
	if !demo.Demo {
		return errors.New("the simulator does not say the demo is on: refusing to run")
	}
	var setup []struct {
		Name  string `json:"name"`
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	}
	if err := ru.r.call(ctx, http.MethodGet, "/api/setup", nil, &setup); err != nil {
		return fmt.Errorf("read the demo setup: %w", err)
	}
	ru.setup = map[string]map[string]bool{}
	for _, h := range setup {
		ru.setup[h.Name] = map[string]bool{}
		for _, n := range h.Nodes {
			ru.setup[h.Name][n.Name] = true
		}
	}
	for i, s := range append(append([]Step{}, f.Steps...), f.Expect...) {
		if err := ru.known(s); err != nil {
			return fmt.Errorf("step %d %q: %w", i+1, s.Name, err)
		}
	}
	ev, err := ru.r.open(ctx)
	if err != nil {
		return fmt.Errorf("open the event stream: %w", err)
	}
	ru.events = ev
	return nil
}

// known checks every name of s against the simulator's setup.
func (ru *run) known(s Step) error {
	hospitals := append([]string{}, s.Hospitals...)
	if s.Hospital != "" && s.Hospital != Leader {
		hospitals = append(hospitals, s.Hospital)
	}
	department := s.Do == "cut-department-link" || s.Do == "restore-department-link" || s.Type == "department"
	if s.Peer != "" && !department {
		hospitals = append(hospitals, s.Peer)
	}
	for _, h := range hospitals {
		if ru.setup[h] == nil {
			return fmt.Errorf("hospital %s is not in the demo setup", h)
		}
	}
	if s.Hospital == Leader {
		return nil // the leader's nodes are checked once it is known
	}
	return ru.nodes(s.Hospital, s, department)
}

func (ru *run) nodes(h string, s Step, department bool) error {
	names := []string{s.Node}
	if department {
		names = append(names, s.Peer)
	}
	for _, n := range names {
		if n != "" && !ru.setup[h][n] {
			return fmt.Errorf("node %s of hospital %s is not in the demo setup", n, h)
		}
	}
	return nil
}

// hospital resolves Leader, the first time from the stream.
func (ru *run) hospital(ctx context.Context, s Step) (string, error) {
	if s.Hospital != Leader {
		return s.Hospital, nil
	}
	if ru.leader == "" {
		var why string
		err := ru.wait(ctx, func() bool {
			ru.leader, why = ru.events.leader()
			return ru.leader != ""
		}, func() string { return why })
		if err != nil {
			return "", fmt.Errorf("find the leader: %w", err)
		}
		if ru.setup[ru.leader] == nil {
			return "", fmt.Errorf("leader %s is not in the demo setup", ru.leader)
		}
	}
	department := s.Do == "cut-department-link" || s.Do == "restore-department-link" || s.Type == "department"
	return ru.leader, ru.nodes(ru.leader, s, department)
}

func (ru *run) step(ctx context.Context, s Step) error {
	if s.Do == "wait" {
		<-ctx.Done()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil // the wait is over
		}
		return ctx.Err()
	}
	h, err := ru.hospital(ctx, s)
	if err != nil {
		return err
	}
	esc := url.PathEscape
	post := func(path string, body any) error {
		return ru.r.call(ctx, http.MethodPost, path, body, nil)
	}
	switch s.Do {
	case "stop-hospital", "start-hospital":
		return post("/api/hospitals/"+esc(h)+"/"+strings.TrimSuffix(s.Do, "-hospital"), nil)
	case "delete-hospital":
		return post("/api/hospitals/"+esc(h)+"/delete", map[string]string{"confirm": h})
	case "stop-node", "start-node":
		return post("/api/hospitals/"+esc(h)+"/nodes/"+esc(s.Node)+"/"+strings.TrimSuffix(s.Do, "-node"), nil)
	case "power-cut":
		return post("/api/hospitals/"+esc(h)+"/nodes/"+esc(s.Node)+"/power-cut", nil)
	case "cut-link", "restore-link":
		return post("/api/links/"+esc(h)+"/"+esc(s.Peer)+"/"+strings.TrimSuffix(s.Do, "-link"), nil)
	case "loss":
		return post("/api/links/"+esc(h)+"/"+esc(s.Peer)+"/loss", map[string]int{"percent": *s.Percent})
	case "delay":
		return post("/api/links/"+esc(h)+"/"+esc(s.Peer)+"/delay", map[string]int{"milliseconds": *s.Milliseconds})
	case "cut-department-link", "restore-department-link":
		return post("/api/hospitals/"+esc(h)+"/links/"+esc(s.Node)+"/"+esc(s.Peer)+"/"+strings.TrimSuffix(s.Do, "-department-link"), nil)
	}
	switch s.Check {
	case "state":
		return ru.checkState(ctx, h, s)
	case "agreed":
		return ru.checkAgreed(ctx, s.Hospitals)
	case "new-leader":
		return ru.checkNewLeader(ctx)
	}
	// Parse allows nothing else; reaching here is a bug, and it fails.
	return fmt.Errorf("step kind %q%q has no runner", s.Do, s.Check)
}

// wait asks ok again on every event and every Poll, until it holds or ctx
// ends. last says what was seen, for the failure.
func (ru *run) wait(ctx context.Context, ok func() bool, last func() string) error {
	poll := ru.r.Poll
	if poll <= 0 {
		poll = 500 * time.Millisecond
	}
	tick := time.NewTicker(poll)
	defer tick.Stop()
	for {
		changed := ru.events.changed()
		if ok() {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w (last seen: %s)", ctx.Err(), last())
		case <-changed:
		case <-tick.C:
		}
	}
}

func (ru *run) checkState(ctx context.Context, h string, s Step) error {
	key := eventKey(s.Type, h, s.Node, s.Peer)
	want := s.State + s.Value
	var got string
	return ru.wait(ctx, func() bool {
		e, ok := ru.events.latest(key)
		got = "nothing"
		if ok {
			got = e.State + e.Value
		}
		return ok && got == want
	}, func() string { return fmt.Sprintf("%s is %s, want %s", key, got, want) })
}

func (ru *run) checkAgreed(ctx context.Context, hospitals []string) error {
	var why string
	return ru.wait(ctx, func() bool {
		var rep struct {
			Hospitals map[string]struct {
				Entries    int    `json:"entries"`
				Duplicates int    `json:"duplicates"`
				Error      string `json:"error"`
			} `json:"hospitals"`
			Duplicates int  `json:"duplicates"`
			Same       bool `json:"same"`
		}
		if err := ru.r.call(ctx, http.MethodGet, "/api/check/duplicates", nil, &rep); err != nil {
			why = err.Error()
			return false
		}
		if len(hospitals) == 0 {
			why = fmt.Sprintf("%d duplicates, same lists %v", rep.Duplicates, rep.Same)
			return rep.Duplicates == 0 && rep.Same
		}
		entries := -1
		for _, h := range hospitals {
			l, ok := rep.Hospitals[h]
			switch {
			case !ok || l.Error != "":
				why = fmt.Sprintf("hospital %s did not answer", h)
				return false
			case l.Duplicates != 0:
				why = fmt.Sprintf("hospital %s holds %d duplicates", h, l.Duplicates)
				return false
			case entries >= 0 && l.Entries != entries:
				why = fmt.Sprintf("hospital %s holds %d entries, another %d", h, l.Entries, entries)
				return false
			}
			entries = l.Entries
		}
		return true
	}, func() string { return why })
}

// checkNewLeader: every hospital but the old leader names one same leader,
// which is neither the old one nor nobody.
func (ru *run) checkNewLeader(ctx context.Context) error {
	old := ru.leader
	var why string
	return ru.wait(ctx, func() bool {
		next := ""
		for h := range ru.setup {
			if h == old {
				continue
			}
			e, ok := ru.events.latest(eventKey("leader", h, "", ""))
			switch {
			case !ok:
				why = fmt.Sprintf("hospital %s names no leader yet", h)
				return false
			case e.Value == old || e.Value == "nobody":
				why = fmt.Sprintf("hospital %s still names %s", h, e.Value)
				return false
			case next != "" && e.Value != next:
				why = fmt.Sprintf("hospitals name %s and %s", next, e.Value)
				return false
			}
			next = e.Value
		}
		return next != ""
	}, func() string { return why })
}

// call sends one request and decodes the simulator's {data, error} answer
// into data, when data is not nil.
func (r *Runner) call(ctx context.Context, method, path string, body, data any) error {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, r.base+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := r.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var answer struct {
		Data  json.RawMessage `json:"data"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponse)).Decode(&answer); err != nil {
		return fmt.Errorf("%s %s: answer %d is not the simulator's JSON", method, path, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK || answer.Error != nil {
		msg := "no message"
		if answer.Error != nil {
			msg = printable(answer.Error.Message)
		}
		return fmt.Errorf("%s %s: %d: %s", method, path, resp.StatusCode, msg)
	}
	if data == nil {
		return nil
	}
	return json.Unmarshal(answer.Data, data)
}

// printable keeps what the simulator said readable and harmless on a terminal.
func printable(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

// Event is one frame of the simulator's stream, as the run records it.
type Event struct {
	Time     time.Time `json:"time"`
	Type     string    `json:"type"`
	Hospital string    `json:"hospital"`
	Node     string    `json:"node"`
	Peer     string    `json:"peer"`
	State    string    `json:"state"`
	Value    string    `json:"value"`
}

func eventKey(typ, hospital, node, peer string) string {
	return typ + " " + hospital + "/" + node + ">" + peer
}

// stream keeps the latest event of each thing, from the simulator's snapshot
// then its live changes.
type stream struct {
	mu     sync.Mutex
	last   map[string]Event
	notify chan struct{} // closed on the next change
	err    error
	stop   func()
	// timeline is every frame received, oldest first, for the report
	// (#123); at most maxTimeline, then dropped counts the rest.
	timeline []Event
	dropped  int
}

func (r *Runner) open(ctx context.Context) (*stream, error) {
	ctx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.base+"/api/events", nil)
	if err != nil {
		cancel()
		return nil, err
	}
	resp, err := r.http.Do(req)
	if err != nil {
		cancel()
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		cancel()
		return nil, fmt.Errorf("event stream: %d", resp.StatusCode)
	}
	s := &stream{last: map[string]Event{}, notify: make(chan struct{}), stop: cancel}
	go func() {
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 4096), 64<<10)
		for sc.Scan() {
			line, ok := strings.CutPrefix(sc.Text(), "data: ")
			if !ok {
				continue
			}
			var e Event
			if json.Unmarshal([]byte(line), &e) != nil {
				continue
			}
			s.put(e)
		}
		s.mu.Lock()
		s.err = errors.Join(errors.New("event stream closed"), sc.Err())
		close(s.notify)
		s.notify = make(chan struct{})
		s.mu.Unlock()
	}()
	return s, nil
}

func (s *stream) put(e Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last[eventKey(e.Type, e.Hospital, e.Node, e.Peer)] = e
	if len(s.timeline) < maxTimeline {
		s.timeline = append(s.timeline, e)
	} else {
		s.dropped++
	}
	close(s.notify)
	s.notify = make(chan struct{})
}

func (s *stream) changed() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.notify
}

// latest is the last event for key. A closed stream knows nothing current.
func (s *stream) latest(key string) (Event, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return Event{}, false
	}
	e, ok := s.last[key]
	return e, ok
}

// leader is the hospital every reporting hospital names as leader, or "" and why not.
func (s *stream) leader() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return "", s.err.Error()
	}
	got := ""
	for _, e := range s.last {
		if e.Type != "leader" {
			continue
		}
		if e.Value == "nobody" || got != "" && e.Value != got {
			return "", "the hospitals do not name one leader"
		}
		got = e.Value
	}
	if got == "" {
		return "", "no hospital named a leader yet"
	}
	if !hospitalName.MatchString(got) {
		return "", fmt.Sprintf("leader %.40q is not a hospital letter", got)
	}
	return got, ""
}

func (s *stream) close() { s.stop() }
