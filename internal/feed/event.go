// Package feed keeps the numbered events of a node and copies them between
// the nodes of one hospital, as in the shared contracts: each node writes
// its own feed, and its siblings read it with GET /feed?after=N.
package feed

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
)

// Limits, so that one node cannot flood another.
const (
	MaxData      = 64 << 10 // bytes of data in one event
	MaxPageBytes = 16 << 20 // bytes of one feed page
	MaxPageSize  = 500      // events in one feed page
)

// Event is one numbered change made on a node. Its JSON form is the one in
// the shared contracts.
type Event struct {
	Source  string          `json:"source"`
	Seq     int64           `json:"seq"`
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	At      string          `json:"at"`
	By      string          `json:"by"`
	To      []string        `json:"to"`
	Subject string          `json:"subject"`
	Data    json.RawMessage `json:"data"`
}

// Draft is what a caller gives to Append. The feed adds the rest.
type Draft struct {
	Type    string
	By      string
	To      []string
	Subject string
	Data    json.RawMessage
}

// Page is the answer to GET /feed.
type Page struct {
	Source string  `json:"source"`
	Events []Event `json:"events"`
	Next   int64   `json:"next"`
}

var (
	eventType = regexp.MustCompile(`^[a-z]+(\.[a-z_]+)+$`)
	label     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
)

// Source names a feed: hospital, node and life number. A rebuilt node
// starts a new life, so it never reuses an old seq.
func Source(hospital, node string, life int64) string {
	return fmt.Sprintf("%s.%s.%d", hospital, node, life)
}

// ParseSource splits a source. It accepts only a positive life number.
func ParseSource(s string) (hospital, node string, life int64, err error) {
	parts := strings.Split(s, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" {
		return "", "", 0, fmt.Errorf("source %q is not hospital.node.life", s)
	}
	life, err = strconv.ParseInt(parts[2], 10, 64)
	if err != nil || life <= 0 || strconv.FormatInt(life, 10) != parts[2] {
		return "", "", 0, fmt.Errorf("source %q has no valid life number", s)
	}
	return parts[0], parts[1], life, nil
}

// knownName reports whether name is a node or department of a hospital.
func knownName(name string) bool {
	return name == config.Gateway || slices.Contains(config.Departments, name)
}

// check reports the first problem of a draft.
func (d *Draft) check() error {
	if !eventType.MatchString(d.Type) {
		return fmt.Errorf("event type %q is not like \"request.created\"", d.Type)
	}
	if !label.MatchString(d.By) {
		return fmt.Errorf("by %q is not a staff number", d.By)
	}
	if !label.MatchString(d.Subject) {
		return fmt.Errorf("subject %q is not an identifier", d.Subject)
	}
	for _, to := range d.To {
		if !knownName(to) {
			return fmt.Errorf("to: unknown department %q", to)
		}
	}
	_, err := compactObject(d.Data)
	return err
}

// recipients returns to without repeats, with the gateway always included,
// so that a lost machine can be rebuilt from the gateway's copy.
func recipients(to []string) []string {
	out := make([]string, 0, len(to)+1)
	for _, name := range to {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	if !slices.Contains(out, config.Gateway) {
		out = append(out, config.Gateway)
	}
	return out
}

// compactObject checks that data is one JSON object of at most MaxData
// bytes and returns it without spaces. Empty data is the empty object.
func compactObject(data json.RawMessage) (json.RawMessage, error) {
	if len(data) == 0 {
		return json.RawMessage("{}"), nil
	}
	if len(data) > MaxData {
		return nil, fmt.Errorf("data is over %d bytes", MaxData)
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, data); err != nil {
		return nil, fmt.Errorf("data is not JSON: %w", err)
	}
	if buf.Len() == 0 || buf.Bytes()[0] != '{' {
		return nil, errors.New("data must be a JSON object")
	}
	return buf.Bytes(), nil
}

// checkReceived reports the first problem of an event received from source.
// Nothing a peer says is trusted: every field is checked again.
func checkReceived(e *Event, source string) error {
	if e.Source != source {
		return fmt.Errorf("event from %q in the feed of %q", e.Source, source)
	}
	if e.Seq <= 0 {
		return fmt.Errorf("seq %d is not positive", e.Seq)
	}
	if _, err := ulid.ParseStrict(e.ID); err != nil {
		return fmt.Errorf("seq %d: id %q: %w", e.Seq, e.ID, err)
	}
	if _, err := time.Parse(time.RFC3339, e.At); err != nil {
		return fmt.Errorf("seq %d: at %q is not an RFC 3339 time", e.Seq, e.At)
	}
	d := Draft{Type: e.Type, By: e.By, To: e.To, Subject: e.Subject, Data: e.Data}
	if err := d.check(); err != nil {
		return fmt.Errorf("seq %d: %w", e.Seq, err)
	}
	if !slices.Contains(e.To, config.Gateway) {
		return fmt.Errorf("seq %d is not addressed to the gateway", e.Seq)
	}
	data, err := compactObject(e.Data)
	if err != nil {
		return err
	}
	e.Data = data
	return nil
}
