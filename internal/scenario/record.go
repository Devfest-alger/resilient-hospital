package scenario

import (
	"context"
	"net/http"
	"slices"
	"time"
)

// maxTimeline bounds the frames one run keeps for the report (#123).
const maxTimeline = 20000

// Record is what one run saw: the frames of the simulator's event stream,
// the agreed lists before and after, and the actions it sent. The
// resilience report (#123) is built from it and from the action log.
type Record struct {
	Started time.Time
	Ended   time.Time
	// Hospitals are the simulator's own list, from GET /api/setup.
	Hospitals []string
	// Events are the stream's frames, including the snapshot of latest
	// states sent on connecting, in the order received.
	Events []Event
	// EventsDropped counts frames past maxTimeline, which were not kept.
	EventsDropped int
	Before        Agreed
	After         Agreed
	Actions       []SentAction
}

// Agreed is GET /api/check/duplicates, or why it could not be read.
type Agreed struct {
	Hospitals  map[string]AgreedList `json:"hospitals"`
	Duplicates int                   `json:"duplicates"`
	Same       bool                  `json:"same"`
	// Err is set when the check did not answer; nothing else is then known.
	Err string `json:"-"`
}

// AgreedList is one gateway's agreed list, as the check counts it.
type AgreedList struct {
	Entries    int `json:"entries"`
	Duplicates int `json:"duplicates"`
	// Missing is nil when the simulator does not report it.
	Missing *int   `json:"missing"`
	Error   string `json:"error"`
}

// SentAction is one action step the runner sent.
type SentAction struct {
	Step     int
	Do       string
	Hospital string
	Error    string // empty: the simulator said it worked
}

// begin records the start: the time, the hospitals and the agreed lists.
func (ru *run) begin(ctx context.Context) *Record {
	rec := &Record{Started: time.Now().UTC()}
	for h := range ru.setup {
		rec.Hospitals = append(rec.Hospitals, h)
	}
	slices.Sort(rec.Hospitals)
	rec.Before = ru.agreed(ctx)
	return rec
}

// finish records the end, even when a step failed or the scenario ran out
// of time: the agreed lists are read with their own limit.
func (ru *run) finish(ctx context.Context, rec *Record) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	rec.After = ru.agreed(ctx)
	rec.Ended = time.Now().UTC()
	ru.events.mu.Lock()
	rec.Events = slices.Clone(ru.events.timeline)
	rec.EventsDropped = ru.events.dropped
	ru.events.mu.Unlock()
}

func (ru *run) agreed(ctx context.Context) Agreed {
	var a Agreed
	if err := ru.r.call(ctx, http.MethodGet, "/api/check/duplicates", nil, &a); err != nil {
		return Agreed{Err: err.Error()}
	}
	return a
}

// leaderOr names the hospital a step acted on: the leader once resolved.
func (ru *run) leaderOr(h string) string {
	if h == Leader {
		return ru.leader
	}
	return h
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return printable(err.Error())
}
