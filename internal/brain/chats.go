package brain

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A chat key ties one chat (in Claude Desktop, say) to the node it is at.
//
// One MCP server serves every chat at once, so alog can't tell chats apart by
// connection. Keys do it instead: alog hands a key only to a chat it starts
// (in the seed of a new-chat link, or from new_graph), and every read and write
// through MCP needs one. A key's tip moves forward with each checkpoint.
//
// On a graph without branch records, a write succeeds only when the key's
// tip is the head. On a graph with records, a chat is bound to one branch
// (branchFile.Bindings) and writes at that branch's tip, which moves the head
// only if the branch is selected. Either way a chat that falls behind can
// neither write into another line nor read it: it never learns another key.

// Chat is one issued key.
type Chat struct {
	Key     string    `json:"key"`
	Tip     string    `json:"tip,omitempty"` // node the chat is at (empty: a new, empty graph)
	Source  string    `json:"source,omitempty"`
	Created time.Time `json:"created"`
}

// ErrBehind means a chat's tip isn't the head any more.
var ErrBehind = errors.New("this chat is behind the graph")

// ErrNoKey means a key isn't known in any space.
var ErrNoKey = errors.New("unknown chat key")

const keyPrefix = "ak"

func (s *Space) chatsPath(gid string) string { return filepath.Join(s.graphDir(gid), "chats.json") }

func (s *Space) loadChats(gid string) (map[string]Chat, error) {
	m := map[string]Chat{}
	err := readJSON(s.chatsPath(gid), &m)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	return m, err
}

func (s *Space) saveChats(gid string, m map[string]Chat) error {
	return writeJSON(s.chatsPath(gid), m)
}

// IssueKey starts a chat at node tip (empty only for an empty graph). On a
// graph with branch records the chat is bound to the branch ending at tip:
// the only one, or the selected one. Where several end there and none is
// selected, the chat stays unbound, and so writes only once its tip is the
// selected branch's.
func (s *Space) IssueKey(gid, tip, source string) (string, error) {
	unlock, err := s.lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	g, f, r, err := s.check(gid)
	if err != nil {
		return "", err
	}
	if tip == "" && g.Head != "" {
		return "", errors.New("this graph has nodes: a chat must start at one of them")
	}
	if tip != "" {
		if _, err := s.loadNode(gid, tip); err != nil {
			return "", err
		}
	}
	branch := ""
	if f.recorded() && r == nil {
		if i, err := f.atTip(tip); err == nil && i >= 0 {
			branch = f.Branches[i].ID
		}
	}
	return s.issueLocked(gid, f, tip, source, branch)
}

// issueLocked writes a new key at tip, bound to branch when given: the
// binding first, so a key never exists unbound by accident. Call with the
// lock held.
func (s *Space) issueLocked(gid string, f *branchFile, tip, source, branch string) (string, error) {
	chats, err := s.loadChats(gid)
	if err != nil {
		return "", err
	}
	taken := func(k string) bool {
		_, ok := chats[k]
		_, bound := f.Bindings[k]
		return ok || bound || contains(f.Retired, k)
	}
	var key string
	for key == "" || taken(key) {
		key = newID(keyPrefix, func(k string) bool { _, ok := chats[k]; return ok }) + newID("", func(string) bool { return false })
	}
	if branch != "" {
		f.bind(key, branch)
		if err := s.saveBranchFile(gid, f); err != nil {
			return "", err
		}
	}
	chats[key] = Chat{Key: key, Tip: tip, Source: source, Created: now()}
	return key, s.saveChats(gid, chats)
}

// FindKey finds the space and graph a key belongs to, among the spaces under home.
func FindKey(home, key string) (*Space, Graph, Chat, error) {
	key = strings.TrimSpace(key)
	if !strings.HasPrefix(key, keyPrefix) || !validID(key) {
		return nil, Graph{}, Chat{}, ErrNoKey
	}
	spaces, err := ListSpaces(home)
	if err != nil {
		return nil, Graph{}, Chat{}, err
	}
	for _, s := range spaces {
		gs, _ := s.Graphs()
		for _, g := range gs {
			chats, err := s.loadChats(g.ID)
			if err != nil {
				continue
			}
			if c, ok := chats[key]; ok {
				return s, g, c, nil
			}
		}
	}
	return nil, Graph{}, Chat{}, ErrNoKey
}

// AddAs adds a node for the chat holding key, under its tip, which must be the
// head. The chat's tip moves to the new node.
func (s *Space) AddAs(gid, key string, n Node) (Node, error) {
	n.Revises = ""
	n, _, err := s.addAs(gid, key, n, nil)
	return n, err
}

// DecideAs records the decision n for the chat holding key, like AddAs, with
// two differences:
//   - revises, when not empty, names the decision n changes. It must be a
//     current decision on the chat's path, and it stays there as history.
//   - Without revises, a decision that repeats a current one on the path
//     isn't written again: DecideAs returns that one, and added is false.
func (s *Space) DecideAs(gid, key string, n Node, revises string) (node Node, added bool, err error) {
	n.Kind = Decision
	n.Revises = ""
	return s.addAs(gid, key, n, func(path []Node, n *Node) (*Node, error) {
		current := CurrentDecisions(path)
		if revises == "" {
			if prev := Repeats(n.Decision.Choice, current); prev != nil {
				return prev, nil
			}
			return nil, nil
		}
		for i := range path {
			if path[i].ID != revises {
				continue
			}
			if path[i].Kind != Decision {
				return nil, fmt.Errorf("%s is a %s, not a decision: only a decision can be revised", revises, path[i].Kind)
			}
			for _, c := range current {
				if c.ID == revises {
					n.Revises = revises
					return nil, nil
				}
			}
			return nil, fmt.Errorf("decision %s was already revised: revise the decision that replaced it", revises)
		}
		return nil, fmt.Errorf("decision %s isn't on this chat's path", revises)
	})
}

// addAs adds n after the chat's tip. check, when not nil, sees the chat's
// path first: returning a node means n is already there, and nothing is written.
func (s *Space) addAs(gid, key string, n Node, check func(path []Node, n *Node) (*Node, error)) (Node, bool, error) {
	n.Kind = Kind(strings.TrimSpace(string(n.Kind)))
	if n.Kind == "" {
		n.Kind = Idea
	}
	if n.Kind == Point || n.Kind == Aside {
		return Node{}, false, ErrPointOnly
	}
	if err := clean(&n); err != nil {
		return Node{}, false, err
	}
	unlock, err := s.lock()
	if err != nil {
		return Node{}, false, err
	}
	defer unlock()
	chats, err := s.loadChats(gid)
	if err != nil {
		return Node{}, false, err
	}
	c, ok := chats[key]
	if !ok {
		return Node{}, false, ErrNoKey
	}
	g, f, err := s.writable(gid)
	if err != nil {
		return Node{}, false, err
	}
	if contains(f.Retired, key) {
		return Node{}, false, ErrRetired
	}
	write := func(path []Node) (Node, bool, error) { return Node{}, false, nil }
	if !f.recorded() {
		if c.Tip != g.Head {
			return Node{}, false, s.behind(gid, f, c.Tip)
		}
		write = func([]Node) (Node, bool, error) {
			n.Parent = c.Tip
			n, err := s.addLocked(gid, g, f, n, &pendingChats{Key: key})
			return n, err == nil, err
		}
	} else {
		f.settle(key, &c)
		i, err := f.chatBranch(key, c.Tip)
		if err != nil {
			return Node{}, false, err
		}
		if i < 0 {
			return Node{}, false, s.behind(gid, f, c.Tip)
		}
		b := f.Branches[i]
		if b.Status == Parked || b.Status == Abandoned {
			return Node{}, false, &ClosedError{Branch: b.Name, Status: b.Status}
		}
		if c.Tip != b.Tip {
			return Node{}, false, ErrBehind
		}
		write = func([]Node) (Node, bool, error) {
			n.Parent = c.Tip
			f.bind(key, b.ID) // a chat that wrote here is this branch's from now on
			n, err := s.addOn(gid, g, f, i, n, &pendingChats{Key: key})
			return n, err == nil, err
		}
	}
	var path []Node
	if c.Tip != "" {
		if path, err = s.Path(gid, c.Tip); err != nil {
			return Node{}, false, err
		}
	}
	n.Fingerprint = Fingerprint(path)
	if check != nil {
		prev, err := check(path, &n)
		if err != nil || prev != nil {
			if prev != nil {
				return *prev, false, nil
			}
			return Node{}, false, err
		}
	}
	n, _, err = write(path)
	if err != nil {
		return Node{}, false, err
	}
	c.Tip = n.ID
	chats[key] = c
	if err := s.saveChats(gid, chats); err != nil {
		return Node{}, false, err
	}
	return n, true, crash("chats")
}

// settle finishes the move of chat c that its branch's last write left
// undone (interrupted before chats.json was written). Only a chat on the
// branch that moved, and at the point it moved from, follows it.
func (f *branchFile) settle(key string, c *Chat) {
	p := f.Pending
	if p == nil || p.Seq != f.Seq || p.From != c.Tip || (p.Key != "" && p.Key != key) {
		return
	}
	moved := p.Branch
	if moved == "" { // written before bindings: the selected branch moved
		if sel := f.selected(); sel != nil {
			moved = sel.ID
		}
	}
	i := f.index(moved)
	if i < 0 || f.Branches[i].Tip != p.To {
		return
	}
	if id, ok := f.Bindings[key]; ok {
		if id != moved {
			return
		}
	} else if f.Branches[i].Status != Selected {
		return // an unbound chat only ever follows the selected branch
	}
	c.Tip = p.To
}

// behind explains why an unbound chat at tip can't write: its line is
// parked or abandoned (ClosedError), or it is simply behind. Both are ErrBehind.
func (s *Space) behind(gid string, f *branchFile, tip string) error {
	if f == nil || !f.recorded() || tip == "" {
		return ErrBehind
	}
	for _, b := range f.Branches {
		if b.Tip == tip && (b.Status == Parked || b.Status == Abandoned) {
			return &ClosedError{Branch: b.Name, Status: b.Status}
		}
	}
	return ErrBehind
}

// ContextFor is the context of the chat holding key: its tip's path. A chat
// bound to a branch reads along that branch, while it is selected or live;
// any other chat only while its tip is on the active path.
func (s *Space) ContextFor(gid, key string) (Pack, error) {
	unlock, err := s.lock()
	if err != nil {
		return Pack{}, err
	}
	defer unlock()
	g, f, r, err := s.check(gid)
	if err != nil {
		return Pack{}, err
	}
	chats, err := s.loadChats(gid)
	if err != nil {
		return Pack{}, err
	}
	c, ok := chats[key]
	if !ok {
		return Pack{}, ErrNoKey
	}
	if contains(f.Retired, key) {
		return Pack{}, ErrRetired
	}
	if f.recorded() && r == nil {
		f.settle(key, &c)
		i, err := f.chatBranch(key, c.Tip)
		if err != nil {
			return Pack{}, err
		}
		if i >= 0 {
			b := f.Branches[i]
			if b.Status == Parked || b.Status == Abandoned {
				return Pack{}, &ClosedError{Branch: b.Name, Status: b.Status}
			}
			line, err := s.Path(gid, b.Tip)
			if err != nil {
				return Pack{}, err
			}
			for k := range line {
				if line[k].ID == c.Tip {
					return s.pack(g, c.Tip, line[:k+1]), nil
				}
			}
			return Pack{}, ErrBehind
		}
	}
	if c.Tip != "" {
		if ok, err := s.IsActive(gid, c.Tip); err != nil {
			return Pack{}, err
		} else if !ok {
			return Pack{}, ErrBehind
		}
	}
	return s.Context(gid, c.Tip)
}

// Explore starts a live branch at node nid, named name (or after the node),
// and a chat bound to it. nid may be any node: the head, another branch's
// tip, or a node no line passes through now. The head and every other
// branch and chat stay as they are.
func (s *Space) Explore(gid, nid, name, source string) (Exploration, error) {
	b, key, err := s.explore(gid, nid, name, source)
	if err != nil {
		return Exploration{}, err
	}
	g, err := s.loadGraph(gid)
	if err != nil {
		return Exploration{}, err
	}
	path, err := s.Path(gid, b.Tip)
	if err != nil {
		return Exploration{}, err
	}
	return Exploration{Branch: b, Key: key, Pack: s.pack(g, b.Tip, path)}, nil
}

// Exploration is a branch Explore started: its chat's key, and the context
// that chat starts with (the path to where it forked, nothing else).
type Exploration struct {
	Branch Branch
	Key    string
	Pack   Pack
}

func (s *Space) explore(gid, nid, name, source string) (Branch, string, error) {
	unlock, err := s.lock()
	if err != nil {
		return Branch{}, "", err
	}
	defer unlock()
	g, f, err := s.writable(gid)
	if err != nil {
		return Branch{}, "", err
	}
	n, err := s.Node(gid, nid)
	if err != nil {
		return Branch{}, "", err
	}
	if err := s.materialize(gid, g, f); err != nil {
		return Branch{}, "", err
	}
	nodes, err := s.Nodes(gid)
	if err != nil {
		return Branch{}, "", err
	}
	b, err := makeBranch(derive(nodes, g.Head, f.Branches), n, name, "explore")
	if err != nil {
		return Branch{}, "", err
	}
	f.Branches = append(f.Branches, b)
	chats, err := s.loadChats(gid)
	if err != nil {
		return Branch{}, "", err
	}
	var key string
	for key == "" || chats[key].Key != "" || f.Bindings[key] != "" || contains(f.Retired, key) {
		key = newID(keyPrefix, func(k string) bool { _, ok := chats[k]; return ok }) + newID("", func(string) bool { return false })
	}
	// The branch and its binding first: a crash before chats.json leaves a
	// branch with no chat, never a chat with no branch.
	f.bind(key, b.ID)
	if err := s.commit(gid, &g, f, g.Head); err != nil {
		return Branch{}, "", err
	}
	chats[key] = Chat{Key: key, Tip: n.ID, Source: source, Created: now()}
	if err := s.saveChats(gid, chats); err != nil {
		return Branch{}, "", err
	}
	return b, key, crash("chats")
}

// ChatBranch is the branch the chat holding key writes to: by its binding,
// else the selected branch when the chat is at its tip. ok is false when it
// has none.
func (s *Space) ChatBranch(gid, key string) (b Branch, ok bool, err error) {
	unlock, err := s.lock()
	if err != nil {
		return Branch{}, false, err
	}
	defer unlock()
	_, f, _, err := s.check(gid)
	if err != nil {
		return Branch{}, false, err
	}
	chats, err := s.loadChats(gid)
	if err != nil {
		return Branch{}, false, err
	}
	c, found := chats[key]
	if !found {
		return Branch{}, false, ErrNoKey
	}
	if !f.recorded() {
		return Branch{}, false, nil
	}
	f.settle(key, &c)
	i, err := f.chatBranch(key, c.Tip)
	if err != nil || i < 0 {
		return Branch{}, false, err
	}
	return f.Branches[i], true, nil
}

// HasChatFrom reports whether any chat of the graph was issued to source
// ("claude-code" for a captured Claude Code session).
func (s *Space) HasChatFrom(gid, source string) (bool, error) {
	chats, err := s.loadChats(gid)
	if err != nil {
		return false, err
	}
	for _, c := range chats {
		if c.Source == source {
			return true, nil
		}
	}
	return false, nil
}

// BranchFrom continues from a node this chat has seen (its tip or an ancestor
// of it): the node becomes the head and a new key starts a fresh chat there.
// The old chat is retired, so its saves are refused from now on. (Explore is
// the parallel alternative: it keeps the head and the old chat.)
func (s *Space) BranchFrom(gid, key, nid, source string) (string, Node, error) {
	chats, err := s.loadChats(gid)
	if err != nil {
		return "", Node{}, err
	}
	c, ok := chats[key]
	if !ok {
		return "", Node{}, ErrNoKey
	}
	if c.Tip == "" {
		return "", Node{}, errors.New("this graph has no nodes yet, so there's nothing to go back to")
	}
	path, err := s.Path(gid, c.Tip)
	if err != nil {
		return "", Node{}, err
	}
	var target *Node
	for i := range path {
		if path[i].ID == nid || (nid != "" && strings.HasPrefix(path[i].ID, nid)) {
			if target != nil && target.ID != path[i].ID {
				return "", Node{}, fmt.Errorf("%q matches more than one node: use more of the id", nid)
			}
			target = &path[i]
		}
	}
	if target == nil {
		return "", Node{}, fmt.Errorf("node %q isn't in this chat's history: a chat can only go back to points it has seen", nid)
	}
	// This chat stops here, as before: it is retired, whatever its line
	// becomes later.
	if _, err := s.activate(gid, target.ID, key); err != nil {
		return "", Node{}, err
	}
	newKey, err := s.IssueKey(gid, target.ID, source)
	return newKey, *target, err
}

// dropChats removes the keys of chats whose tip was deleted: their history
// holds forgotten content, so they may not write again. Call with the lock held.
func (s *Space) dropChats(gid string, gone []Node) error {
	chats, err := s.loadChats(gid)
	if err != nil || len(chats) == 0 {
		return err
	}
	deleted := map[string]bool{}
	for _, n := range gone {
		deleted[n.ID] = true
	}
	changed := false
	for k, c := range chats {
		if deleted[c.Tip] {
			delete(chats, k)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	if len(chats) == 0 {
		err := os.Remove(s.chatsPath(gid))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return s.saveChats(gid, chats)
}
