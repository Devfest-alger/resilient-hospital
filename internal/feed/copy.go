package feed

import (
	"context"
	"strings"
)

// CopyPage is the answer to GET /copy: events the gateway received from a
// node, so that a replaced machine can rebuild itself (M1-15). Next is the
// gateway's own position, not a seq.
type CopyPage struct {
	Events []Event `json:"events"`
	Next   int64   `json:"next"`
}

// copyPage returns what this node received from node, after position
// `after`, in the order it was received.
func (l *Log) copyPage(ctx context.Context, node string, after int64, limit int) (CopyPage, error) {
	page := CopyPage{Events: []Event{}, Next: after}
	hospital, _, _ := strings.Cut(l.source, ".")
	prefix := hospital + "." + node + "."
	rows, err := l.db.QueryContext(ctx,
		`SELECT rowid, source, seq, id, type, at, by, "to", subject, data FROM received
		 WHERE rowid > ? AND substr(source, 1, ?) = ? ORDER BY rowid LIMIT ?`,
		after, len(prefix), prefix, limit)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var pos int64
		var source string
		e, err := scanEvent(scanFunc(func(dest ...any) error {
			return rows.Scan(append([]any{&pos, &source}, dest...)...)
		}))
		if err != nil {
			return page, err
		}
		e.Source = source
		page.Events = append(page.Events, e)
		page.Next = pos
	}
	return page, rows.Err()
}

type scanFunc func(...any) error

func (f scanFunc) Scan(dest ...any) error { return f(dest...) }
