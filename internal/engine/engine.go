// Package engine turns agent events into snapshots in the shadow repo.
package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"alog/internal/config"
	"alog/internal/effects"
	"alog/internal/event"
	"alog/internal/record"
	"alog/internal/redact"
	"alog/internal/shadow"
	"alog/internal/store"
)

// Engine processes events for one project.
type Engine struct {
	Store store.Store
	Repo  shadow.Repo
	Now   func() time.Time
	// OnTurnEnd, if set, is called after a turn is snapshotted, with the
	// snapshot's hash and its record. It runs while the project lock is held.
	OnTurnEnd func(hash string, n record.Note)
	// StepSnapshots snapshots after every tool call that may change files
	// (config "snapshot": "step"), on a side ref per turn.
	StepSnapshots bool
}

var (
	alogAuthor = shadow.Author{Name: "alog", Email: "alog@alog.local"}
	gapAuthor  = shadow.Author{Name: "unattributed", Email: "unattributed@alog.local"}
)

const gapMessage = `Changes made outside agent turns

Files changed between agent turns: by a person, another tool, or an agent
alog is not tracking.

Alog-Kind: gap
`

// Init sets up alog in root and records a baseline snapshot. Safe to run twice.
func Init(root string) (*Engine, error) { return InitFork(root, "") }

// InitFork is Init for a project created by `alog fork`: the baseline records
// where it came from ("<project dir>@<snapshot>").
func InitFork(root, forkOf string) (*Engine, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	st, err := store.Create(abs)
	if err != nil {
		return nil, err
	}
	if err := config.WriteDefault(st.Dir()); err != nil {
		return nil, err
	}
	repo, err := shadow.Init(st.RepoDir(), abs, []string{"/" + store.DirName + "/"})
	if err != nil {
		return nil, err
	}
	// Before the baseline, so alog's own .gitignore edit isn't reported as a gap later.
	if err := ensureGitignore(abs); err != nil {
		return nil, err
	}
	e := &Engine{Store: st, Repo: repo, Now: time.Now}
	if !repo.HasHead() {
		msg := "alog baseline\n\nSnapshot of the project when alog was initialised.\n\nAlog-Kind: baseline\n"
		if forkOf != "" {
			msg = "alog baseline (fork)\n\nForked from " + forkOf + ".\n\nAlog-Kind: baseline\nAlog-Fork-Of: " + oneLine(forkOf) + "\n"
		}
		note := record.Note{Kind: record.Baseline, EndedAt: e.Now().UTC(), GitAfter: e.gitRef(), ForkOf: forkOf}
		if _, err := e.commit(msg, alogAuthor, true, note); err != nil {
			return nil, err
		}
	}
	return e, nil
}

// Open finds the alog project containing start.
func Open(start string) (*Engine, error) {
	st, err := store.Find(start)
	if err != nil {
		return nil, err
	}
	return &Engine{
		Store: st,
		Repo:  shadow.Repo{GitDir: st.RepoDir(), WorkTree: st.Root},
		Now:   time.Now,
	}, nil
}

// Handle processes one event: updates session state, appends the event to the
// log and snapshots the work tree at turn boundaries. The event is always
// recorded, even when a snapshot fails.
func (e *Engine) Handle(ev event.Event) error {
	if err := ev.Normalize(e.Now()); err != nil {
		return err
	}
	// Secrets never reach the event log, the notes or commit messages.
	ev.Payload = redact.JSON(ev.Payload)
	unlock, err := e.Store.Lock()
	if err != nil {
		return err
	}
	defer unlock()

	s, err := e.Store.LoadSession(ev.Session)
	if err != nil {
		return err
	}
	if s.Agent == "" {
		s.Agent = ev.Agent
	}

	var snapErr error
	switch ev.Kind {
	case event.Prompt, event.TurnStart:
		if s.Open { // the previous turn never got a turn_end
			snapErr = errors.Join(snapErr, e.endTurn(s, "", ev.TS))
		}
		var p event.PromptPayload
		_ = json.Unmarshal(ev.Payload, &p)
		snapErr = errors.Join(snapErr, e.startTurn(s, p.Text, ev.TS))

	case event.ToolCall:
		if !s.Open {
			snapErr = e.startTurn(s, "", ev.TS)
		}
		var t event.ToolPayload
		_ = json.Unmarshal(ev.Payload, &t)
		if t.Name == "" {
			t.Name = "unknown"
		}
		if s.Current.Tools == nil {
			s.Current.Tools = map[string]int{}
		}
		s.Current.Tools[t.Name]++
		s.Step++
		if ev.Step == 0 {
			ev.Step = s.Step
		}
		if fx, ok := effects.Classify(t.Name, t.Input); ok {
			fx.Step = ev.Step
			s.Current.Effects = append(s.Current.Effects, fx)
		}

	case event.ToolResult:
		if ev.Step == 0 {
			ev.Step = s.Step
		}
		if e.StepSnapshots && s.Open {
			var t event.ToolPayload
			_ = json.Unmarshal(ev.Payload, &t)
			if !readOnlyTools[strings.ToLower(t.Name)] {
				snapErr = e.stepSnapshot(s, ev.Step, t.Name, ev.TS)
			}
		}

	case event.Decision:
		var d event.DecisionPayload
		if err := json.Unmarshal(ev.Payload, &d); err != nil || strings.TrimSpace(d.What) == "" {
			return errors.New("decision event needs a payload with \"what\"")
		}
		if s.Open {
			s.Current.Decisions = append(s.Current.Decisions, d)
		} else if s.LastCommit != "" {
			// Decisions extracted after the turn ended: add them to that turn's note.
			s.Last.Decisions = append(s.Last.Decisions, d)
			snapErr = e.setNote(s.LastCommit, s.Last)
		}

	case event.AgentMessage:
		var p event.AgentMessagePayload
		_ = json.Unmarshal(ev.Payload, &p)
		if s.Open && !p.Thinking && strings.TrimSpace(p.Text) != "" {
			s.Current.Summary = p.Text // the latest reply becomes the turn's summary
		}

	case event.TurnEnd:
		if s.Open {
			var p event.TurnEndPayload
			_ = json.Unmarshal(ev.Payload, &p)
			if p.SkipIfUnchanged {
				snapErr = e.endTurnIfChanged(s, p.Summary, ev.TS)
			} else {
				snapErr = e.endTurn(s, p.Summary, ev.TS)
			}
		}
	}
	s.UpdatedAt = ev.TS

	if ev.Turn == 0 {
		ev.Turn = s.Turn
	}
	if err := e.Store.AppendEvent(ev); err != nil {
		return errors.Join(err, snapErr)
	}
	if err := e.Store.SaveSession(s); err != nil {
		return errors.Join(err, snapErr)
	}
	return snapErr
}

// LogError records an error in .alog/errors.log.
func (e *Engine) LogError(err error) { e.Store.LogError(err) }

// startTurn records anything changed since the last snapshot as a gap commit,
// then opens a new turn.
func (e *Engine) startTurn(s *store.SessionState, prompt string, ts time.Time) error {
	ref := e.gitRef()
	_, err := e.commit(gapMessage, gapAuthor, false, record.Note{Kind: record.Gap, EndedAt: ts, GitAfter: ref})
	s.Turn++
	s.Open = true
	s.Step = 0
	s.Current = record.Note{
		Kind:      record.Turn,
		Agent:     s.Agent,
		Session:   s.Session,
		Turn:      s.Turn,
		Prompt:    prompt,
		StartedAt: ts,
		GitBefore: ref,
	}
	return err
}

// gitRef reports where the project's own git repo stands, or nil outside git.
func (e *Engine) gitRef() *record.GitRef {
	branch, head := shadow.ProjectHead(e.Store.Root)
	if branch == "" && head == "" {
		return nil
	}
	return &record.GitRef{Branch: branch, Head: head}
}

// endTurn snapshots the work tree as the agent's turn. A turn is committed even
// when no files changed, so question-only turns still show up in history.
func (e *Engine) endTurn(s *store.SessionState, summary string, ts time.Time) error {
	return e.finishTurn(s, summary, ts, true)
}

// endTurnIfChanged ends the turn like endTurn, but drops it (and gives its
// number back) when no file changed and nothing was decided.
func (e *Engine) endTurnIfChanged(s *store.SessionState, summary string, ts time.Time) error {
	return e.finishTurn(s, summary, ts, len(s.Current.Decisions) > 0)
}

func (e *Engine) finishTurn(s *store.SessionState, summary string, ts time.Time, keepEmpty bool) error {
	n := s.Current
	if summary != "" {
		n.Summary = summary
	}
	n.EndedAt = ts
	n.GitAfter = e.gitRef()
	hash, err := e.commit(turnMessage(n), agentAuthor(s.Agent), keepEmpty, n)
	if err == nil && hash == "" { // nothing changed: the turn never happened
		s.Turn--
		s.Open = false
		s.Current = record.Note{}
		return nil
	}
	s.Open = false
	s.LastCommit = hash
	s.Last = n
	s.Current = record.Note{}
	if err != nil || hash == "" {
		return err
	}
	linkErr := e.linkTurn(s, hash, n) // a graph problem never loses the snapshot
	if e.OnTurnEnd != nil {
		e.OnTurnEnd(hash, n)
	}
	return linkErr
}

// SetExtracted replaces the inferred decisions on the turn snapshotted as hash
// with ds, keeping the ones the agent logged itself, and records which
// extractor ran. Each new decision is also appended to the event log.
func (e *Engine) SetExtracted(hash, extractor string, ds []event.DecisionPayload) error {
	return e.SetExtractedTurn(hash, record.Note{}, extractor, ds)
}

// SetExtractedTurn is SetExtracted for a turn whose record was read earlier
// (n). If a forget rewrote the history meanwhile, the turn is found again by
// its session and number. If it was forgotten, there is nothing to save.
func (e *Engine) SetExtractedTurn(hash string, n record.Note, extractor string, ds []event.DecisionPayload) error {
	unlock, err := e.Store.Lock()
	if err != nil {
		return err
	}
	defer unlock()

	entry, err := e.Repo.Entry(hash)
	if err != nil && n.Session != "" && n.Turn > 0 {
		found, ferr := e.findTurn(n.Session, n.Turn)
		if ferr != nil || found == nil {
			return ferr
		}
		entry, hash, err = *found, found.Hash, nil
	}
	if err != nil {
		return err
	}
	n = record.Parse(entry.Note)
	if n.Kind != record.Turn {
		return fmt.Errorf("%s is not an agent turn", shortHash(hash))
	}
	var kept []event.DecisionPayload
	for _, d := range n.Decisions {
		if !d.Inferred() {
			kept = append(kept, d)
		}
	}
	n.Decisions = append(kept, ds...)
	n.Extracted = extractor
	if err := e.setNote(hash, n); err != nil {
		return err
	}

	for _, d := range ds {
		payload, err := json.Marshal(d)
		if err != nil {
			return err
		}
		ev := event.Event{Agent: n.Agent, Session: n.Session, Turn: n.Turn, Kind: event.Decision, Payload: payload}
		if err := ev.Normalize(e.Now()); err != nil {
			return err
		}
		if err := e.Store.AppendEvent(ev); err != nil {
			return err
		}
	}

	// Keep the session's copy of its last turn in step, so a later late
	// decision event doesn't overwrite these.
	s, err := e.Store.LoadSession(n.Session)
	if err != nil {
		return err
	}
	if s.LastCommit == hash {
		s.Last = n
		return e.Store.SaveSession(s)
	}
	return nil
}

// findTurn finds a session's turn in the history, or nil if it isn't there.
func (e *Engine) findTurn(session string, turn int) (*shadow.Entry, error) {
	entries, err := e.Repo.Log(0)
	if err != nil {
		return nil, err
	}
	for i := range entries {
		n := record.Parse(entries[i].Note)
		if n.Kind == record.Turn && n.Session == session && n.Turn == turn {
			return &entries[i], nil
		}
	}
	return nil, nil
}

func shortHash(h string) string {
	if len(h) > 7 {
		return h[:7]
	}
	return h
}

func (e *Engine) commit(msg string, a shadow.Author, allowEmpty bool, n record.Note) (string, error) {
	hash, _, err := e.Repo.Snapshot(msg, a, allowEmpty)
	if err != nil || hash == "" {
		return hash, err
	}
	return hash, e.setNote(hash, n)
}

func (e *Engine) setNote(hash string, n record.Note) error {
	data, err := json.Marshal(n)
	if err != nil {
		return err
	}
	return e.Repo.SetNote(hash, data)
}

func agentAuthor(agent string) shadow.Author {
	name := oneLine(agent)
	if name == "" {
		name = "agent"
	}
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteRune('-')
		}
	}
	return shadow.Author{Name: name, Email: b.String() + "@alog.local"}
}

// ensureGitignore keeps .alog/ out of the project's own git repo.
func ensureGitignore(root string) error {
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		return nil // not a git project
	}
	p := filepath.Join(root, ".gitignore")
	data, err := os.ReadFile(p)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, line := range strings.Split(string(data), "\n") {
		switch strings.TrimSpace(line) {
		case ".alog", ".alog/", "/.alog", "/.alog/":
			return nil
		}
	}
	prefix := ""
	if len(data) > 0 && !strings.HasSuffix(string(data), "\n") {
		prefix = "\n"
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintf(f, "%s.alog/\n", prefix)
	return err
}
