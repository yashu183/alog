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
// A write succeeds only when the key's tip is the head. So once the user
// continues from another node (or another chat writes first), the old chat
// can neither write into the active branch nor read it: it never learns
// another key.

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

// IssueKey starts a chat at node tip (empty only for an empty graph).
func (s *Space) IssueKey(gid, tip, source string) (string, error) {
	unlock, err := s.lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	g, err := s.loadGraph(gid)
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
	chats, err := s.loadChats(gid)
	if err != nil {
		return "", err
	}
	key := newID(keyPrefix, func(k string) bool { _, ok := chats[k]; return ok }) + newID("", func(string) bool { return false })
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
	chats, err := s.loadChats(gid)
	if err != nil {
		return Node{}, err
	}
	c, ok := chats[key]
	if !ok {
		return Node{}, ErrNoKey
	}
	g, err := s.loadGraph(gid)
	if err != nil {
		return Node{}, err
	}
	if c.Tip != g.Head {
		return Node{}, ErrBehind
	}
	if c.Tip != "" {
		if path, err := s.Path(gid, c.Tip); err == nil {
			n.Fingerprint = Fingerprint(path)
		}
	} else {
		n.Fingerprint = Fingerprint(nil)
	}
	n.Parent = c.Tip
	n, err = s.addLocked(gid, g, n)
	if err != nil {
		return Node{}, err
	}
	c.Tip = n.ID
	chats[key] = c
	return n, s.saveChats(gid, chats)
}

// ContextFor is the context of the chat holding key: its tip's path. It is
// refused once the tip is off the active path.
func (s *Space) ContextFor(gid, key string) (Pack, error) {
	chats, err := s.loadChats(gid)
	if err != nil {
		return Pack{}, err
	}
	c, ok := chats[key]
	if !ok {
		return Pack{}, ErrNoKey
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

// BranchFrom continues from a node this chat has seen (its tip or an ancestor
// of it): the node becomes the head and a new key starts a fresh chat there.
// The old chat falls behind, so its saves are refused from now on.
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
	if _, err := s.Activate(gid, target.ID); err != nil {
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
