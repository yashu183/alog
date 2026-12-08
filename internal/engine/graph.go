package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"alog/internal/brain"
	"alog/internal/event"
	"alog/internal/index"
	"alog/internal/record"
	"alog/internal/shadow"
	"alog/internal/store"
)

// Code as a graph. When the project has a memory space (.alog/brain) with a
// graph in use, every agent turn becomes a code node in it:
//
//   - A session is bound to a node: where it started (the head, on its first
//     turn), then the node its last turn created. Each turn adds a node under
//     the head, so the session's turns form a line.
//   - Rewinding to a turn's snapshot makes that turn's node the head. Nodes
//     after it go inactive, and the next turn (from a new session) branches
//     from it.
//   - A session whose node is no longer on the active path is behind: its
//     history holds a branch the user moved away from. Claude Code's prompt
//     guard blocks it (CheckSession). Agents without the guard still have their
//     turns recorded, under their own (inactive) node, never in the active branch.
//   - Forgetting code nodes deletes their snapshots from the shadow repo for
//     good (ForgetNodes, ForgetGraph).

// ErrAgentWorking means an agent turn is in progress, so files must not move.
var ErrAgentWorking = errors.New("an agent turn is in progress: let it finish first")

// ErrOnDisk means a forget would delete the snapshot the project's files are at.
var ErrOnDisk = errors.New("the project's files are at a snapshot you're forgetting: rewind to an earlier node first (Make active, or alog rewind), then forget")

// Space opens the project's memory space. It is nil when the project has none.
func (e *Engine) Space() (*brain.Space, error) {
	sp, err := brain.OpenSpace(brain.RepoDir(e.Store.Root))
	if errors.Is(err, brain.ErrNotFound) {
		return nil, nil
	}
	return sp, err
}

// ActiveGraph is the graph code turns join: the one following the project's
// git branch, else the one in use.
func (e *Engine) ActiveGraph(sp *brain.Space) (brain.Graph, bool) {
	if branch, _ := shadow.ProjectHead(e.Store.Root); branch != "" {
		if g, ok := sp.GraphForBranch(branch); ok {
			return g, true
		}
	}
	return sp.Current()
}

// linkTurn adds the turn snapshotted as hash to the active graph. Call with
// the store lock held.
//
// A project with no graph yet gets one, named after the project, so its turns
// show in the memory graph without any setup.
func (e *Engine) linkTurn(s *store.SessionState, hash string, n record.Note) error {
	sp, err := brain.OpenRepoSpace(e.Store.Root)
	if err != nil {
		return err
	}
	g, ok := e.ActiveGraph(sp)
	if !ok {
		gs, err := sp.Graphs()
		if err != nil {
			return err
		}
		if len(gs) > 0 {
			return nil // graphs exist but none is in use: the user chose that
		}
		if g, err = sp.NewGraph(sp.Info.Name, ""); err != nil {
			return err
		}
	}
	if s.Graph != g.ID {
		s.Graph, s.Node, s.Branch = g.ID, "", ""
	}
	if s.Node != "" {
		if _, err := sp.Node(g.ID, s.Node); err != nil {
			return nil // its node was forgotten: what it builds on is gone, so it stays out of the graph
		}
	}
	title := Subject(n.Prompt)
	if FirstLine(n.Prompt) == "" {
		title = fmt.Sprintf("Turn %d", n.Turn)
	}
	// The session's own line takes the turn: the head when it is on the
	// active path, else its branch (or under its node), never the active one.
	turn, err := sp.AddCode(g.ID, brain.CodeAt{Node: s.Node, Branch: s.Branch}, brain.Node{
		Title:    title,
		Summary:  Truncate(strings.TrimSpace(n.Summary), 2000),
		Source:   s.Agent,
		Snapshot: hash,
	})
	if err != nil {
		return fmt.Errorf("adding turn %d to graph %q: %w", n.Turn, g.Name, err)
	}
	s.Node = turn.Node.ID
	if turn.Branch != "" {
		s.Branch = turn.Branch
	}
	return nil
}

// SessionCheck says whether a session may go on in the memory graph.
type SessionCheck struct {
	Behind bool
	Reason string // why, for the user
	Space  *brain.Space
	Graph  brain.Graph
	Head   string // the head to continue from instead
}

// CheckSession tells whether a session's next prompt would continue from a
// node that's no longer on the active path (or was forgotten, or is in another
// graph than the active one). A session with no node yet starts at the head.
func (e *Engine) CheckSession(session string) (SessionCheck, error) {
	s, err := e.Store.LoadSession(session)
	if err != nil || s.Node == "" {
		return SessionCheck{}, err
	}
	sp, err := e.Space()
	if sp == nil {
		return SessionCheck{}, err
	}
	g, ok := e.ActiveGraph(sp)
	if !ok {
		return SessionCheck{}, nil
	}
	c := SessionCheck{Space: sp, Graph: g, Head: g.Head}
	if s.Graph != g.ID {
		c.Behind = true
		c.Reason = fmt.Sprintf("this session worked in another graph, and %q is the active graph now", g.Name)
		return c, nil
	}
	n, err := sp.Node(g.ID, s.Node)
	if err != nil {
		c.Behind = true
		c.Reason = "what this session built on was forgotten"
		return c, nil
	}
	if s.Branch != "" {
		// The project's files are the head's, so only a session on the
		// active path may go on. Its branch explains why when it can't.
		b, on, err := sp.SessionBranch(g.ID, s.Branch, n.ID)
		switch {
		case errors.Is(err, brain.ErrNotFound):
			c.Behind = true
			c.Reason = "this session's branch no longer exists"
			return c, nil
		case err != nil:
			return SessionCheck{}, err
		case on && (b.Status == brain.Parked || b.Status == brain.Abandoned):
			c.Behind = true
			c.Reason = fmt.Sprintf("this session's branch %q is %s", b.Name, b.Status)
			return c, nil
		}
	}
	if active, err := sp.IsActive(g.ID, n.ID); err != nil {
		return SessionCheck{}, err
	} else if !active {
		c.Behind = true
		head := g.Head
		if h, err := sp.Node(g.ID, g.Head); err == nil {
			head = fmt.Sprintf("%q", h.Title)
		}
		c.Reason = fmt.Sprintf("this session is at %q, which is no longer on the active path of graph %q (the head is %s)", n.Title, g.Name, head)
	}
	return c, nil
}

// moveHeadTo makes the code node holding snapshot hash the head, and its
// graph the one in use. Call with the store lock held.
func (e *Engine) moveHeadTo(hash string) (*brain.Node, error) {
	sp, err := e.Space()
	if sp == nil {
		return nil, err
	}
	g, n, ok := sp.NodeBySnapshot(hash)
	if !ok {
		return nil, nil
	}
	if _, err := sp.Activate(g.ID, n.ID); err != nil {
		return nil, err
	}
	if cur, ok := e.ActiveGraph(sp); !ok || cur.ID != g.ID {
		if err := sp.Use(g.ID); err != nil {
			return nil, err
		}
	}
	return &n, nil
}

// ActivateNode makes a node the head. For a code node that means the
// project's files go back to its snapshot too (saved first, like a rewind).
// It returns the rewind, if files moved.
func (e *Engine) ActivateNode(sp *brain.Space, gid, nid string) (*RewindResult, error) {
	n, err := sp.Node(gid, nid)
	if err != nil {
		return nil, err
	}
	if n.Kind != brain.Code {
		_, err := sp.Activate(gid, n.ID)
		return nil, err
	}
	if open, err := e.OpenTurns(); err != nil {
		return nil, err
	} else if len(open) > 0 {
		return nil, ErrAgentWorking
	}
	res, err := e.Rewind(n.Snapshot)
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// ForgetResult is what a forget deleted.
type ForgetResult struct {
	Nodes   []brain.Node
	Commits int // snapshots deleted from the shadow repo
	Turns   int // agent turns among them
}

// ForgetNodes deletes a node and everything under it. Code nodes' snapshots
// are deleted from the shadow repo with all that recorded them: notes, step
// snapshots, events, session records and the search index.
func (e *Engine) ForgetNodes(sp *brain.Space, gid, nid string) (ForgetResult, error) {
	sub, err := sp.Subtree(gid, nid)
	if err != nil {
		return ForgetResult{}, err
	}
	g, err := sp.Graph(gid)
	if err != nil {
		return ForgetResult{}, err
	}
	codes := codeOnly(sub)
	if len(codes) == 0 {
		gone, err := sp.Forget(gid, nid)
		return ForgetResult{Nodes: gone}, err
	}
	for _, n := range sub {
		if n.ID == g.Head {
			return ForgetResult{}, ErrOnDisk
		}
	}
	res, err := e.purge(sp, codes)
	if err != nil {
		return res, err
	}
	res.Nodes, err = sp.ForgetCode(gid, nid)
	return res, err
}

// ForgetGraph deletes a whole graph, and its code snapshots as ForgetNodes does.
func (e *Engine) ForgetGraph(sp *brain.Space, gid string) (ForgetResult, error) {
	nodes, err := sp.Nodes(gid)
	if err != nil {
		return ForgetResult{}, err
	}
	codes := codeOnly(nodes)
	res := ForgetResult{Nodes: nodes}
	if len(codes) > 0 {
		if res, err = e.purge(sp, codes); err != nil {
			return res, err
		}
		res.Nodes = nodes
	}
	return res, sp.ForgetGraphCode(gid)
}

func codeOnly(nodes []brain.Node) []brain.Node {
	var out []brain.Node
	for _, n := range nodes {
		if n.Kind == brain.Code {
			out = append(out, n)
		}
	}
	return out
}

type turnKey struct {
	session string
	turn    int
}

// purge deletes the snapshots that belong to the code nodes gone.
//
// The shadow history is one line. Walking it oldest first, each commit
// belongs to the code node of the turn before it (a turn's own commit, the
// gaps after it) until a rewind moves to its target's node. Everything that
// belongs to a node being forgotten is dropped.
func (e *Engine) purge(sp *brain.Space, gone []brain.Node) (ForgetResult, error) {
	unlock, err := e.Store.Lock()
	if err != nil {
		return ForgetResult{}, err
	}
	defer unlock()
	all, err := e.Store.Sessions()
	if err != nil {
		return ForgetResult{}, err
	}
	for _, s := range all {
		if s.Open {
			return ForgetResult{}, ErrAgentWorking
		}
	}
	bySnap, err := sp.CodeNodes()
	if err != nil {
		return ForgetResult{}, err
	}
	forgotten := map[string]bool{}
	for _, n := range gone {
		forgotten[n.ID] = true
	}
	entries, err := e.Repo.Log(0)
	if err != nil {
		return ForgetResult{}, err
	}
	drop := map[string]bool{}
	turns := map[turnKey]bool{}
	owner := ""
	for i := len(entries) - 1; i >= 0; i-- {
		en := entries[i]
		n := record.Parse(en.Note)
		switch n.Kind {
		case record.Baseline:
			owner = ""
		case record.Turn:
			owner = bySnap[en.Hash].ID
		case record.Rewind:
			owner = bySnap[n.Target].ID
		}
		if owner != "" && forgotten[owner] {
			drop[en.Hash] = true
			if n.Kind == record.Turn {
				turns[turnKey{n.Session, n.Turn}] = true
			}
		}
	}
	if len(drop) == 0 {
		return ForgetResult{}, nil
	}
	if len(entries) > 0 && drop[entries[0].Hash] {
		return ForgetResult{}, ErrOnDisk
	}
	var refs []string
	for t := range turns {
		refs = append(refs, StepRef(t.session, t.turn))
	}
	keep, err := e.Repo.Drop(drop, refs)
	if err != nil {
		return ForgetResult{}, err
	}
	if err := sp.RemapSnapshots(keep); err != nil {
		return ForgetResult{}, err
	}
	if err := e.scrub(all, turns, drop, keep); err != nil {
		return ForgetResult{}, err
	}
	if err := os.Remove(filepath.Join(e.Store.Dir(), index.FileName)); err != nil && !os.IsNotExist(err) {
		return ForgetResult{}, err
	}
	if err := e.Repo.Purge(); err != nil {
		return ForgetResult{}, err
	}
	return ForgetResult{Commits: len(drop), Turns: len(turns)}, nil
}

// scrub removes forgotten turns from the event logs and session records, and
// points the rest at their snapshots' new hashes.
func (e *Engine) scrub(sessions []store.SessionState, turns map[turnKey]bool, drop map[string]bool, keep map[string]string) error {
	for _, s := range sessions {
		hit := false
		for t := range turns {
			hit = hit || t.session == s.Session
		}
		if hit {
			events, err := e.Store.ReadEvents(s.Session)
			if err != nil {
				return err
			}
			var kept []event.Event
			for _, ev := range events {
				if !turns[turnKey{s.Session, ev.Turn}] {
					kept = append(kept, ev)
				}
			}
			if err := e.Store.ReplaceEvents(s.Session, kept); err != nil {
				return err
			}
		}
		st := s
		switch {
		case drop[st.LastCommit] || turns[turnKey{st.Session, st.Last.Turn}]:
			st.LastCommit, st.Last = "", record.Note{}
		case keep[st.LastCommit] != "":
			st.LastCommit = keep[st.LastCommit]
			for k, h := range st.Last.StepSnapshots {
				if to, ok := keep[h]; ok {
					st.Last.StepSnapshots[k] = to
				}
			}
		}
		if err := e.Store.SaveSession(&st); err != nil {
			return err
		}
	}
	return nil
}
