package peer

import (
	"strconv"
	"sync"
	"time"
)

// RequestsPerHour is how many requests one hospital may make to this peer
// port in any hour, before it is refused. It is a ceiling for a hospital that
// is hacked or broken, far above what a working one needs.
const RequestsPerHour = 3600

const (
	hour = time.Hour
	// A hospital that keeps asking is logged once in this time, with how many
	// requests were refused, so a flood cannot also fill the disk.
	logEvery = time.Minute
)

// quota counts the requests of each hospital over the last hour. The key is
// the name the signed list gives to the caller's key, never an address, so a
// hacked hospital cannot spend the budget of another, and cannot get a new one
// by changing address.
type quota struct {
	mu    sync.Mutex
	limit int
	now   func() time.Time
	seen  map[string]*tally
}

type tally struct {
	allowed []time.Time // when each request of the last hour was let in, oldest first
	noise   throttle
}

// throttle keeps a flood of refusals from becoming a flood of log lines.
type throttle struct {
	refused int // refused since the last log line
	logged  time.Time
}

// note counts one refusal. It says whether to write a log line now, and how
// many were refused since the last line.
func (t *throttle) note(now time.Time) (write bool, refused int) {
	t.refused++
	refused = t.refused
	if t.logged.IsZero() || now.Sub(t.logged) >= logEvery {
		t.logged = now
		t.refused = 0
		return true, refused
	}
	return false, refused
}

func newQuota(limit int) *quota {
	return &quota{limit: limit, now: time.Now, seen: map[string]*tally{}}
}

// verdict is the answer to one request.
type verdict struct {
	ok      bool
	wait    time.Duration // when to ask again
	log     bool          // whether to write a log line now
	refused int           // how many were refused since the last line
}

// ask counts one request of the hospital called who. A refused request is not
// counted, so it never grows the memory and never extends the wait.
func (q *quota) ask(who string) verdict {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.now()
	t := q.seen[who]
	if t == nil {
		t = &tally{}
		q.seen[who] = t
	}
	for len(t.allowed) > 0 && !t.allowed[0].After(now.Add(-hour)) {
		t.allowed = t.allowed[1:]
	}
	if len(t.allowed) < q.limit {
		t.allowed = append(t.allowed, now)
		return verdict{ok: true}
	}
	v := verdict{wait: t.allowed[0].Add(hour).Sub(now)}
	v.log, v.refused = t.noise.note(now)
	return v
}

// retryAfter is the Retry-After header for a refused request: whole seconds,
// at least one.
func (v verdict) retryAfter() string {
	return strconv.Itoa(int(v.wait/time.Second) + 1)
}
