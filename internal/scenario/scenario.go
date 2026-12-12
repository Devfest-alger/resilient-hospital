// Package scenario replays a failure of the demo the same way every time and
// checks the expected result automatically (#122). A scenario is a YAML file:
// steps, then the expected result. The runner drives the simulator (#120)
// through its HTTP API on 127.0.0.1 only; it never runs a program itself.
//
// Scenario files are input: they are checked strictly before anything runs.
// Unknown fields, unknown step kinds, names that are not hospital letters or
// node names, too many steps and unbounded waits are all refused.
package scenario

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"go.yaml.in/yaml/v3"
)

// Limits on one file.
const (
	maxFileSize  = 64 << 10
	maxSteps     = 50
	maxExpect    = 20
	maxWithin    = 10 * time.Minute
	minWithin    = 10 * time.Millisecond
	maxScenario  = 30 * time.Minute
	defScenario  = 10 * time.Minute
	defCheck     = 30 * time.Second
	defAction    = 3 * time.Minute
	maxHospitals = 26
)

// Leader stands for the hospital that leads the agreement when a step first
// names it. It stays that hospital for the rest of the scenario, so the
// crashed leader can be started again after another one took over.
const Leader = "leader"

// File is one scenario.
type File struct {
	Name  string `yaml:"name"`
	About string `yaml:"about"`
	// Blocked, when set, says why the scenario cannot run yet: the runner
	// checks the file but runs nothing and reports it as blocked, not passed.
	Blocked string `yaml:"blocked"`
	// Destroys must be true for a scenario that deletes a hospital. Such
	// scenarios run last when every scenario runs.
	Destroys bool   `yaml:"destroys"`
	Timeout  string `yaml:"timeout"`
	Steps    []Step `yaml:"steps"`
	Expect   []Step `yaml:"expect"`

	timeout time.Duration
}

// Step is one action (Do) or one check (Check). Only the fields its kind
// uses may be set.
type Step struct {
	Name         string   `yaml:"name"`
	Do           string   `yaml:"do"`
	Check        string   `yaml:"check"`
	Hospital     string   `yaml:"hospital"`
	Node         string   `yaml:"node"`
	Peer         string   `yaml:"peer"`
	Percent      *int     `yaml:"percent"`
	Milliseconds *int     `yaml:"milliseconds"`
	For          string   `yaml:"for"`
	Within       string   `yaml:"within"`
	Type         string   `yaml:"type"`
	State        string   `yaml:"state"`
	Value        string   `yaml:"value"`
	Hospitals    []string `yaml:"hospitals"`

	within time.Duration // parsed Within, or For for a wait
}

// field names, as in the YAML, for the per-kind allow-list.
const (
	fHospital  = "hospital"
	fNode      = "node"
	fPeer      = "peer"
	fPercent   = "percent"
	fMs        = "milliseconds"
	fFor       = "for"
	fWithin    = "within"
	fType      = "type"
	fState     = "state"
	fValue     = "value"
	fHospitals = "hospitals"
)

// kind says which fields a step kind needs and which it may have.
type kind struct {
	required []string
	optional []string
}

// actions are the step kinds that change the demo, each one simulator route.
var actions = map[string]kind{
	"stop-hospital":           {required: []string{fHospital}, optional: []string{fWithin}},
	"start-hospital":          {required: []string{fHospital}, optional: []string{fWithin}},
	"delete-hospital":         {required: []string{fHospital}, optional: []string{fWithin}},
	"stop-node":               {required: []string{fHospital, fNode}, optional: []string{fWithin}},
	"start-node":              {required: []string{fHospital, fNode}, optional: []string{fWithin}},
	"power-cut":               {required: []string{fHospital, fNode}, optional: []string{fWithin}},
	"cut-link":                {required: []string{fHospital, fPeer}, optional: []string{fWithin}},
	"restore-link":            {required: []string{fHospital, fPeer}, optional: []string{fWithin}},
	"loss":                    {required: []string{fHospital, fPeer, fPercent}, optional: []string{fWithin}},
	"delay":                   {required: []string{fHospital, fPeer, fMs}, optional: []string{fWithin}},
	"cut-department-link":     {required: []string{fHospital, fNode, fPeer}, optional: []string{fWithin}},
	"restore-department-link": {required: []string{fHospital, fNode, fPeer}, optional: []string{fWithin}},
	"wait":                    {required: []string{fFor}},
}

// checks are the step kinds that only look.
var checks = map[string]kind{
	// state: the latest value the simulator's stream holds for one thing.
	"state": {required: []string{fType, fHospital}, optional: []string{fNode, fPeer, fState, fValue, fWithin}},
	// agreed: no entry twice, and the named gateways (or all) hold the same list.
	"agreed": {optional: []string{fHospitals, fWithin}},
	// new-leader: every other hospital follows one leader that is not Leader.
	"new-leader": {optional: []string{fWithin}},
}

// states each stream type may be checked for. Types with a value instead
// of a state map to nil.
var states = map[string][]string{
	"node":         {"running", "exited", "stopped", "missing", "created", "paused"},
	"department":   {"reachable", "unreachable"},
	"reachability": {"reachable", "unreachable"},
	"agreement":    {"voting", "catching up"},
	"leader":       nil,
	"queue":        nil,
}

var (
	scenarioName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	hospitalName = regexp.MustCompile(`^[A-Z]$`)
	nodeName     = regexp.MustCompile(`^[a-z]{1,32}$`)
	valueText    = regexp.MustCompile(`^[A-Za-z0-9]{1,32}$`)
	// Text printed to the terminal: no control characters, so a file cannot
	// move the cursor or rewrite earlier lines.
	label = regexp.MustCompile(`^[A-Za-z0-9 ,.;:'()|/+=_-]{1,120}$`)
	prose = regexp.MustCompile(`^[A-Za-z0-9 ,.;:'()|/+=_#-]{0,600}$`)
)

// ValidName says whether name may name a scenario, and so a file.
func ValidName(name string) bool { return scenarioName.MatchString(name) }

// Load reads dir/name.yaml. name is checked before it becomes a path.
func Load(dir, name string) (*File, error) {
	if !ValidName(name) {
		return nil, fmt.Errorf("scenario name %.40q: lowercase letters, digits and dashes only", name)
	}
	f, err := os.Open(filepath.Join(dir, name+".yaml"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return nil, err
	}
	s, err := Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("scenario %s: %w", name, err)
	}
	if s.Name != name {
		return nil, fmt.Errorf("scenario %s: name: %q must match the file name", name, s.Name)
	}
	return s, nil
}

// LoadAll reads every scenario in dir: the ones that destroy a hospital last,
// each group by name.
func LoadAll(dir string) ([]*File, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return nil, err
	}
	var all []*File
	for _, p := range paths {
		f, err := Load(dir, filepath.Base(p[:len(p)-len(".yaml")]))
		if err != nil {
			return nil, err
		}
		all = append(all, f)
	}
	if len(all) == 0 {
		return nil, fmt.Errorf("no scenario in %s", dir)
	}
	slices.SortStableFunc(all, func(a, b *File) int {
		if a.Destroys != b.Destroys {
			if a.Destroys {
				return 1
			}
			return -1
		}
		return 0
	})
	return all, nil
}

// Parse decodes and checks one scenario.
func Parse(raw []byte) (*File, error) {
	if len(raw) > maxFileSize {
		return nil, fmt.Errorf("file larger than %d bytes", maxFileSize)
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	var f File
	if err := dec.Decode(&f); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("the file is empty")
		}
		return nil, err
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("one YAML document only")
	}
	if err := f.check(); err != nil {
		return nil, err
	}
	return &f, nil
}

func (f *File) check() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if !scenarioName.MatchString(f.Name) {
		bad("name: %.40q: lowercase letters, digits and dashes, at most 64", f.Name)
	}
	if !prose.MatchString(f.About) {
		bad("about: letters, digits and simple punctuation only, at most 600")
	}
	if !prose.MatchString(f.Blocked) {
		bad("blocked: letters, digits and simple punctuation only, at most 600")
	}
	f.timeout = defScenario
	if f.Timeout != "" {
		d, err := time.ParseDuration(f.Timeout)
		if err != nil || d < minWithin || d > maxScenario {
			bad("timeout: %.40q must be a duration up to %v", f.Timeout, maxScenario)
		}
		f.timeout = d
	}
	if len(f.Steps) == 0 || len(f.Steps) > maxSteps {
		bad("steps: 1 to %d required, got %d", maxSteps, len(f.Steps))
	}
	if len(f.Expect) == 0 || len(f.Expect) > maxExpect {
		bad("expect: 1 to %d required, got %d", maxExpect, len(f.Expect))
	}
	leader := false // a step named Leader before this one
	for i := range f.Steps {
		if err := f.Steps[i].check(false, f.Destroys, &leader); err != nil {
			bad("step %d: %w", i+1, err)
		}
	}
	for i := range f.Expect {
		if err := f.Expect[i].check(true, f.Destroys, &leader); err != nil {
			bad("expect %d: %w", i+1, err)
		}
	}
	return errors.Join(errs...)
}

// set lists the fields this step has.
func (s *Step) set() map[string]bool {
	return map[string]bool{
		fHospital: s.Hospital != "", fNode: s.Node != "", fPeer: s.Peer != "",
		fPercent: s.Percent != nil, fMs: s.Milliseconds != nil, fFor: s.For != "",
		fWithin: s.Within != "", fType: s.Type != "", fState: s.State != "",
		fValue: s.Value != "", fHospitals: s.Hospitals != nil,
	}
}

func (s *Step) check(expectOnly, destroys bool, leader *bool) error {
	if !label.MatchString(s.Name) {
		return fmt.Errorf("name: required, letters, digits and simple punctuation, at most 120")
	}
	var k kind
	var ok bool
	switch {
	case s.Do != "" && s.Check != "":
		return fmt.Errorf("%q: do or check, not both", s.Name)
	case s.Do != "":
		if expectOnly {
			return fmt.Errorf("%q: the expected result only checks, it does nothing", s.Name)
		}
		if k, ok = actions[s.Do]; !ok {
			return fmt.Errorf("%q: unknown action %.40q", s.Name, s.Do)
		}
	case s.Check != "":
		if k, ok = checks[s.Check]; !ok {
			return fmt.Errorf("%q: unknown check %.40q", s.Name, s.Check)
		}
	default:
		return fmt.Errorf("%q: do or check required", s.Name)
	}
	has := s.set()
	for _, f := range k.required {
		if !has[f] {
			return fmt.Errorf("%q: %s required", s.Name, f)
		}
	}
	for f, on := range has {
		if on && !slices.Contains(k.required, f) && !slices.Contains(k.optional, f) {
			return fmt.Errorf("%q: %s does not belong to %s%s", s.Name, f, s.Do, s.Check)
		}
	}
	if s.Hospital != "" && !hospitalName.MatchString(s.Hospital) && s.Hospital != Leader {
		return fmt.Errorf("%q: hospital %.40q: one capital letter, or %s", s.Name, s.Hospital, Leader)
	}
	if s.Hospital == Leader {
		*leader = true
	}
	if s.Do == "delete-hospital" {
		if !destroys {
			return fmt.Errorf("%q: deleting a hospital needs destroys: true", s.Name)
		}
		if s.Hospital == Leader {
			return fmt.Errorf("%q: name the hospital to delete", s.Name)
		}
	}
	if s.Node != "" && !nodeName.MatchString(s.Node) {
		return fmt.Errorf("%q: node %.40q: lowercase letters only", s.Name, s.Node)
	}
	if s.Peer != "" {
		// A peer is a node beside s.Node in one hospital, or another hospital.
		department := s.Do == "cut-department-link" || s.Do == "restore-department-link" || s.Type == "department"
		if department && !nodeName.MatchString(s.Peer) || !department && !hospitalName.MatchString(s.Peer) {
			return fmt.Errorf("%q: peer %.40q is not a node or hospital name", s.Name, s.Peer)
		}
		if s.Peer == s.Hospital || s.Peer == s.Node {
			return fmt.Errorf("%q: a link needs two different ends", s.Name)
		}
	}
	if s.Percent != nil && (*s.Percent < 1 || *s.Percent > 99) {
		return fmt.Errorf("%q: percent: 1 to 99", s.Name)
	}
	if s.Milliseconds != nil && (*s.Milliseconds < 0 || *s.Milliseconds > 10000) {
		return fmt.Errorf("%q: milliseconds: 0 to 10000", s.Name)
	}
	if len(s.Hospitals) > maxHospitals {
		return fmt.Errorf("%q: at most %d hospitals", s.Name, maxHospitals)
	}
	for _, h := range s.Hospitals {
		if !hospitalName.MatchString(h) {
			return fmt.Errorf("%q: hospital %.40q: one capital letter", s.Name, h)
		}
	}
	if s.Check == "new-leader" && !*leader {
		return fmt.Errorf("%q: a new leader needs an earlier step naming the %s", s.Name, Leader)
	}
	if s.Check == "state" {
		if err := s.checkState(); err != nil {
			return fmt.Errorf("%q: %w", s.Name, err)
		}
	}
	return s.checkTime()
}

func (s *Step) checkState() error {
	allowed, ok := states[s.Type]
	if !ok {
		return fmt.Errorf("type %.40q is not one the stream shows", s.Type)
	}
	switch s.Type {
	case "node", "department":
		if s.Node == "" || s.Peer != "" {
			return fmt.Errorf("type %s needs node, not peer", s.Type)
		}
	case "reachability", "queue":
		if s.Peer == "" || s.Node != "" {
			return fmt.Errorf("type %s needs peer, not node", s.Type)
		}
	default:
		if s.Node != "" || s.Peer != "" {
			return fmt.Errorf("type %s has neither node nor peer", s.Type)
		}
	}
	if allowed == nil {
		if s.State != "" || !valueText.MatchString(s.Value) {
			return fmt.Errorf("type %s needs value (letters or digits), not state", s.Type)
		}
		return nil
	}
	if s.Value != "" || !slices.Contains(allowed, s.State) {
		return fmt.Errorf("type %s needs state, one of %v", s.Type, allowed)
	}
	return nil
}

func (s *Step) checkTime() error {
	text, def := s.Within, defCheck
	if s.Do != "" {
		def = defAction
	}
	if s.Do == "wait" {
		text = s.For
	}
	s.within = def
	if text == "" {
		return nil
	}
	d, err := time.ParseDuration(text)
	if err != nil || d < minWithin || d > maxWithin {
		return fmt.Errorf("%q: %.40q must be a duration from %v to %v", s.Name, text, minWithin, maxWithin)
	}
	s.within = d
	return nil
}
