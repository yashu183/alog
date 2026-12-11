package brain

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Branches are named lines of a graph's tree (DESIGN.md, "Branches"). A
// branch is a pointer to a tip node with a status. It owns no nodes: a node
// belongs to every branch whose tip it leads to, and the parent-node tree
// doesn't change.
//
// Branch records live in the graph's branches.json, which older alog
// binaries never read or write. A graph without records works as before;
// its branches are worked out when read (the head's line is selected, every
// other line abandoned with no reason), and the records are written on the
// first branch operation.
//
// Once a graph has records, every change of the head goes through them, in
// this order, under the space lock:
//  1. the node file, when a node is added
//  2. branches.json, with seq raised and the head it means to set
//  3. graph.json, with that head and branch_seq = seq
//  4. chats.json, when a chat moves
//
// Reading compares graph.json with branches.json: a change this alog was
// interrupted in is finished, and anything else (an older binary moved the
// head or forgot nodes) needs review. Nothing ambiguous is reconciled by
// itself.

// Branch statuses.
const (
	Selected  = "selected"  // the chosen direction: its tip is the head
	Live      = "live"      // a candidate, still being explored
	Parked    = "parked"    // on hold, not ruled out
	Abandoned = "abandoned" // ruled out
)

// Branch is one named line of a graph.
type Branch struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Tip    string `json:"tip"`
	Fork   string `json:"fork,omitempty"` // the node it forked from (empty: from the root)
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"` // only ever what the person gave
	// History lists every status change, oldest first.
	History []BranchEvent `json:"history,omitempty"`
	Created time.Time     `json:"created"`
	// Implicit marks a branch worked out from the tree, not recorded yet.
	Implicit bool `json:"implicit,omitempty"`
}

// BranchEvent is one status change.
type BranchEvent struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	// Via says what made the change: select, park, abandon, resume, activate,
	// new, derived (recorded from the tree), review.
	Via string    `json:"via"`
	At  time.Time `json:"at"`
}

// Confirmation records that the person confirmed a decision, or accepted the
// agent's proposal, in a later turn. It is anchored on the node that turn
// wrote, and applies only to paths holding that anchor, so it never reaches
// another branch, even one forked later from before it. The decision's node
// file isn't changed.
type Confirmation struct {
	Node     string    `json:"node"`   // the decision confirmed
	Anchor   string    `json:"anchor"` // the node written in the same turn
	Evidence string    `json:"evidence"`
	Accepted bool      `json:"accepted,omitempty"` // it accepted the agent's proposal
	At       time.Time `json:"at"`
}

// Provenance says where a copied node came from. It is a reference only: it
// never makes anything current or not, and it survives the source being
// forgotten.
type Provenance struct {
	Node          string    `json:"node"` // the copy
	FromGraph     string    `json:"from_graph"`
	FromGraphName string    `json:"from_graph_name"`
	FromBranch    string    `json:"from_branch,omitempty"`
	FromNode      string    `json:"from_node"`
	At            time.Time `json:"at"`
}

// pendingChats is the chat move a branch change still has to make (step 4).
// A chat left at From after an interruption is moved to To on its next write,
// if nothing changed since (Seq).
type pendingChats struct {
	Key string `json:"key,omitempty"` // empty: every chat at From on Branch
	// Branch is the branch that moved: only chats on it move with it.
	Branch string `json:"branch,omitempty"`
	From   string `json:"from"`
	To     string `json:"to"`
	Seq    int64  `json:"seq"`
}

type branchFile struct {
	Seq      int64         `json:"seq"`
	Head     string        `json:"head"`      // the head the last change set
	PrevHead string        `json:"prev_head"` // the head before it
	Branches []Branch      `json:"branches,omitempty"`
	Pending  *pendingChats `json:"pending_chats,omitempty"`
	// Recovered lists what was finished after an interruption, newest last.
	Recovered     []string       `json:"recovered,omitempty"`
	Confirmations []Confirmation `json:"confirmations,omitempty"`
	Copies        []Provenance   `json:"copies,omitempty"`
	// Bindings ties chat keys to the branch they write to (key → branch id).
	// A binding is authoritative: a chat bound to a branch never writes to
	// another one, whatever their tips. They live here, not in chats.json,
	// because older binaries rewrite chats.json and would drop them.
	Bindings map[string]string `json:"bindings,omitempty"`
	// Retired lists chat keys that stopped saving because the person moved
	// on from them (branch_from, Continue from, Make active).
	Retired []string `json:"retired_chats,omitempty"`
}

// recorded reports whether the graph has branch records. Confirmations and
// copies alone don't make it so.
func (f *branchFile) recorded() bool { return len(f.Branches) > 0 }

// index is the position of branch id in f.Branches, or -1.
func (f *branchFile) index(id string) int {
	for i := range f.Branches {
		if f.Branches[i].ID == id {
			return i
		}
	}
	return -1
}

func (f *branchFile) bind(key, branch string) {
	if f.Bindings == nil {
		f.Bindings = map[string]string{}
	}
	f.Bindings[key] = branch
}

func (f *branchFile) retire(keys ...string) {
	for _, k := range keys {
		if k != "" && !contains(f.Retired, k) {
			f.Retired = append(f.Retired, k)
		}
	}
}

// atTip resolves a node to the one recorded branch ending there: the only
// one, or else the selected one. It returns -1 when none ends there, and an
// error when several do and none of them is selected.
func (f *branchFile) atTip(tip string) (int, error) {
	if tip == "" {
		return -1, nil
	}
	var hits []int
	sel := -1
	for i, b := range f.Branches {
		if b.Tip == tip {
			hits = append(hits, i)
			if b.Status == Selected {
				sel = i
			}
		}
	}
	switch {
	case len(hits) == 1:
		return hits[0], nil
	case sel >= 0:
		return sel, nil
	case len(hits) > 1:
		return -1, fmt.Errorf("%w: %d branches end at %s and none is selected", ErrAmbiguousBranch, len(hits), tip)
	}
	return -1, nil
}

// chatBranch finds the branch the chat holding key writes to, on a graph with
// records. The binding decides. A chat without one (issued before bindings,
// or while the graph had no records) keeps today's rule: it writes only to
// the selected branch, from its tip. It returns -1 when the chat has no
// branch it may write to, with the reason.
func (f *branchFile) chatBranch(key, tip string) (int, error) {
	if contains(f.Retired, key) {
		return -1, ErrRetired
	}
	if id, ok := f.Bindings[key]; ok {
		i := f.index(id)
		if i < 0 {
			return -1, &ChatError{Err: ErrBranchGone, Detail: fmt.Sprintf("its branch %s no longer exists", orNone(id))}
		}
		return i, nil
	}
	sel := -1
	for i, b := range f.Branches {
		if b.Status == Selected {
			sel = i
		}
	}
	if sel >= 0 && tip != "" && f.Branches[sel].Tip == tip {
		return sel, nil
	}
	return -1, nil
}

func (f *branchFile) selected() *Branch {
	for i := range f.Branches {
		if f.Branches[i].Status == Selected {
			return &f.Branches[i]
		}
	}
	return nil
}

// Errors for branch operations.
var (
	ErrNeedsReview  = errors.New("needs review")
	ErrBranchClosed = errors.New("this branch is closed")
	ErrRevisesOff   = errors.New("revises names a decision that isn't on this path")
	ErrNewerFormat  = errors.New("written by a newer alog")
	// ErrBranchGone means a chat's branch was dropped or forgotten.
	ErrBranchGone = errors.New("this chat's branch no longer exists")
	// ErrAmbiguousBranch means several branches end at a node and nothing
	// says which one is meant.
	ErrAmbiguousBranch = errors.New("more than one branch ends here")
	// ErrRetired means the person moved on from this chat (branch_from,
	// Continue from, Make active). It is ErrBehind too.
	ErrRetired = fmt.Errorf("this chat continued elsewhere: %w", ErrBehind)
)

// ChatError says why a chat can't write to its branch. It is also ErrBehind,
// so callers that stop saving on ErrBehind stop here too.
type ChatError struct {
	Err    error
	Detail string
}

func (e *ChatError) Error() string { return fmt.Sprintf("%v: %s (%v)", e.Err, e.Detail, ErrBehind) }
func (e *ChatError) Is(target error) bool {
	return target == ErrBehind || errors.Is(e.Err, target)
}

// ClosedError says a chat's branch is parked or abandoned. It is also
// ErrBehind, so callers that stop saving on ErrBehind stop here too.
type ClosedError struct{ Branch, Status string }

func (e *ClosedError) Error() string {
	return fmt.Sprintf("branch %q is %s: resume and select it to keep saving here (%v)", e.Branch, e.Status, ErrBehind)
}
func (e *ClosedError) Is(target error) bool { return target == ErrBehind || target == ErrBranchClosed }

// formatVersion is the newest storage format this alog knows. Format 2 adds
// branches.json, format 3 point nodes. A space records the highest format
// written to it, so older binaries refuse data newer than they understand:
// one that knows only format 2 would read a point as an idea and could drop
// its decisions.
const formatVersion = 3

// Formats a write can need.
const (
	formatBranches = 2
	formatPoints   = 3
)

func (s *Space) formatPath() string { return filepath.Join(s.Dir, "format") }

func (s *Space) checkFormat() error {
	data, err := os.ReadFile(s.formatPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	v, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return fmt.Errorf("space %s: unreadable format marker %q", s.Dir, strings.TrimSpace(string(data)))
	}
	if v > formatVersion {
		return fmt.Errorf("space %s uses format %d, %w (this one knows %d): update alog", s.Dir, v, ErrNewerFormat, formatVersion)
	}
	return nil
}

// markFormat records that the space holds data of format v, unless it
// already records v or newer.
func (s *Space) markFormat(v int) error {
	if data, err := os.ReadFile(s.formatPath()); err == nil {
		if have, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && have >= v {
			return nil
		}
	}
	tmp := s.formatPath() + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(v)+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.formatPath())
}

// crashAt, when set by a test, is called after each write step of a branch
// change. An error stops the change there, as if the process had died.
var crashAt func(step string) error

func crash(step string) error {
	if crashAt != nil {
		return crashAt(step)
	}
	return nil
}

func (s *Space) branchesPath(gid string) string {
	return filepath.Join(s.graphDir(gid), "branches.json")
}

func (s *Space) loadBranchFile(gid string) (*branchFile, error) {
	f := &branchFile{}
	err := readJSON(s.branchesPath(gid), f)
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	return f, err
}

func (s *Space) saveBranchFile(gid string, f *branchFile) error {
	return writeJSON(s.branchesPath(gid), f)
}

// Review explains why a graph needs review: what the branch records say
// against what graph.json and the node files say.
type Review struct {
	Problems []string `json:"problems"`
	// HeadMismatch: graph.json's head was changed outside this alog.
	HeadMismatch bool   `json:"head_mismatch"`
	BranchesHead string `json:"branches_head"` // the head the branch records say
	GraphHead    string `json:"graph_head"`    // the head graph.json says
	// Between are the nodes on graph.json's line that no recorded branch reaches.
	Between []string `json:"between,omitempty"`
	// Missing are the branches whose tip or fork node no longer exists.
	Missing []string `json:"missing,omitempty"`
}

// check compares graph.json with the branch records. It finishes a change
// this alog was interrupted in (writing graph.json), and returns a review
// for anything else. Call with the lock held.
func (s *Space) check(gid string) (Graph, *branchFile, *Review, error) {
	g, err := s.loadGraph(gid)
	if err != nil {
		return g, nil, nil, err
	}
	f, err := s.loadBranchFile(gid)
	if err != nil {
		return g, nil, nil, err
	}
	if !f.recorded() {
		return g, f, nil, nil
	}
	finish := func(what string) error {
		g.Head, g.BranchSeq = f.Head, f.Seq
		if err := s.saveGraph(g); err != nil {
			return err
		}
		f.Recovered = append(f.Recovered, now().Format(time.RFC3339)+" "+what)
		if len(f.Recovered) > 20 {
			f.Recovered = f.Recovered[len(f.Recovered)-20:]
		}
		return s.saveBranchFile(gid, f)
	}
	switch {
	case g.BranchSeq == f.Seq && g.Head == f.Head:
	case g.BranchSeq == 0 && g.Head == f.Head:
		// graph.json lost branch_seq but the head is where the branches say:
		// an older alog rewrote it (a rename, say). Writing it back changes
		// nothing else.
		if err := finish("graph.json was rewritten without branch_seq (an older alog?): written back, head unchanged"); err != nil {
			return g, f, nil, err
		}
	case g.BranchSeq == f.Seq-1 && g.Head == f.PrevHead && (g.BranchSeq > 0 || f.Seq == 1):
		// Stopped between writing branches.json and graph.json: graph.json is
		// exactly as the change before left it.
		if err := finish(fmt.Sprintf("finished an interrupted change: head %s", f.Head)); err != nil {
			return g, f, nil, err
		}
	}
	r := &Review{BranchesHead: f.Head, GraphHead: g.Head}
	if g.BranchSeq != f.Seq || g.Head != f.Head {
		r.HeadMismatch = true
		why := "graph.json was changed outside this alog"
		if g.BranchSeq == 0 {
			why = "an older alog changed the head"
		}
		r.Problems = append(r.Problems, fmt.Sprintf("%s: the branches say the head is %s, graph.json says %s", why, orNone(f.Head), orNone(g.Head)))
	}
	if sel := f.selected(); sel == nil {
		r.Problems = append(r.Problems, "no branch is selected")
	} else if sel.Tip != f.Head {
		r.Problems = append(r.Problems, fmt.Sprintf("the selected branch %q ends at %s, not at the head %s", sel.Name, sel.Tip, orNone(f.Head)))
	}
	for _, b := range f.Branches {
		for _, id := range []string{b.Tip, b.Fork} {
			if id == "" {
				continue
			}
			if _, err := s.loadNode(gid, id); errors.Is(err, ErrNotFound) {
				r.Missing = append(r.Missing, b.ID)
				r.Problems = append(r.Problems, fmt.Sprintf("branch %q: node %s no longer exists (forgotten by an older alog?)", b.Name, id))
				break
			}
		}
	}
	if g.Head != "" {
		if _, err := s.loadNode(gid, g.Head); errors.Is(err, ErrNotFound) {
			r.Problems = append(r.Problems, fmt.Sprintf("graph.json's head %s no longer exists", g.Head))
		}
	}
	if len(r.Problems) == 0 {
		return g, f, nil, nil
	}
	if r.HeadMismatch && g.Head != "" {
		covered := map[string]bool{}
		for _, b := range f.Branches {
			if p, err := s.pathRaw(gid, b.Tip); err == nil {
				for _, n := range p {
					covered[n.ID] = true
				}
			}
		}
		if p, err := s.pathRaw(gid, g.Head); err == nil {
			for _, n := range p {
				if !covered[n.ID] {
					r.Between = append(r.Between, n.ID)
				}
			}
		}
	}
	return g, f, r, nil
}

func orNone(id string) string {
	if id == "" {
		return "(none)"
	}
	return id
}

// writable loads a graph for a write that may move the head. Call with the
// lock held. A graph that needs review is refused.
func (s *Space) writable(gid string) (Graph, *branchFile, error) {
	g, f, r, err := s.check(gid)
	if err != nil {
		return g, f, err
	}
	if r != nil {
		return g, f, needsReview(g, r)
	}
	return g, f, nil
}

func needsReview(g Graph, r *Review) error {
	return fmt.Errorf("graph %q %w: %s. See alog branch review", g.Name, ErrNeedsReview, strings.Join(r.Problems, "; "))
}

// commit writes a branch change: branches.json, then graph.json with the
// new head. Call with the lock held, on a graph that has records.
func (s *Space) commit(gid string, g *Graph, f *branchFile, head string) error {
	f.PrevHead = g.Head
	f.Seq++
	f.Head = head
	if f.Pending != nil && f.Pending.Seq != f.Seq {
		f.Pending = nil
	}
	if f.recorded() {
		if err := s.markFormat(formatBranches); err != nil {
			return err
		}
	}
	if err := s.saveBranchFile(gid, f); err != nil {
		return err
	}
	if err := crash("branches"); err != nil {
		return err
	}
	g.Head, g.BranchSeq = head, f.Seq
	if !f.recorded() {
		g.BranchSeq = 0
	}
	if err := s.saveGraph(*g); err != nil {
		return err
	}
	return crash("graph")
}

// ---------------------------------------------------------------------------
// Working out branches from the tree

// derive returns the graph's branches: the recorded ones, then one for each
// line no recorded branch reaches. Without records, the head's line is
// selected and every other line abandoned, with no reason. Worked-out
// branches are named after their first node, and their id comes from it, so
// it stays the same as the line grows.
//
// A point merged into a later copy (superseded) isn't a branch, even as a
// leaf: its decisions live on in the copy, so its line is history. Nor is
// an aside or an option nobody picked: they stand beside a line.
func derive(nodes []Node, head string, recorded []Branch) []Branch {
	byID := map[string]Node{}
	hasChild := map[string]bool{}
	merged := map[string]bool{}
	for _, n := range nodes {
		byID[n.ID] = n
		if n.Parent != "" {
			hasChild[n.Parent] = true
		}
		if n.Kind == Point && n.Supersedes != "" {
			merged[n.Supersedes] = true
		}
	}
	out := append([]Branch(nil), recorded...)
	covered := map[string]bool{}
	cover := func(tip string) {
		for id, seen := tip, map[string]bool{}; id != "" && !seen[id]; id = byID[id].Parent {
			seen[id] = true
			covered[id] = true
		}
	}
	names := map[string]bool{}
	for _, b := range recorded {
		cover(b.Tip)
		names[strings.ToLower(b.Name)] = true
	}
	ids := map[string]bool{}
	for _, b := range recorded {
		ids[b.ID] = true
	}
	add := func(tip, status string) {
		// Walk up to the first node another branch reaches.
		first, fork := tip, ""
		for id := tip; id != ""; {
			p := byID[id].Parent
			if p == "" || covered[p] {
				first, fork = id, p
				break
			}
			if _, ok := byID[p]; !ok {
				first = id
				break
			}
			id = p
		}
		b := Branch{ID: "b" + strings.TrimPrefix(first, "n"), Tip: tip, Fork: fork, Status: status, Implicit: true, Created: byID[first].Created}
		if !validID(b.ID) || ids[b.ID] {
			b.ID = "b" + strings.TrimPrefix(tip, "n")
		}
		b.Name = uniqueName(names, shortTitle(byID[first].Title))
		if status == Selected {
			b.Name = uniqueName(names, "main")
		}
		ids[b.ID] = true
		cover(tip)
		out = append(out, b)
	}
	if len(recorded) == 0 && head != "" {
		if _, ok := byID[head]; ok {
			add(head, Selected)
		}
	}
	var leaves []Node
	for _, n := range nodes {
		if !hasChild[n.ID] && !covered[n.ID] && !((merged[n.ID] || sideNode(n)) && n.ID != head) {
			leaves = append(leaves, n)
		}
	}
	sort.SliceStable(leaves, func(i, j int) bool { return leaves[i].Created.Before(leaves[j].Created) })
	for _, l := range leaves {
		if !covered[l.ID] {
			add(l.ID, Abandoned)
		}
	}
	return out
}

func shortTitle(t string) string {
	t = oneLine(t)
	if t == "" {
		return "branch"
	}
	if r := []rune(t); len(r) > 40 {
		t = strings.TrimSpace(string(r[:39])) + "…"
	}
	return t
}

func uniqueName(taken map[string]bool, name string) string {
	n := name
	for i := 2; taken[strings.ToLower(n)]; i++ {
		n = fmt.Sprintf("%s (%d)", name, i)
	}
	taken[strings.ToLower(n)] = true
	return n
}

// BranchInfo is what Branches returns: every branch, and what's wrong if the
// graph needs review.
type BranchInfo struct {
	Branches []Branch `json:"branches"`
	// Recorded: the graph has branch records. Without them, every branch is
	// worked out from the tree.
	Recorded  bool     `json:"recorded"`
	Review    *Review  `json:"review,omitempty"`
	Recovered []string `json:"recovered,omitempty"`
}

// Branches lists a graph's branches, the selected one first. It finishes a
// change this alog was interrupted in, like any write would.
func (s *Space) Branches(gid string) (BranchInfo, error) {
	unlock, err := s.lock()
	if err != nil {
		return BranchInfo{}, err
	}
	defer unlock()
	g, f, r, err := s.check(gid)
	if err != nil {
		return BranchInfo{}, err
	}
	nodes, err := s.Nodes(gid)
	if err != nil {
		return BranchInfo{}, err
	}
	list := derive(nodes, g.Head, f.Branches)
	sort.SliceStable(list, func(i, j int) bool { return rank(list[i].Status) < rank(list[j].Status) })
	return BranchInfo{Branches: list, Recorded: f.recorded(), Review: r, Recovered: f.Recovered}, nil
}

func rank(status string) int {
	switch status {
	case Selected:
		return 0
	case Live:
		return 1
	case Parked:
		return 2
	}
	return 3
}

// materialize records the worked-out branches of a graph that has none yet.
// Call with the lock held.
func (s *Space) materialize(gid string, g Graph, f *branchFile) error {
	if f.recorded() {
		return nil
	}
	if g.Head == "" {
		return errors.New("this graph has no nodes yet, so it has no branches")
	}
	nodes, err := s.Nodes(gid)
	if err != nil {
		return err
	}
	at := now()
	for _, b := range derive(nodes, g.Head, nil) {
		b.Implicit = false
		b.Created = at
		b.History = []BranchEvent{{Status: b.Status, Via: "derived", At: at}}
		f.Branches = append(f.Branches, b)
	}
	// The chats at the head are the selected branch's: bind them. Every
	// other chat stays unbound, so it keeps the rule it had (it writes only
	// once its tip is the selected branch's), and a line left behind never
	// starts taking writes from its old chats by being resumed.
	chats, err := s.loadChats(gid)
	if err != nil {
		return err
	}
	if sel := f.selected(); sel != nil {
		for k, c := range chats {
			if _, ok := f.Bindings[k]; !ok && !contains(f.Retired, k) && c.Tip == sel.Tip {
				f.bind(k, sel.ID)
			}
		}
	}
	return nil
}

// findBranch finds a branch by id, unique id prefix or name.
func findBranch(list []Branch, ref string) (int, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return -1, errors.New("name a branch")
	}
	hit := -1
	for i, b := range list {
		if b.ID == ref || strings.EqualFold(b.Name, ref) {
			return i, nil
		}
		if strings.HasPrefix(b.ID, ref) {
			if hit >= 0 {
				return -1, fmt.Errorf("%q matches more than one branch: use more of the id", ref)
			}
			hit = i
		}
	}
	if hit < 0 {
		return -1, fmt.Errorf("no branch %q in this graph: %w", ref, ErrNotFound)
	}
	return hit, nil
}

// branchOp runs a branch change: under the lock, on a graph that doesn't
// need review, with its branches recorded first. change edits the records
// and returns the new head.
func (s *Space) branchOp(gid string, change func(g Graph, f *branchFile, all []Branch) (string, error)) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	g, f, err := s.writable(gid)
	if err != nil {
		return err
	}
	if err := s.materialize(gid, g, f); err != nil {
		return err
	}
	nodes, err := s.Nodes(gid)
	if err != nil {
		return err
	}
	all := derive(nodes, g.Head, f.Branches)
	head, err := change(g, f, all)
	if err != nil {
		return err
	}
	return s.commit(gid, &g, f, head)
}

// record makes sure branch all[i] is recorded, and returns its index in f.
func record(f *branchFile, b Branch) int {
	for i := range f.Branches {
		if f.Branches[i].ID == b.ID {
			return i
		}
	}
	b.Implicit = false
	b.Created = now()
	b.History = []BranchEvent{{Status: b.Status, Via: "derived", At: b.Created}}
	f.Branches = append(f.Branches, b)
	return len(f.Branches) - 1
}

func setStatus(b *Branch, status, reason, via string) {
	reason = oneLine(reason)
	b.Status, b.Reason = status, reason
	b.History = append(b.History, BranchEvent{Status: status, Reason: reason, Via: via, At: now()})
}

// selectIn makes branch i selected and the one selected before it live.
func selectIn(f *branchFile, i int, reason, via string) {
	for j := range f.Branches {
		if j != i && f.Branches[j].Status == Selected {
			setStatus(&f.Branches[j], Live, "", via)
		}
	}
	if f.Branches[i].Status != Selected || reason != "" {
		setStatus(&f.Branches[i], Selected, reason, via)
	}
}

// SelectBranch makes a branch the chosen direction: its tip becomes the
// head. The branch selected before becomes live, never abandoned by itself.
// reason is recorded only if given.
func (s *Space) SelectBranch(gid, ref, reason string) (Branch, error) {
	var out Branch
	err := s.branchOp(gid, func(g Graph, f *branchFile, all []Branch) (string, error) {
		i, err := findBranch(all, ref)
		if err != nil {
			return "", err
		}
		j := record(f, all[i])
		selectIn(f, j, reason, "select")
		out = f.Branches[j]
		return out.Tip, nil
	})
	return out, err
}

// ParkBranch puts a branch on hold, AbandonBranch rules it out. Its chats
// can't save until it is resumed and selected. The selected branch can't be
// parked or abandoned: select another first.
func (s *Space) ParkBranch(gid, ref, reason string) (Branch, error) {
	return s.closeBranch(gid, ref, reason, Parked)
}

// AbandonBranch rules a branch out, with the person's reason if they gave one.
func (s *Space) AbandonBranch(gid, ref, reason string) (Branch, error) {
	return s.closeBranch(gid, ref, reason, Abandoned)
}

func (s *Space) closeBranch(gid, ref, reason, status string) (Branch, error) {
	var out Branch
	err := s.branchOp(gid, func(g Graph, f *branchFile, all []Branch) (string, error) {
		i, err := findBranch(all, ref)
		if err != nil {
			return "", err
		}
		if all[i].Status == Selected {
			return "", fmt.Errorf("branch %q is the selected one: select another branch first", all[i].Name)
		}
		j := record(f, all[i])
		via := "abandon"
		if status == Parked {
			via = "park"
		}
		setStatus(&f.Branches[j], status, reason, via)
		out = f.Branches[j]
		return g.Head, nil
	})
	return out, err
}

// ResumeBranch brings a parked or abandoned branch back to live. Nothing is
// rewritten.
func (s *Space) ResumeBranch(gid, ref string) (Branch, error) {
	var out Branch
	err := s.branchOp(gid, func(g Graph, f *branchFile, all []Branch) (string, error) {
		i, err := findBranch(all, ref)
		if err != nil {
			return "", err
		}
		if st := all[i].Status; st != Parked && st != Abandoned {
			return "", fmt.Errorf("branch %q is %s, not parked or abandoned", all[i].Name, st)
		}
		j := record(f, all[i])
		setStatus(&f.Branches[j], Live, "", "resume")
		out = f.Branches[j]
		return g.Head, nil
	})
	return out, err
}

// NewBranch starts a live branch at node nid, named name, with no chat. The
// head doesn't move. nid may be another branch's tip. Explore also opens a
// chat on it.
func (s *Space) NewBranch(gid, nid, name string) (Branch, error) {
	var out Branch
	err := s.branchOp(gid, func(g Graph, f *branchFile, all []Branch) (string, error) {
		n, err := s.Node(gid, nid)
		if err != nil {
			return "", err
		}
		b, err := makeBranch(all, n, name, "new")
		if err != nil {
			return "", err
		}
		out = b
		f.Branches = append(f.Branches, out)
		return g.Head, nil
	})
	return out, err
}

// makeBranch makes a live branch ending at n, named name (or after n). Several
// branches may end at one node: chats tell them apart by id.
func makeBranch(all []Branch, n Node, name, via string) (Branch, error) {
	names := map[string]bool{}
	for _, b := range all {
		names[strings.ToLower(b.Name)] = true
	}
	name = oneLine(name)
	if name == "" {
		name = "from " + shortTitle(n.Title)
	} else if names[strings.ToLower(name)] {
		return Branch{}, fmt.Errorf("branch %q: %w", name, ErrExists)
	}
	at := now()
	return Branch{ID: newBranchID(all), Name: uniqueName(names, name), Tip: n.ID, Fork: n.ID, Status: Live, Created: at,
		History: []BranchEvent{{Status: Live, Via: via, At: at}}}, nil
}

func newBranchID(all []Branch) string {
	return newID("b", func(id string) bool {
		for _, b := range all {
			if b.ID == id {
				return true
			}
		}
		return false
	})
}

// activateLocked moves the head of a graph with branch records to nid,
// through its branches: the branch ending at nid is selected, or a new one
// starting there. The branch selected before becomes live. Call with the
// lock held.
//
// This is "continue from here", so it keeps its old meaning for chats: the
// chats of the line left behind stop saving (they are retired), and so does
// the chat holding key, when given (branch_from). The line itself stays live.
func (s *Space) activateLocked(gid string, g *Graph, f *branchFile, nid, key string) error {
	nodes, err := s.Nodes(gid)
	if err != nil {
		return err
	}
	all := derive(nodes, g.Head, f.Branches)
	prev := ""
	if sel := f.selected(); sel != nil {
		prev = sel.ID
		if sel.Tip == nid && g.Head == nid && key == "" {
			return nil
		}
	}
	i := -1
	if key != "" {
		// branch_from to the chat's own tip continues its own branch.
		if j, err := f.chatBranch(key, ""); err == nil && j >= 0 && f.Branches[j].Tip == nid {
			i = indexByID(all, f.Branches[j].ID)
		}
	}
	if i < 0 {
		var hits []int
		for k, b := range all {
			if b.Tip == nid {
				hits = append(hits, k)
				if b.Status == Selected {
					hits = []int{k}
					break
				}
			}
		}
		// Several unselected branches ending here: none is guessed, the
		// continuation gets a branch of its own.
		if len(hits) == 1 {
			i = hits[0]
		}
	}
	var j int
	if i >= 0 {
		j = record(f, all[i])
	} else {
		n, err := s.loadNode(gid, nid)
		if err != nil {
			return err
		}
		names := map[string]bool{}
		for _, b := range all {
			names[strings.ToLower(b.Name)] = true
		}
		at := now()
		f.Branches = append(f.Branches, Branch{ID: newBranchID(all), Name: uniqueName(names, "from "+shortTitle(n.Title)), Tip: nid, Fork: nid, Status: Live, Created: at,
			History: []BranchEvent{{Status: Live, Via: "activate", At: at}}})
		j = len(f.Branches) - 1
	}
	if prev != "" && f.Branches[j].ID != prev {
		for k, b := range f.Bindings {
			if b == prev {
				f.retire(k)
			}
		}
	}
	f.retire(key)
	selectIn(f, j, "", "activate")
	return s.commit(gid, g, f, nid)
}

func indexByID(list []Branch, id string) int {
	for i, b := range list {
		if b.ID == id {
			return i
		}
	}
	return -1
}

// ---------------------------------------------------------------------------
// Review

// How a head mismatch is resolved.
const (
	// KeepBranches puts the head back where the branch records say. The line
	// graph.json's head was on is kept as a parked branch: nothing is deleted.
	KeepBranches = "keep-branches"
	// AdoptHead makes graph.json's head the selected branch's tip: an existing
	// branch, one extended to it, or a new one. The branch selected before
	// becomes live.
	AdoptHead = "adopt-head"
)

// ResolveHead resolves a head that was moved outside this alog. Both lines
// stay in the tree as branches: no node is deleted or changed.
func (s *Space) ResolveHead(gid, how string) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	g, f, r, err := s.check(gid)
	if err != nil {
		return err
	}
	if r == nil || !r.HeadMismatch {
		return errors.New("the head needs no review")
	}
	nodes, err := s.Nodes(gid)
	if err != nil {
		return err
	}
	byID := map[string]Node{}
	for _, n := range nodes {
		byID[n.ID] = n
	}
	all := derive(nodes, g.Head, f.Branches)
	switch how {
	case KeepBranches:
		sel := f.selected()
		if sel == nil {
			return errors.New("no branch is selected, so there is nowhere to put the head back: use adopt-head")
		}
		if _, ok := byID[sel.Tip]; !ok {
			return fmt.Errorf("the selected branch's tip %s no longer exists: use adopt-head", sel.Tip)
		}
		if g.Head != "" && g.Head != sel.Tip {
			if _, ok := byID[g.Head]; ok && !onAnyLine(byID, f.Branches, g.Head) {
				// The other line, kept as a branch.
				for _, b := range all {
					if b.Implicit && b.Tip == g.Head {
						b.Status = Parked
						j := record(f, b)
						f.Branches[j].History = []BranchEvent{{Status: Parked, Via: "review", At: now()}}
					}
				}
				if !onAnyLine(byID, f.Branches, g.Head) {
					at := now()
					f.Branches = append(f.Branches, Branch{ID: newBranchID(all), Name: uniqueName(names(all), "outside change"), Tip: g.Head, Fork: g.Head, Status: Parked, Created: at,
						History: []BranchEvent{{Status: Parked, Via: "review", At: at}}})
				}
			}
		}
		return s.commit(gid, &g, f, sel.Tip)
	case AdoptHead:
		if g.Head == "" {
			return errors.New("graph.json has no head to adopt")
		}
		if _, ok := byID[g.Head]; !ok {
			return fmt.Errorf("graph.json's head %s no longer exists: use keep-branches", g.Head)
		}
		j := -1
		for k, b := range f.Branches {
			if b.Tip == g.Head {
				j = k
			}
		}
		if j < 0 {
			// A recorded branch the head is beyond (an older alog added nodes
			// after its tip) is extended to it.
			for k, b := range f.Branches {
				if isAncestor(byID, b.Tip, g.Head) && (j < 0 || f.Branches[k].Status == Selected) {
					j = k
				}
			}
			if j >= 0 {
				f.Branches[j].Tip = g.Head
			}
		}
		if j < 0 {
			at := now()
			f.Branches = append(f.Branches, Branch{ID: newBranchID(all), Name: uniqueName(names(all), "adopted head"), Tip: g.Head, Fork: g.Head, Status: Live, Created: at,
				History: []BranchEvent{{Status: Live, Via: "review", At: at}}})
			j = len(f.Branches) - 1
		}
		selectIn(f, j, "", "review")
		return s.commit(gid, &g, f, g.Head)
	}
	return fmt.Errorf("resolve the head with %s or %s", KeepBranches, AdoptHead)
}

// RepointBranch points a branch whose tip was forgotten at another node.
func (s *Space) RepointBranch(gid, ref, nid string) (Branch, error) {
	return s.fixMissing(gid, ref, func(f *branchFile, i int) error {
		n, err := s.Node(gid, nid)
		if err != nil {
			return err
		}
		b := &f.Branches[i]
		b.Tip, b.Fork = n.ID, n.ID
		b.History = append(b.History, BranchEvent{Status: b.Status, Via: "review", At: now()})
		return nil
	})
}

// DropBranch deletes the record of a branch whose tip was forgotten. Its
// nodes are already gone: nothing else changes.
func (s *Space) DropBranch(gid, ref string) (Branch, error) {
	return s.fixMissing(gid, ref, func(f *branchFile, i int) error {
		if f.Branches[i].Status == Selected {
			return errors.New("this is the selected branch: select another one first, or point it at a node")
		}
		f.Branches = append(f.Branches[:i], f.Branches[i+1:]...)
		return nil
	})
}

func (s *Space) fixMissing(gid, ref string, fix func(f *branchFile, i int) error) (Branch, error) {
	unlock, err := s.lock()
	if err != nil {
		return Branch{}, err
	}
	defer unlock()
	g, f, r, err := s.check(gid)
	if err != nil {
		return Branch{}, err
	}
	if r != nil && r.HeadMismatch {
		return Branch{}, fmt.Errorf("resolve the head first: alog branch resolve --%s or --%s", KeepBranches, AdoptHead)
	}
	i, err := findBranch(f.Branches, ref)
	if err != nil {
		return Branch{}, err
	}
	if r == nil || !contains(r.Missing, f.Branches[i].ID) {
		return Branch{}, fmt.Errorf("branch %q isn't missing its tip", f.Branches[i].Name)
	}
	out := f.Branches[i]
	if err := fix(f, i); err != nil {
		return Branch{}, err
	}
	head := g.Head
	if sel := f.selected(); sel != nil {
		head = sel.Tip
	}
	if err := s.commit(gid, &g, f, head); err != nil {
		return Branch{}, err
	}
	if i < len(f.Branches) && f.Branches[i].ID == out.ID {
		out = f.Branches[i]
	}
	return out, nil
}

func contains(list []string, x string) bool {
	for _, y := range list {
		if y == x {
			return true
		}
	}
	return false
}

func names(all []Branch) map[string]bool {
	m := map[string]bool{}
	for _, b := range all {
		m[strings.ToLower(b.Name)] = true
	}
	return m
}

// isAncestor reports whether a is b or one of its ancestors.
func isAncestor(byID map[string]Node, a, b string) bool {
	for id, seen := b, map[string]bool{}; id != "" && !seen[id]; id = byID[id].Parent {
		seen[id] = true
		if id == a {
			return true
		}
	}
	return false
}

func onAnyLine(byID map[string]Node, list []Branch, nid string) bool {
	for _, b := range list {
		if isAncestor(byID, nid, b.Tip) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Confirmations

// Confirm records that the person confirmed decision nid (or accepted it, if
// the agent proposed it), with their sentence. anchor is the node written in
// the same turn: it must come after nid on the same path. The confirmation
// applies only to paths holding anchor, and nid's file isn't changed.
func (s *Space) Confirm(gid, nid, anchor, evidence string) error {
	evidence = cleanChoice(Choice{Evidence: evidence}).Evidence
	if evidence == "" {
		return errors.New("a confirmation needs the person's sentence")
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	path, err := s.Path(gid, anchor)
	if err != nil {
		return err
	}
	var n *Node
	for i := range path[:len(path)-1] {
		if path[i].ID == nid {
			n = &path[i]
		}
	}
	if n == nil {
		return fmt.Errorf("decision %s isn't before %s on its path: %w", nid, anchor, ErrInactive)
	}
	if n.Kind != Decision || n.Decision == nil {
		return fmt.Errorf("%s is a %s, not a decision", nid, n.Kind)
	}
	f, err := s.loadBranchFile(gid)
	if err != nil {
		return err
	}
	f.Confirmations = append(f.Confirmations, Confirmation{Node: nid, Anchor: anchor, Evidence: evidence, Accepted: n.Decision.By != ByUser, At: now()})
	return s.saveBranchFile(gid, f)
}

// applyConfirmations returns path with the confirmations anchored on it
// applied to the decisions before their anchors. Nothing is written.
func applyConfirmations(path []Node, confs []Confirmation) []Node {
	if len(confs) == 0 {
		return path
	}
	pos := map[string]int{}
	for i, n := range path {
		pos[n.ID] = i
	}
	for _, c := range confs {
		a, ok := pos[c.Anchor]
		i, ok2 := pos[c.Node]
		if !ok || !ok2 || i >= a || path[i].Decision == nil {
			continue
		}
		d := *path[i].Decision
		if d.By != ByUser {
			d.By, d.ProposedBy = ByUser, ByAgent
		}
		d.Accepted = c.Evidence
		path[i].Decision = &d
	}
	return path
}

// dropMeta removes the confirmations and copy records of deleted nodes: a
// confirmation holds the person's sentence, so it goes with its anchor or
// its decision. Call with the lock held.
func dropMeta(f *branchFile, deleted map[string]bool) bool {
	changed := false
	var confs []Confirmation
	for _, c := range f.Confirmations {
		if deleted[c.Node] || deleted[c.Anchor] {
			changed = true
			continue
		}
		confs = append(confs, c)
	}
	var copies []Provenance
	for _, c := range f.Copies {
		if deleted[c.Node] {
			changed = true
			continue
		}
		copies = append(copies, c)
	}
	f.Confirmations, f.Copies = confs, copies
	return changed
}

// Copies lists where the copies in a graph came from.
func (s *Space) Copies(gid string) ([]Provenance, error) {
	f, err := s.loadBranchFile(gid)
	return f.Copies, err
}
