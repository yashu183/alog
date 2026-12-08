package brain

import (
	"errors"
	"fmt"
)

// Code nodes are a repo's agent turns: each holds the snapshot its turn left
// in the shadow repo. They are linked by the engine, so a session's turns form
// a branch under the node the session started from.

// ErrHasCode means a forget would delete code snapshots, which only the engine
// can do: it must also delete them from the shadow repo.
var ErrHasCode = errors.New("this includes code snapshots: forget them with the project's alog (alog node forget in the repo, or the web view)")

// CodeAt is where a session's next code turn goes: the node its last turn
// created (empty before its first turn) and the branch it is bound to (empty
// before it has one).
type CodeAt struct{ Node, Branch string }

// CodeTurn is where a code turn was recorded.
type CodeTurn struct {
	Node   Node
	Branch string // the branch it extended: empty when it went on no branch
	Moved  bool   // the head moved to it
}

// AddCode records a session's code turn. A turn is always recorded, since it
// happened, but it moves only the session's own line:
//
//   - A session bound to a branch extends that branch while its node is on
//     the branch's line, whatever the branch's status: a parked or abandoned
//     branch keeps its code history, and keeps its status (a turn never
//     resumes it). The head moves only when the branch is selected.
//   - A session with no branch yet (its first turn, or one from before
//     bindings) joins the selected branch while its node is on the head's
//     line, else the one branch ending at its node. Several branches ending
//     there, none selected, means none is guessed.
//   - Otherwise, and while the graph needs review, the turn goes under the
//     session's node on no branch, and the head stays.
//
// Code turns can't write decisions (the node is always a code node), so this
// never gets around a closed branch's refusal of chat writes.
func (s *Space) AddCode(gid string, at CodeAt, n Node) (CodeTurn, error) {
	n.Kind = Code
	if n.Snapshot == "" {
		return CodeTurn{}, errors.New("a code node needs its snapshot")
	}
	n.Revises = ""
	if err := clean(&n); err != nil {
		return CodeTurn{}, err
	}
	unlock, err := s.lock()
	if err != nil {
		return CodeTurn{}, err
	}
	defer unlock()
	g, f, err := s.writable(gid)
	review := errors.Is(err, ErrNeedsReview)
	if err != nil && !review {
		return CodeTurn{}, err
	}
	if at.Node != "" {
		if _, err := s.loadNode(gid, at.Node); err != nil {
			return CodeTurn{}, err
		}
	}
	onLine := func(tip string) bool {
		if at.Node == "" || at.Node == tip {
			return true
		}
		path, err := s.pathRaw(gid, tip)
		if err != nil {
			return false
		}
		for _, p := range path {
			if p.ID == at.Node {
				return true
			}
		}
		return false
	}
	off := func(parent string) (CodeTurn, error) {
		if parent == "" {
			return CodeTurn{}, fmt.Errorf("graph %q already has nodes: a code node needs a parent", g.Name)
		}
		n.Parent = parent
		n, err := s.writeNew(gid, n)
		return CodeTurn{Node: n}, err
	}
	if review || !f.recorded() {
		// A graph that needs review keeps the turn, off the head: the turn
		// happened, and the head waits for the person.
		if !review && onLine(g.Head) {
			n.Parent = g.Head
			n, err := s.addLocked(gid, g, f, n, nil)
			return CodeTurn{Node: n, Moved: err == nil}, err
		}
		if at.Node == "" {
			return off(g.Head)
		}
		return off(at.Node)
	}
	extend := func(i int) (CodeTurn, error) {
		b := f.Branches[i]
		n.Parent = b.Tip
		n, err := s.addOn(gid, g, f, i, n, nil)
		return CodeTurn{Node: n, Branch: b.ID, Moved: err == nil && b.Status == Selected}, err
	}
	if at.Branch != "" {
		if i := f.index(at.Branch); i >= 0 && onLine(f.Branches[i].Tip) {
			return extend(i)
		}
		// Its branch is gone, or moved on without it: the turn stays on its own.
		if at.Node == "" {
			return off(g.Head)
		}
		return off(at.Node)
	}
	if sel := f.selected(); sel != nil && onLine(sel.Tip) {
		return extend(f.index(sel.ID))
	}
	if i, err := f.atTip(at.Node); err == nil && i >= 0 {
		return extend(i)
	}
	return off(at.Node)
}

// SessionBranch tells a code session bound to branch whether its node nid is
// still on that branch's line. It returns ErrNotFound when the branch is gone.
func (s *Space) SessionBranch(gid, branch, nid string) (Branch, bool, error) {
	unlock, err := s.lock()
	if err != nil {
		return Branch{}, false, err
	}
	defer unlock()
	_, f, _, err := s.check(gid)
	if err != nil {
		return Branch{}, false, err
	}
	i := f.index(branch)
	if i < 0 {
		return Branch{}, false, fmt.Errorf("branch %s: %w", branch, ErrNotFound)
	}
	b := f.Branches[i]
	path, err := s.pathRaw(gid, b.Tip)
	if err != nil {
		return b, false, err
	}
	for _, p := range path {
		if p.ID == nid {
			return b, true, nil
		}
	}
	return b, false, nil
}

// NodeBySnapshot finds the code node holding a snapshot, in any graph.
func (s *Space) NodeBySnapshot(hash string) (Graph, Node, bool) {
	gs, _ := s.Graphs()
	for _, g := range gs {
		nodes, _ := s.Nodes(g.ID)
		for _, n := range nodes {
			if n.Kind == Code && n.Snapshot == hash {
				return g, n, true
			}
		}
	}
	return Graph{}, Node{}, false
}

// CodeNodes returns every code node in the space, by snapshot.
func (s *Space) CodeNodes() (map[string]Node, error) {
	out := map[string]Node{}
	gs, err := s.Graphs()
	if err != nil {
		return nil, err
	}
	for _, g := range gs {
		nodes, err := s.Nodes(g.ID)
		if err != nil {
			return nil, err
		}
		for _, n := range nodes {
			if n.Kind == Code && n.Snapshot != "" {
				out[n.Snapshot] = n
			}
		}
	}
	return out, nil
}

// RemapSnapshots points code nodes at their snapshots' new hashes, after the
// shadow repo's history was rewritten.
func (s *Space) RemapSnapshots(m map[string]string) error {
	if len(m) == 0 {
		return nil
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	gs, err := s.Graphs()
	if err != nil {
		return err
	}
	for _, g := range gs {
		nodes, err := s.Nodes(g.ID)
		if err != nil {
			return err
		}
		for _, n := range nodes {
			if to, ok := m[n.Snapshot]; ok && n.Kind == Code && to != n.Snapshot {
				n.Snapshot = to
				if err := writeJSON(s.nodePath(g.ID, n.ID), n); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func hasCode(nodes []Node) bool {
	for _, n := range nodes {
		if n.Kind == Code {
			return true
		}
	}
	return false
}
