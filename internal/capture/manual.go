package capture

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"alog/internal/brain"
	"alog/internal/event"
	"alog/internal/store"
)

// Manual mode in Claude Code. The hooks save no turns. Instead, each session
// gets a chat key on its folder's decision graph when it starts, so the
// checkpoints the user asks for land in one graph per project, whatever the
// session.
//
//   - The folder is the alog project holding the session's directory, else
//     the directory itself.
//   - Its decision graph lives in the home space named after the folder, not
//     in the project's own space (.alog/brain), which holds the code graphs:
//     a git branch, a rewind or a code turn never touches it, and choosing a
//     decision direction never moves code.
//   - A session keeps its key when it's resumed, cleared or compacted. A new
//     session starts at the graph's selected direction.
//   - A session with no folder gets no key: its first checkpoint, once the
//     user confirms one, starts a graph in the Chats space.

// DecisionGraphName is the name of a folder's decision graph.
const DecisionGraphName = "Decisions"

// decisionIndex remembers each folder's decision graph and each session's key.
type decisionIndex struct {
	Folders  map[string]decisionGraph `json:"folders,omitempty"`
	Sessions map[string]string        `json:"sessions,omitempty"` // agent-session → chat key
}

type decisionGraph struct {
	Space string `json:"space"` // space directory
	Graph string `json:"graph"`
}

func indexPath(home string) string { return filepath.Join(home, "decision-graphs.json") }

// ProjectFolder is the folder whose decision graph a session in cwd uses:
// the alog project holding cwd, else cwd.
func ProjectFolder(cwd string) string {
	if st, err := store.Find(cwd); err == nil {
		return st.Root
	}
	if abs, err := filepath.Abs(cwd); err == nil {
		return abs
	}
	return filepath.Clean(cwd)
}

// ManualStart is what a Claude Code session reads when it starts in manual
// mode: its chat key on its folder's decision graph and that graph's current
// state, or, with no folder, how to start a graph.
type ManualStart struct {
	Space, Graph, Key string
	Context           string // the text for the session's context
}

// StartManual gives the session of ev its key on its folder's decision graph,
// making the graph on first use.
func StartManual(home string, ev event.Event) (ManualStart, error) {
	cwd := ev.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	folder := ProjectFolder(cwd)
	if SpaceName(folder) == ScratchSpace {
		return ManualStart{Context: "alog (manual mode): this session has no project folder, so it has no decision graph yet. Nothing is saved unless the user asks for a checkpoint: then call checkpoint with no key and graph set to a short name for the idea. alog starts the graph and gives the session its key."}, nil
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return ManualStart{}, err
	}
	unlock, err := store.LockPath(indexPath(home) + ".lock")
	if err != nil {
		return ManualStart{}, err
	}
	defer unlock()
	idx, err := loadIndex(home)
	if err != nil {
		return ManualStart{}, err
	}
	sk := ev.Agent + "-" + ev.Session

	s, g, err := folderGraph(home, &idx, folder)
	if err != nil {
		return ManualStart{}, err
	}
	key := idx.Sessions[sk]
	if key != "" {
		// The session's key holds only while it's on this folder's graph.
		ks, kg, _, err := brain.FindKey(home, key)
		if err != nil || ks.Dir != s.Dir || kg.ID != g.ID {
			key = ""
		}
	}
	if key == "" {
		if key, err = s.IssueKey(g.ID, g.Head, ev.Agent); err != nil {
			return ManualStart{}, err
		}
		idx.Sessions[sk] = key
		if err := saveIndex(home, idx); err != nil {
			return ManualStart{}, err
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "alog (manual mode): this session's decision graph is %q in space %q, for %s. This chat's alog key is `%s`: pass it to checkpoint and context. Nothing is saved unless the user asks for a checkpoint.\n\n", g.Name, s.Info.Name, folder, key)
	if pack, err := s.ContextFor(g.ID, key); err == nil {
		b.WriteString(pack.Markdown)
	} else {
		fmt.Fprintf(&b, "(alog couldn't read this chat's context: %v. Call context with the key before a checkpoint.)\n", err)
	}
	return ManualStart{Space: s.Dir, Graph: g.ID, Key: key, Context: b.String()}, nil
}

// folderGraph finds the folder's decision graph, making it (and its space)
// when there is none. A graph of that name the index doesn't hold for this
// folder is never taken over: the new one gets a distinct name.
func folderGraph(home string, idx *decisionIndex, folder string) (*brain.Space, brain.Graph, error) {
	if dg, ok := idx.Folders[folder]; ok {
		if s, err := brain.OpenSpace(dg.Space); err == nil {
			if g, err := s.Graph(dg.Graph); err == nil && g.ID == dg.Graph {
				return s, g, nil
			}
		}
	}
	name := SpaceName(folder)
	s, err := brain.FindSpace(home, name)
	if err != nil {
		if s, err = brain.NewSpace(home, name); err != nil {
			return nil, brain.Graph{}, err
		}
	}
	var g brain.Graph
	for i := 1; ; i++ {
		gname := DecisionGraphName
		if i > 1 {
			gname = fmt.Sprintf("%s (%d)", DecisionGraphName, i)
		}
		g, err = s.NewGraph(gname, "")
		if !errors.Is(err, brain.ErrExists) || i > 50 {
			break
		}
	}
	if err != nil {
		return nil, brain.Graph{}, err
	}
	idx.Folders[folder] = decisionGraph{Space: s.Dir, Graph: g.ID}
	return s, g, saveIndex(home, *idx)
}

func loadIndex(home string) (decisionIndex, error) {
	idx := decisionIndex{Folders: map[string]decisionGraph{}, Sessions: map[string]string{}}
	b, err := os.ReadFile(indexPath(home))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return idx, nil
	case err != nil:
		return idx, err
	}
	if err := json.Unmarshal(b, &idx); err != nil {
		return idx, fmt.Errorf("%s: %w", indexPath(home), err)
	}
	if idx.Folders == nil {
		idx.Folders = map[string]decisionGraph{}
	}
	if idx.Sessions == nil {
		idx.Sessions = map[string]string{}
	}
	return idx, nil
}

func saveIndex(home string, idx decisionIndex) error {
	b, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	p := indexPath(home)
	if err := os.WriteFile(p+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

// ManualReminder is added to each prompt in a Claude Code session in manual
// mode: instructions read once at the start fade over a long session, and
// the user wants the checkpoint offer every time something moves.
const ManualReminder = "alog (manual mode): if your reply moves something saveable (a decision settled, changed or dropped, options or a proposal you lay out, an open question, a side topic), end it with AskUserQuestion: \"Save a checkpoint?\", options \"Checkpoint\" and \"Skip\". Save only if the user picks Checkpoint. If nothing moved, don't ask."
