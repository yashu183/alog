package brain

import (
	"errors"
	"fmt"
	"time"
)

// Code nodes are a repo's agent turns: each holds the snapshot its turn left
// in the shadow repo. They are linked by the engine, so a session's turns form
// a branch under the node the session started from.

// ErrHasCode means a forget would delete code snapshots, which only the engine
// can do: it must also delete them from the shadow repo.
var ErrHasCode = errors.New("this includes code snapshots: forget them with the project's alog (alog node forget in the repo, or the web view)")

// AddCode records a code node under parent. When parent is the head, the node
// becomes the head. Otherwise it joins parent's inactive branch and the head
// stays: a session that was left behind keeps writing to its own branch,
// never into the active one. It reports whether the head moved.
func (s *Space) AddCode(gid, parent string, n Node) (Node, bool, error) {
	n.Kind = Code
	if n.Snapshot == "" {
		return Node{}, false, errors.New("a code node needs its snapshot")
	}
	if err := clean(&n); err != nil {
		return Node{}, false, err
	}
	unlock, err := s.lock()
	if err != nil {
		return Node{}, false, err
	}
	defer unlock()
	g, err := s.loadGraph(gid)
	if err != nil {
		return Node{}, false, err
	}
	n.Parent = parent
	if parent == g.Head {
		n, err = s.addLocked(gid, g, n)
		return n, err == nil, err
	}
	if parent == "" {
		return Node{}, false, fmt.Errorf("graph %q already has nodes: a code node needs a parent", g.Name)
	}
	if _, err := s.loadNode(gid, parent); err != nil {
		return Node{}, false, err
	}
	n.ID = newID("n", func(id string) bool { return exists(s.nodePath(gid, id)) })
	n.Created = now()
	n.Updated = time.Time{}
	return n, false, writeJSON(s.nodePath(gid, n.ID), n)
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
