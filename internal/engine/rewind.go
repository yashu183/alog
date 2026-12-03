package engine

import (
	"fmt"

	"alog/internal/brain"
	"strconv"
	"strings"
	"time"

	"alog/internal/effects"
	"alog/internal/record"
	"alog/internal/shadow"
	"alog/internal/store"
)

// readOnlyTools can't change files, so they never get a step snapshot.
var readOnlyTools = map[string]bool{
	"read": true, "grep": true, "glob": true, "ls": true, "webfetch": true, "websearch": true,
	"todowrite": true, "notebookread": true, "bashoutput": true, "toolsearch": true,
}

// StepRef is the side ref that keeps a turn's step snapshots.
func StepRef(session string, turn int) string {
	return "refs/alog/steps/" + strings.ReplaceAll(store.SafeName(session), ".", "_") + "/" + strconv.Itoa(turn)
}

// stepSnapshot records the work tree after one tool call, chained after the
// turn's previous step (or its start), without touching the main history.
func (e *Engine) stepSnapshot(s *store.SessionState, step int, tool string, ts time.Time) error {
	parent := ""
	last := 0
	for n, h := range s.Current.StepSnapshots {
		if n > last {
			last, parent = n, h
		}
	}
	if parent == "" {
		head, err := e.Repo.Head() // the turn's start
		if err != nil {
			return err
		}
		parent = head
	}
	msg := fmt.Sprintf("step %d: %s\n\nAlog-Kind: step\nAlog-Session: %s\nAlog-Turn: %d\nAlog-Step: %d\n",
		step, oneLine(tool), oneLine(s.Session), s.Turn, step)
	hash, err := e.Repo.SnapshotSide(msg, agentAuthor(s.Agent), parent, StepRef(s.Session, s.Turn))
	if err != nil || hash == "" {
		return err
	}
	if s.Current.StepSnapshots == nil {
		s.Current.StepSnapshots = map[int]string{}
	}
	s.Current.StepSnapshots[step] = hash
	return e.setNote(hash, record.Note{Kind: record.Step, Agent: s.Agent, Session: s.Session, Turn: s.Turn,
		Step: step, Tool: tool, EndedAt: ts, GitAfter: e.gitRef()})
}

// RewindResult describes what a rewind did.
type RewindResult struct {
	Saved   string   // snapshot of unrecorded changes taken first, if there were any
	Commit  string   // the rewind snapshot
	Written []string // files put back
	Deleted []string // files removed (they didn't exist at the target)
	// Node is the memory-graph node that is the head now: the code node of
	// the target's turn. Nil when the target isn't in the graph.
	Node *brain.Node
}

// Rewind puts the project's files back as they were at snapshot target.
// Unrecorded changes are snapshotted first, so the rewind itself can be
// rewound. Ignored files and the project's own .git are never touched.
func (e *Engine) Rewind(target string) (RewindResult, error) {
	unlock, err := e.Store.Lock()
	if err != nil {
		return RewindResult{}, err
	}
	defer unlock()

	var res RewindResult
	now := e.Now().UTC()
	if res.Saved, err = e.commit(gapMessage, gapAuthor, false, record.Note{Kind: record.Gap, EndedAt: now, GitAfter: e.gitRef()}); err != nil {
		return res, fmt.Errorf("saving the current state first: %w", err)
	}
	if res.Written, res.Deleted, err = e.Repo.Restore(target); err != nil {
		return res, err
	}
	short := target
	if len(short) > 7 {
		short = short[:7]
	}
	msg := fmt.Sprintf("Rewind to %s\n\nFiles put back as they were at snapshot %s.\n\nAlog-Kind: rewind\nAlog-Target: %s\n", short, target, target)
	if res.Commit, err = e.commit(msg, alogAuthor, true, record.Note{Kind: record.Rewind, Target: target, EndedAt: now, GitAfter: e.gitRef()}); err != nil {
		return res, err
	}
	res.Node, err = e.moveHeadTo(target)
	return res, err
}

// OpenTurns lists sessions with a turn in progress, so callers can refuse to
// rewind under a working agent.
func (e *Engine) OpenTurns() ([]store.SessionState, error) {
	all, err := e.Store.Sessions()
	var open []store.SessionState
	for _, s := range all {
		if s.Open {
			open = append(open, s)
		}
	}
	return open, err
}

// EffectsSince lists the flagged effects recorded after snapshot target
// (whose note is n), newest first: what a rewind to target can't undo. For a
// step snapshot, that means later steps of its turn plus every later turn.
func EffectsSince(entries []shadow.Entry, target string, n record.Note) []TurnEffects {
	var out []TurnEffects
	for _, en := range entries {
		note := record.Parse(en.Note)
		if n.Kind == record.Step && note.Kind == record.Turn && note.Session == n.Session && note.Turn == n.Turn {
			var later []effects.Effect
			for _, fx := range note.Effects {
				if fx.Step > n.Step {
					later = append(later, fx)
				}
			}
			if len(later) > 0 {
				note.Effects = later
				out = append(out, TurnEffects{Entry: en, Note: note})
			}
			break
		}
		if en.Hash == target {
			break
		}
		if len(note.Effects) > 0 {
			out = append(out, TurnEffects{Entry: en, Note: note})
		}
	}
	return out
}

// TurnEffects is a turn with flagged effects.
type TurnEffects struct {
	Entry shadow.Entry
	Note  record.Note
}
