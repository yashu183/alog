// Package brain is alog's memory graph: what an agent remembers, as a tree of
// checkpoints you can see and manage.
//
// A space (a topic, or a repo) holds graphs. A graph is one line of thinking: a
// tree of nodes, each with one parent, and a head. The active path is the head
// and its ancestors; every other node is inactive.
//
// The rules that make context isolation deterministic live here:
//   - context is built only by walking parent links from a node on the active
//     path, so siblings and other graphs are never read;
//   - a new node must name the head as its parent, so a stale chat can't write
//     into a branch it isn't on;
//   - forgetting a node deletes its files and those of every node under it.
//
// Storage is one JSON file per node, so forgetting is a real file delete.
package brain

import (
	"crypto/rand"
	"encoding/hex"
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

	"alog/internal/redact"
	"alog/internal/store"
)

// Kind is what a node records.
type Kind string

const (
	Idea     Kind = "idea"     // where the thinking stands: a checkpoint written by the agent
	Decision Kind = "decision" // something the user decided
	Note     Kind = "note"     // something the user pinned by hand
	Code     Kind = "code"     // a code snapshot (a repo space's shadow commit)
)

var validKinds = map[Kind]bool{Idea: true, Decision: true, Note: true, Code: true}

// Space kinds.
const (
	KindIdeas = "ideas" // a topic, in ~/.alog/spaces/<slug>
	KindRepo  = "repo"  // a repo, in <repo>/.alog/brain
)

// Choice is the content of a decision.
type Choice struct {
	Choice   string   `json:"choice"`
	Rejected []string `json:"rejected,omitempty"`
	Why      string   `json:"why,omitempty"`
}

// Node is one checkpoint.
type Node struct {
	ID        string   `json:"id"`
	Parent    string   `json:"parent,omitempty"`
	Kind      Kind     `json:"kind"`
	Title     string   `json:"title"`
	Summary   string   `json:"summary,omitempty"`
	Decision  *Choice  `json:"decision,omitempty"`
	Questions []string `json:"questions,omitempty"`
	// Source says what created the node ("claude-desktop", "cli", …).
	Source string `json:"source,omitempty"`
	// Fingerprint is the fingerprint of the context the node was created from.
	Fingerprint string `json:"fingerprint,omitempty"`
	// CopiedFrom names where a copied node came from ("<graph name>").
	CopiedFrom string `json:"copied_from,omitempty"`
	// Snapshot is the shadow commit of a code node.
	Snapshot string    `json:"snapshot,omitempty"`
	Created  time.Time `json:"created"`
	Updated  time.Time `json:"updated,omitzero"`
}

// Graph is one line of thinking.
type Graph struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Head    string    `json:"head,omitempty"`   // empty until the first node
	Branch  string    `json:"branch,omitempty"` // git branch it follows (repo spaces)
	Created time.Time `json:"created"`
}

// Info is a space's own settings.
type Info struct {
	Name    string    `json:"name"`
	Kind    string    `json:"kind"`
	Current string    `json:"current,omitempty"` // id of the graph in use
	Created time.Time `json:"created"`
}

// Space is a directory of graphs.
type Space struct {
	Dir  string
	Info Info
}

// Errors callers can check with errors.Is.
var (
	ErrNotFound = errors.New("not found")
	ErrExists   = errors.New("already exists")
	ErrInactive = errors.New("not on the active path")
	ErrStale    = errors.New("parent is not the head")
)

// StaleError explains a rejected write: the parent named isn't the head.
type StaleError struct {
	Graph, Parent, Head string
	ParentActive        bool // the parent is on the active path (an ancestor of the head)
}

func (e *StaleError) Error() string {
	switch {
	case e.Head == "":
		return fmt.Sprintf("graph %q is empty: its first node takes no parent (got %s)", e.Graph, e.Parent)
	case e.Parent == "":
		return fmt.Sprintf("graph %q already has nodes: name the head %s as the parent", e.Graph, e.Head)
	case e.ParentActive:
		return fmt.Sprintf("%s is behind the head %s of graph %q: continue from %s first (alog node use %s), or load the head's context", e.Parent, e.Head, e.Graph, e.Parent, e.Parent)
	default:
		return fmt.Sprintf("%s is not on the active path of graph %q (head %s): start a new chat from the graph instead of continuing this one", e.Parent, e.Graph, e.Head)
	}
}

func (e *StaleError) Is(target error) bool { return target == ErrStale }

// ---------------------------------------------------------------------------
// Spaces

// Home is alog's own directory: $ALOG_HOME, else ~/.alog.
func Home() (string, error) {
	if h := os.Getenv("ALOG_HOME"); h != "" {
		return filepath.Abs(h)
	}
	u, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(u, ".alog"), nil
}

// SpacesDir holds the ideation spaces.
func SpacesDir(home string) string { return filepath.Join(home, "spaces") }

// RepoDir is where a repo's space lives.
func RepoDir(repoRoot string) string { return filepath.Join(repoRoot, store.DirName, "brain") }

// Slug makes a name usable as a directory name: lower case, words joined by "-".
func Slug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.TrimSuffix(b.String(), "-")
}

// CreateSpace makes a new space in dir. It fails if one is already there.
func CreateSpace(dir, name, kind string) (*Space, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("a space needs a name")
	}
	if _, err := os.Stat(filepath.Join(dir, "space.json")); err == nil {
		return nil, fmt.Errorf("space %q: %w", name, ErrExists)
	}
	if err := os.MkdirAll(filepath.Join(dir, "graphs"), 0o755); err != nil {
		return nil, err
	}
	s := &Space{Dir: dir, Info: Info{Name: name, Kind: kind, Created: now()}}
	return s, writeJSON(filepath.Join(dir, "space.json"), s.Info)
}

// OpenSpace opens the space in dir.
func OpenSpace(dir string) (*Space, error) {
	var info Info
	if err := readJSON(filepath.Join(dir, "space.json"), &info); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("no space in %s: %w", dir, ErrNotFound)
		}
		return nil, err
	}
	return &Space{Dir: dir, Info: info}, nil
}

// OpenRepoSpace opens a repo's space, creating it on first use.
func OpenRepoSpace(repoRoot string) (*Space, error) {
	dir := RepoDir(repoRoot)
	s, err := OpenSpace(dir)
	if errors.Is(err, ErrNotFound) {
		return CreateSpace(dir, filepath.Base(repoRoot), KindRepo)
	}
	return s, err
}

// ListSpaces returns the ideation spaces under home, by name.
func ListSpaces(home string) ([]*Space, error) {
	entries, err := os.ReadDir(SpacesDir(home))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*Space
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if s, err := OpenSpace(filepath.Join(SpacesDir(home), e.Name())); err == nil {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Info.Name) < strings.ToLower(out[j].Info.Name) })
	return out, nil
}

// FindSpace opens the ideation space called name (matched by slug).
func FindSpace(home, name string) (*Space, error) {
	slug := Slug(name)
	if slug == "" {
		return nil, fmt.Errorf("space %q: %w", name, ErrNotFound)
	}
	s, err := OpenSpace(filepath.Join(SpacesDir(home), slug))
	if errors.Is(err, ErrNotFound) {
		return nil, fmt.Errorf("no space called %q (alog space list shows them)", name)
	}
	return s, err
}

// NewSpace creates the ideation space called name under home.
func NewSpace(home, name string) (*Space, error) {
	slug := Slug(name)
	if slug == "" {
		return nil, errors.New("a space name needs at least one letter or digit")
	}
	return CreateSpace(filepath.Join(SpacesDir(home), slug), name, KindIdeas)
}

// Remove deletes the whole space: every graph and node in it.
func (s *Space) Remove() error {
	if _, err := os.Stat(filepath.Join(s.Dir, "space.json")); err != nil {
		return fmt.Errorf("%s is not a space: %w", s.Dir, ErrNotFound)
	}
	return os.RemoveAll(s.Dir)
}

func (s *Space) lock() (func(), error) { return store.LockPath(filepath.Join(s.Dir, "lock")) }

func (s *Space) saveInfo() error { return writeJSON(filepath.Join(s.Dir, "space.json"), s.Info) }

func (s *Space) reloadInfo() error { return readJSON(filepath.Join(s.Dir, "space.json"), &s.Info) }

// ---------------------------------------------------------------------------
// Graphs

func (s *Space) graphDir(id string) string { return filepath.Join(s.Dir, "graphs", id) }
func (s *Space) nodePath(gid, nid string) string {
	return filepath.Join(s.graphDir(gid), "nodes", nid+".json")
}

// Graphs lists the space's graphs, oldest first.
func (s *Space) Graphs() ([]Graph, error) {
	entries, err := os.ReadDir(filepath.Join(s.Dir, "graphs"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Graph
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		var g Graph
		if readJSON(filepath.Join(s.graphDir(e.Name()), "graph.json"), &g) == nil && g.ID == e.Name() {
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out, nil
}

// Graph finds a graph by id, unique id prefix, or name (case-insensitive).
func (s *Space) Graph(ref string) (Graph, error) {
	ref = strings.TrimSpace(ref)
	gs, err := s.Graphs()
	if err != nil {
		return Graph{}, err
	}
	for _, g := range gs {
		if g.ID == ref || strings.EqualFold(g.Name, ref) {
			return g, nil
		}
	}
	var hit []Graph
	for _, g := range gs {
		if ref != "" && strings.HasPrefix(g.ID, ref) {
			hit = append(hit, g)
		}
	}
	if len(hit) == 1 {
		return hit[0], nil
	}
	if len(hit) > 1 {
		return Graph{}, fmt.Errorf("%q matches %d graphs: use more of the id", ref, len(hit))
	}
	return Graph{}, fmt.Errorf("no graph %q in space %q: %w", ref, s.Info.Name, ErrNotFound)
}

// Current returns the graph in use, if any.
func (s *Space) Current() (Graph, bool) {
	if s.Info.Current == "" {
		return Graph{}, false
	}
	g, err := s.loadGraph(s.Info.Current)
	return g, err == nil
}

// GraphForBranch finds the graph that follows a git branch.
func (s *Space) GraphForBranch(branch string) (Graph, bool) {
	gs, _ := s.Graphs()
	for _, g := range gs {
		if branch != "" && g.Branch == branch {
			return g, true
		}
	}
	return Graph{}, false
}

func (s *Space) loadGraph(id string) (Graph, error) {
	var g Graph
	if !validID(id) {
		return g, fmt.Errorf("graph %q: %w", id, ErrNotFound)
	}
	if err := readJSON(filepath.Join(s.graphDir(id), "graph.json"), &g); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return g, fmt.Errorf("graph %s: %w", id, ErrNotFound)
		}
		return g, err
	}
	return g, nil
}

func (s *Space) saveGraph(g Graph) error {
	return writeJSON(filepath.Join(s.graphDir(g.ID), "graph.json"), g)
}

// NewGraph starts an empty graph and makes it the one in use.
func (s *Space) NewGraph(name, branch string) (Graph, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Graph{}, errors.New("a graph needs a name")
	}
	unlock, err := s.lock()
	if err != nil {
		return Graph{}, err
	}
	defer unlock()
	gs, err := s.Graphs()
	if err != nil {
		return Graph{}, err
	}
	for _, g := range gs {
		if strings.EqualFold(g.Name, name) {
			return Graph{}, fmt.Errorf("graph %q: %w", name, ErrExists)
		}
		if branch != "" && g.Branch == branch {
			return Graph{}, fmt.Errorf("graph %q already follows branch %s", g.Name, branch)
		}
	}
	g := Graph{ID: newID("g", func(id string) bool { return exists(s.graphDir(id)) }), Name: name, Branch: branch, Created: now()}
	if err := os.MkdirAll(filepath.Join(s.graphDir(g.ID), "nodes"), 0o755); err != nil {
		return Graph{}, err
	}
	if err := s.saveGraph(g); err != nil {
		return Graph{}, err
	}
	if err := s.reloadInfo(); err != nil {
		return Graph{}, err
	}
	s.Info.Current = g.ID
	return g, s.saveInfo()
}

// Use makes a graph the one in use. It never changes any node.
func (s *Space) Use(gid string) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := s.loadGraph(gid); err != nil {
		return err
	}
	if err := s.reloadInfo(); err != nil {
		return err
	}
	s.Info.Current = gid
	return s.saveInfo()
}

// Rename changes a graph's name.
func (s *Space) Rename(gid, name string) (Graph, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Graph{}, errors.New("a graph needs a name")
	}
	unlock, err := s.lock()
	if err != nil {
		return Graph{}, err
	}
	defer unlock()
	gs, err := s.Graphs()
	if err != nil {
		return Graph{}, err
	}
	for _, g := range gs {
		if g.ID != gid && strings.EqualFold(g.Name, name) {
			return Graph{}, fmt.Errorf("graph %q: %w", name, ErrExists)
		}
	}
	g, err := s.loadGraph(gid)
	if err != nil {
		return g, err
	}
	g.Name = name
	return g, s.saveGraph(g)
}

// ForgetGraph deletes a graph and every node in it. A graph with code
// snapshots is refused (ErrHasCode): the engine forgets it with ForgetGraphCode.
func (s *Space) ForgetGraph(gid string) error {
	nodes, err := s.Nodes(gid)
	if err != nil {
		return err
	}
	if hasCode(nodes) {
		return ErrHasCode
	}
	return s.ForgetGraphCode(gid)
}

// ForgetGraphCode is ForgetGraph for a graph that may hold code nodes.
func (s *Space) ForgetGraphCode(gid string) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := s.loadGraph(gid); err != nil {
		return err
	}
	if err := os.RemoveAll(s.graphDir(gid)); err != nil {
		return err
	}
	if err := s.reloadInfo(); err != nil {
		return err
	}
	if s.Info.Current == gid {
		s.Info.Current = ""
		return s.saveInfo()
	}
	return nil
}

// ---------------------------------------------------------------------------
// Nodes

// Nodes returns every node in a graph, oldest first. Only the graph view and
// management use this: context never does.
func (s *Space) Nodes(gid string) ([]Node, error) {
	entries, err := os.ReadDir(filepath.Join(s.graphDir(gid), "nodes"))
	if errors.Is(err, fs.ErrNotExist) {
		if _, gerr := s.loadGraph(gid); gerr != nil {
			return nil, gerr
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Node
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || e.IsDir() {
			continue
		}
		if n, err := s.loadNode(gid, id); err == nil {
			out = append(out, n)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out, nil
}

func (s *Space) loadNode(gid, nid string) (Node, error) {
	var n Node
	if !validID(nid) {
		return n, fmt.Errorf("node %q: %w", nid, ErrNotFound)
	}
	if err := readJSON(s.nodePath(gid, nid), &n); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return n, fmt.Errorf("node %s: %w", nid, ErrNotFound)
		}
		return n, err
	}
	if n.ID != nid {
		return n, fmt.Errorf("node file %s holds id %q", nid, n.ID)
	}
	return n, nil
}

// Node finds a node by id or unique id prefix.
func (s *Space) Node(gid, ref string) (Node, error) {
	ref = strings.TrimSpace(ref)
	if n, err := s.loadNode(gid, ref); err == nil {
		return n, nil
	}
	nodes, err := s.Nodes(gid)
	if err != nil {
		return Node{}, err
	}
	var hit []Node
	for _, n := range nodes {
		if ref != "" && strings.HasPrefix(n.ID, ref) {
			hit = append(hit, n)
		}
	}
	switch len(hit) {
	case 1:
		return hit[0], nil
	case 0:
		return Node{}, fmt.Errorf("no node %q in this graph: %w", ref, ErrNotFound)
	default:
		return Node{}, fmt.Errorf("%q matches %d nodes: use more of the id", ref, len(hit))
	}
}

// Path returns the node and its ancestors, root first, reading only those
// nodes' files.
func (s *Space) Path(gid, nid string) ([]Node, error) {
	var rev []Node
	seen := map[string]bool{}
	for id := nid; id != ""; {
		if seen[id] {
			return nil, fmt.Errorf("graph %s has a cycle at %s", gid, id)
		}
		seen[id] = true
		n, err := s.loadNode(gid, id)
		if err != nil {
			return nil, err
		}
		rev = append(rev, n)
		id = n.Parent
	}
	out := make([]Node, len(rev))
	for i, n := range rev {
		out[len(rev)-1-i] = n
	}
	return out, nil
}

// ActivePath returns the head and its ancestors, root first.
func (s *Space) ActivePath(gid string) ([]Node, error) {
	g, err := s.loadGraph(gid)
	if err != nil || g.Head == "" {
		return nil, err
	}
	return s.Path(gid, g.Head)
}

// IsActive reports whether a node is on the active path.
func (s *Space) IsActive(gid, nid string) (bool, error) {
	path, err := s.ActivePath(gid)
	if err != nil {
		return false, err
	}
	for _, n := range path {
		if n.ID == nid {
			return true, nil
		}
	}
	return false, nil
}

// Add creates a node as a child of n.Parent, which must be the head (or empty
// for a graph's first node), and makes it the head. Text is redacted first.
func (s *Space) Add(gid string, n Node) (Node, error) {
	n.Kind = Kind(strings.TrimSpace(string(n.Kind)))
	if n.Kind == "" {
		n.Kind = Idea
	}
	if err := clean(&n); err != nil {
		return Node{}, err
	}
	unlock, err := s.lock()
	if err != nil {
		return Node{}, err
	}
	defer unlock()
	g, err := s.loadGraph(gid)
	if err != nil {
		return Node{}, err
	}
	if n.Parent != g.Head {
		active := false
		if g.Head != "" && n.Parent != "" {
			if path, err := s.Path(gid, g.Head); err == nil {
				for _, p := range path {
					active = active || p.ID == n.Parent
				}
			}
		}
		return Node{}, &StaleError{Graph: g.Name, Parent: n.Parent, Head: g.Head, ParentActive: active}
	}
	return s.addLocked(gid, g, n)
}

// addLocked writes a checked node under the head. Call with the lock held.
func (s *Space) addLocked(gid string, g Graph, n Node) (Node, error) {
	if n.Parent != g.Head {
		return Node{}, &StaleError{Graph: g.Name, Parent: n.Parent, Head: g.Head}
	}
	n.ID = newID("n", func(id string) bool { return exists(s.nodePath(gid, id)) })
	n.Created = now()
	n.Updated = time.Time{}
	if err := writeJSON(s.nodePath(gid, n.ID), n); err != nil {
		return Node{}, err
	}
	g.Head = n.ID
	return n, s.saveGraph(g)
}

// Activate makes a node the head: "continue from here" or "make active".
// It returns the previous head.
func (s *Space) Activate(gid, nid string) (string, error) {
	unlock, err := s.lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	g, err := s.loadGraph(gid)
	if err != nil {
		return "", err
	}
	if _, err := s.loadNode(gid, nid); err != nil {
		return "", err
	}
	prev := g.Head
	g.Head = nid
	return prev, s.saveGraph(g)
}

// Edit changes what a node remembers. The old text isn't kept. The id, parent,
// kind and creation time can't change.
func (s *Space) Edit(gid, nid string, change func(*Node)) (Node, error) {
	unlock, err := s.lock()
	if err != nil {
		return Node{}, err
	}
	defer unlock()
	old, err := s.loadNode(gid, nid)
	if err != nil {
		return Node{}, err
	}
	n := old
	if old.Decision != nil {
		d := *old.Decision
		d.Rejected = append([]string(nil), d.Rejected...)
		n.Decision = &d
	}
	n.Questions = append([]string(nil), old.Questions...)
	change(&n)
	n.ID, n.Parent, n.Kind, n.Created = old.ID, old.Parent, old.Kind, old.Created
	if err := clean(&n); err != nil {
		return Node{}, err
	}
	n.Updated = now()
	return n, writeJSON(s.nodePath(gid, nid), n)
}

// Subtree returns a node and everything under it: what Forget would delete.
func (s *Space) Subtree(gid, nid string) ([]Node, error) {
	nodes, err := s.Nodes(gid)
	if err != nil {
		return nil, err
	}
	children := map[string][]Node{}
	var root *Node
	for i, n := range nodes {
		children[n.Parent] = append(children[n.Parent], n)
		if n.ID == nid {
			root = &nodes[i]
		}
	}
	if root == nil {
		return nil, fmt.Errorf("node %s: %w", nid, ErrNotFound)
	}
	out := []Node{*root}
	for i := 0; i < len(out); i++ {
		out = append(out, children[out[i].ID]...)
	}
	return out, nil
}

// Forget deletes a node and every node under it. If the head was among them,
// the head moves to the node's parent. It returns what was deleted. Code
// snapshots are refused (ErrHasCode): the engine forgets those, with
// ForgetCode, after deleting them from the shadow repo.
func (s *Space) Forget(gid, nid string) ([]Node, error) {
	return s.forget(gid, nid, false)
}

// ForgetCode is Forget for a subtree that may hold code nodes. Only the
// engine calls it, once their snapshots are gone from the shadow repo.
func (s *Space) ForgetCode(gid, nid string) ([]Node, error) {
	return s.forget(gid, nid, true)
}

func (s *Space) forget(gid, nid string, code bool) ([]Node, error) {
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	g, err := s.loadGraph(gid)
	if err != nil {
		return nil, err
	}
	gone, err := s.Subtree(gid, nid)
	if err != nil {
		return nil, err
	}
	if !code && hasCode(gone) {
		return nil, ErrHasCode
	}
	headGone := false
	for _, n := range gone {
		headGone = headGone || n.ID == g.Head
	}
	// Move the head first, so a failure part-way never leaves it on a deleted node.
	if headGone {
		g.Head = gone[0].Parent
		if err := s.saveGraph(g); err != nil {
			return nil, err
		}
	}
	// Chats bound to deleted nodes hold forgotten content: they lose their keys.
	if err := s.dropChats(gid, gone); err != nil {
		return nil, err
	}
	if err := s.dropSuggestions(gid, gone); err != nil {
		return nil, err
	}
	// Delete children before parents, so an interrupted forget leaves no orphans.
	for i := len(gone) - 1; i >= 0; i-- {
		if err := os.Remove(s.nodePath(gid, gone[i].ID)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return gone[i+1:], err
		}
	}
	return gone, nil
}

// Copy puts an independent copy of a node from another graph at the head of
// graph dst. Nothing links them afterwards, so forgetting one leaves the other.
func (s *Space) Copy(srcGraph, nid, dst string) (Node, error) {
	src, err := s.loadGraph(srcGraph)
	if err != nil {
		return Node{}, err
	}
	n, err := s.loadNode(srcGraph, nid)
	if err != nil {
		return Node{}, err
	}
	g, err := s.loadGraph(dst)
	if err != nil {
		return Node{}, err
	}
	if n.Kind == Code {
		return Node{}, errors.New("code snapshots can't be copied between graphs: copy a decision or idea instead")
	}
	c := n
	c.Parent = g.Head
	c.CopiedFrom = src.Name
	c.Fingerprint = ""
	return s.Add(dst, c)
}

// clean checks a node and hides secrets in its text.
func clean(n *Node) error {
	if !validKinds[n.Kind] {
		return fmt.Errorf("unknown node kind %q (want idea, decision, note or code)", n.Kind)
	}
	n.Title = oneLine(redact.String(n.Title))
	n.Summary = strings.TrimSpace(redact.String(n.Summary))
	var qs []string
	for _, q := range n.Questions {
		if q = oneLine(redact.String(q)); q != "" {
			qs = append(qs, q)
		}
	}
	n.Questions = qs
	if n.Decision != nil {
		d := Choice{Choice: strings.TrimSpace(redact.String(n.Decision.Choice)), Why: strings.TrimSpace(redact.String(n.Decision.Why))}
		for _, r := range n.Decision.Rejected {
			if r = oneLine(redact.String(r)); r != "" {
				d.Rejected = append(d.Rejected, r)
			}
		}
		n.Decision = &d
		if d.Choice == "" {
			n.Decision = nil
		}
	}
	if n.Kind == Decision && n.Decision == nil {
		return errors.New("a decision node needs the choice that was made")
	}
	if n.Title == "" && n.Decision != nil {
		n.Title = oneLine(n.Decision.Choice)
	}
	if n.Title == "" {
		return errors.New("a node needs a title")
	}
	if len(n.Title) > 200 {
		n.Title = strings.TrimSpace(n.Title[:200]) + "…"
	}
	return nil
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// ---------------------------------------------------------------------------
// helpers

var now = func() time.Time { return time.Now().UTC() }

func newID(prefix string, taken func(string) bool) string {
	for {
		b := make([]byte, 4)
		_, _ = rand.Read(b)
		id := prefix + hex.EncodeToString(b)
		if !taken(id) {
			return id
		}
	}
}

// validID keeps node references from naming paths outside the graph.
func validID(id string) bool {
	if len(id) < 2 || len(id) > 40 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
