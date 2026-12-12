package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	// MaxActionLogBytes bounds the action log read. The simulator does not
	// rotate it (docs/simulator.md); past this, move it aside first.
	MaxActionLogBytes = 16 << 20
	maxLineBytes      = 16 << 10
	maxActions        = 100000
)

// Action is one line of the simulator's action log
// (demo/simulator/generated/actions.jsonl).
type Action struct {
	Time   time.Time `json:"time"`
	Action string    `json:"action"`
	Target string    `json:"target"`
	Detail string    `json:"detail,omitempty"`
	Error  string    `json:"error,omitempty"`
}

var (
	// The simulator's own action names and target shapes: hospital "B",
	// node "B/gateway", hospital link "A-B", department link "A/x-y".
	knownActions = map[string]bool{"stop": true, "start": true, "power-cut": true, "delete": true,
		"cut": true, "restore": true, "loss": true, "delay": true}
	actionTarget = regexp.MustCompile(`^[A-Z](/[a-z]{1,32}(-[a-z]{1,32})?|-[A-Z])?$`)
)

// ReadActions reads the action log at path. It must be a regular file, not
// a symlink, at most MaxActionLogBytes.
func ReadActions(path string) ([]Action, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("action log %.200q: not a regular file", path)
	}
	if fi.Size() > MaxActionLogBytes {
		return nil, fmt.Errorf("action log %.200q: larger than %d bytes", path, MaxActionLogBytes)
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if now, err := f.Stat(); err != nil || !os.SameFile(fi, now) {
		return nil, fmt.Errorf("action log %.200q changed while opening it", path)
	}
	return ParseActions(f)
}

// ParseActions reads the action log strictly: one JSON object per line,
// known fields, known actions and target shapes only, bounded in size,
// line length and count. Any fault refuses the whole log.
func ParseActions(r io.Reader) ([]Action, error) {
	raw, err := io.ReadAll(io.LimitReader(r, MaxActionLogBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxActionLogBytes {
		return nil, fmt.Errorf("action log larger than %d bytes", MaxActionLogBytes)
	}
	if len(raw) == 0 {
		return []Action{}, nil
	}
	if raw[len(raw)-1] != '\n' {
		return nil, errors.New("action log: the last line is not complete")
	}
	lines := bytes.Split(raw[:len(raw)-1], []byte("\n"))
	if len(lines) > maxActions {
		return nil, fmt.Errorf("action log: more than %d actions", maxActions)
	}
	out := make([]Action, 0, len(lines))
	for i, line := range lines {
		a, err := parseLine(line)
		if err != nil {
			return nil, fmt.Errorf("action log line %d: %w", i+1, err)
		}
		out = append(out, a)
	}
	return out, nil
}

func parseLine(line []byte) (Action, error) {
	if len(line) == 0 {
		return Action{}, errors.New("empty")
	}
	if len(line) > maxLineBytes {
		return Action{}, fmt.Errorf("longer than %d bytes", maxLineBytes)
	}
	if !utf8.Valid(line) {
		return Action{}, errors.New("not UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	var a Action
	if err := dec.Decode(&a); err != nil {
		return Action{}, fmt.Errorf("not an action: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return Action{}, errors.New("more than one JSON value")
	}
	switch {
	case a.Time.IsZero():
		return Action{}, errors.New("no time")
	case !knownActions[a.Action]:
		return Action{}, fmt.Errorf("unknown action %.40q", a.Action)
	case !actionTarget.MatchString(a.Target):
		return Action{}, fmt.Errorf("target %.40q is not a hospital, node or link", a.Target)
	}
	a.Time = a.Time.UTC()
	return a, nil
}
