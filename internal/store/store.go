// Package store manages the .alog directory: event log, session state and locking.
package store

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"alog/internal/event"
	"alog/internal/record"
)

// DirName is the per-project alog directory.
const DirName = ".alog"

// ErrNotInitialized means no .alog directory was found.
var ErrNotInitialized = errors.New("alog is not initialised here (run `alog init`)")

// Store is the .alog directory of one project.
type Store struct {
	Root string // project root (the shadow repo's work tree)
}

func (s Store) Dir() string         { return filepath.Join(s.Root, DirName) }
func (s Store) RepoDir() string     { return filepath.Join(s.Dir(), "repo") }
func (s Store) EventsDir() string   { return filepath.Join(s.Dir(), "events") }
func (s Store) SessionsDir() string { return filepath.Join(s.Dir(), "sessions") }

// Create makes the .alog directory structure under root.
func Create(root string) (Store, error) {
	s := Store{Root: root}
	for _, d := range []string{s.Dir(), s.EventsDir(), s.SessionsDir()} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return s, err
		}
	}
	return s, nil
}

// Find walks up from start looking for an initialised .alog directory.
func Find(start string) (Store, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return Store{}, err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, DirName, "repo", "HEAD")); err == nil {
			return Store{Root: dir}, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return Store{}, ErrNotInitialized
		}
		dir = parent
	}
}

// SessionState is what alog remembers about a session between hook calls.
type SessionState struct {
	Session    string      `json:"session"`
	Agent      string      `json:"agent"`
	Turn       int         `json:"turn"` // number of the current (or last) turn
	Open       bool        `json:"open"` // a turn is in progress
	Step       int         `json:"step"` // tool calls so far in the current turn
	Current    record.Note `json:"current"`
	LastCommit string      `json:"last_commit,omitempty"` // commit of the last finished turn
	Last       record.Note `json:"last"`                  // note of the last finished turn
	UpdatedAt  time.Time   `json:"updated_at,omitzero"`   // when the last event arrived
	// Graph and Node bind the session to the memory graph: the repo graph it
	// works in and the node its last turn created (or the head it started at).
	Graph string `json:"graph,omitempty"`
	Node  string `json:"node,omitempty"`
	// Branch is the branch of Graph its turns extend (by id, since several
	// branches can end at one node). Empty before its first turn there.
	Branch string `json:"branch,omitempty"`
}

// Sessions returns every session's state, most recently active first.
func (s Store) Sessions() ([]SessionState, error) {
	entries, err := os.ReadDir(s.SessionsDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []SessionState
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.SessionsDir(), e.Name()))
		if err != nil {
			continue
		}
		var st SessionState
		if json.Unmarshal(data, &st) == nil && st.Session != "" {
			out = append(out, st)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}

// SafeName makes s usable as a file name (and a git ref component).
func SafeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	out := b.String()
	if out == "" || out == "." || out == ".." {
		out = "_"
	}
	return out
}

func (s Store) sessionPath(id string) string {
	return filepath.Join(s.SessionsDir(), SafeName(id)+".json")
}

// LoadSession returns the saved state, or a fresh one for a new session.
func (s Store) LoadSession(id string) (*SessionState, error) {
	data, err := os.ReadFile(s.sessionPath(id))
	if errors.Is(err, fs.ErrNotExist) {
		return &SessionState{Session: id}, nil
	}
	if err != nil {
		return nil, err
	}
	var st SessionState
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("reading session %s: %w", id, err)
	}
	return &st, nil
}

// SaveSession writes session state atomically.
func (s Store) SaveSession(st *SessionState) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	p := s.sessionPath(st.Session)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// AppendEvent appends one event to the session's JSONL log.
func (s Store) AppendEvent(ev event.Event) error {
	line, err := json.Marshal(ev) // RawMessage payloads are compacted, so one line per event
	if err != nil {
		return err
	}
	p := filepath.Join(s.EventsDir(), SafeName(ev.Session)+".jsonl")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

// ReplaceEvents rewrites a session's event log with events (for forget). The
// old file is replaced in one rename, so it's never half-written.
func (s Store) ReplaceEvents(session string, events []event.Event) error {
	p := filepath.Join(s.EventsDir(), SafeName(session)+".jsonl")
	var buf []byte
	for _, ev := range events {
		line, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		buf = append(append(buf, line...), '\n')
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, buf, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// ReadEvents returns a session's events in the order they were recorded.
// Unreadable lines are skipped; a session with no log gives no events.
func (s Store) ReadEvents(session string) ([]event.Event, error) {
	f, err := os.Open(filepath.Join(s.EventsDir(), SafeName(session)+".jsonl"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var events []event.Event
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			var ev event.Event
			if json.Unmarshal(line, &ev) == nil {
				events = append(events, ev)
			}
		}
		if err != nil {
			break
		}
	}
	return events, nil
}

// LogError appends an error to .alog/errors.log. Hooks report problems here
// instead of failing the agent.
func (s Store) LogError(err error) {
	f, ferr := os.OpenFile(filepath.Join(s.Dir(), "errors.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if ferr != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().UTC().Format(time.RFC3339), strings.ReplaceAll(err.Error(), "\n", " | "))
}

// Lock takes an exclusive lock on the store. All writers share one shadow repo,
// so concurrent hook calls (even from different sessions) are serialised.
func (s Store) Lock() (unlock func(), err error) {
	return LockPath(filepath.Join(s.Dir(), "lock"))
}

// LockPath takes an exclusive lock on the file at path, creating it if needed.
func LockPath(path string) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		_ = unlockFile(f)
		_ = f.Close()
	}, nil
}
