package simulator

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// Entry is one action, as the report (#123) reads it.
type Entry struct {
	Time   time.Time `json:"time"`
	Action string    `json:"action"`
	Target string    `json:"target"`
	Detail string    `json:"detail,omitempty"`
	Error  string    `json:"error,omitempty"` // empty: it worked
}

// ActionLog appends every action to a file, one JSON line each, and keeps
// them in memory for the API.
type ActionLog struct {
	path    string
	mu      sync.Mutex
	file    *os.File
	entries []Entry
}

// maxEntries bounds what the API keeps in memory; the file keeps all.
const maxEntries = 10000

// OpenActionLog opens the file for appending and reads what it holds.
func OpenActionLog(path string) (*ActionLog, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	l := &ActionLog{path: path, file: f}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e Entry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			f.Close()
			return nil, fmt.Errorf("corrupt action log: %w", err)
		}
		l.keep(e)
	}
	if err := sc.Err(); err != nil {
		f.Close()
		return nil, fmt.Errorf("read the action log: %w", err)
	}
	return l, nil
}

func (l *ActionLog) keep(e Entry) {
	l.entries = append(l.entries, e)
	if len(l.entries) > maxEntries {
		l.entries = slices.Delete(l.entries, 0, len(l.entries)-maxEntries)
	}
}

// Add writes one entry. The file is synced, so an entry survives a crash of
// the simulator.
func (l *ActionLog) Add(e Entry) error {
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, err := l.file.Write(append(raw, '\n')); err != nil {
		return err
	}
	if err := l.file.Sync(); err != nil {
		return err
	}
	l.keep(e)
	return nil
}

// Entries returns a copy of the entries, oldest first.
func (l *ActionLog) Entries() []Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.entries)
}

// Close closes the file.
func (l *ActionLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.file.Close()
}
