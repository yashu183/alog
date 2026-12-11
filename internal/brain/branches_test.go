package brain

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// demo builds the Demo graph: A → B → C, back to B, then B → D. D is the head.
func demo(t *testing.T) (*Space, Graph, map[string]Node) {
	t.Helper()
	s := newSpace(t)
	g, err := s.NewGraph("demo", "")
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]Node{}
	m["A"] = add(t, s, g.ID, "", "A")
	m["B"] = add(t, s, g.ID, m["A"].ID, "B")
	m["C"] = add(t, s, g.ID, m["B"].ID, "C")
	if _, err := s.Activate(g.ID, m["B"].ID); err != nil {
		t.Fatal(err)
	}
	m["D"] = add(t, s, g.ID, m["B"].ID, "D")
	return s, g, m
}

func branches(t *testing.T, s *Space, gid string) BranchInfo {
	t.Helper()
	info, err := s.Branches(gid)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func byTip(info BranchInfo, tip string) *Branch {
	for i := range info.Branches {
		if info.Branches[i].Tip == tip {
			return &info.Branches[i]
		}
	}
	return nil
}

// consistent checks the invariants every finished change leaves: nothing to
// review, graph.json's branch_seq and head match the records, and the
// selected branch ends at the head.
func consistent(t *testing.T, s *Space, gid string) BranchInfo {
	t.Helper()
	info := branches(t, s, gid)
	if info.Review != nil {
		t.Fatalf("needs review: %v", info.Review.Problems)
	}
	g, _ := s.loadGraph(gid)
	f, _ := s.loadBranchFile(gid)
	if f.recorded() {
		if g.BranchSeq != f.Seq || g.Head != f.Head || f.selected() == nil || f.selected().Tip != g.Head {
			t.Fatalf("inconsistent: graph seq %d head %s, branches seq %d head %s", g.BranchSeq, g.Head, f.Seq, f.Head)
		}
	}
	return info
}

// rawGraph reads graph.json as a map, to see exactly what's on disk.
func rawGraph(t *testing.T, s *Space, gid string) map[string]any {
	t.Helper()
	var m map[string]any
	data, err := os.ReadFile(filepath.Join(s.graphDir(gid), "graph.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// ---------------------------------------------------------------------------
// Existing graphs

// A graph without records has its branches worked out when read: the head's
// line selected, the other abandoned with no reason. Nothing is written.
func TestExistingGraphsGetWorkedOutBranches(t *testing.T) {
	s, g, m := demo(t)
	info := consistent(t, s, g.ID)
	if info.Recorded || len(info.Branches) != 2 {
		t.Fatalf("branches: %+v", info)
	}
	main, c := info.Branches[0], byTip(info, m["C"].ID)
	if main.Status != Selected || main.Tip != m["D"].ID || main.Name != "main" || main.Fork != "" {
		t.Fatalf("main: %+v", main)
	}
	if c == nil || c.Status != Abandoned || c.Reason != "" || c.Fork != m["B"].ID || c.Name != "C" || !c.Implicit {
		t.Fatalf("C's line: %+v", c)
	}
	if exists(s.branchesPath(g.ID)) || exists(s.formatPath()) {
		t.Fatal("reading wrote branch records")
	}
	if _, ok := rawGraph(t, s, g.ID)["branch_seq"]; ok {
		t.Fatal("reading wrote branch_seq")
	}
	// The ids are stable as a line grows.
	again := branches(t, s, g.ID)
	if again.Branches[1].ID != c.ID {
		t.Fatal("worked-out ids changed between reads")
	}

	lin := newSpace(t)
	lg, _ := lin.NewGraph("linear", "")
	a := add(t, lin, lg.ID, "", "a")
	add(t, lin, lg.ID, a.ID, "b")
	if info := consistent(t, lin, lg.ID); len(info.Branches) != 1 || info.Branches[0].Status != Selected {
		t.Fatalf("a linear graph is one selected branch: %+v", info.Branches)
	}
}

// The Claude Desktop workflow on a graph without records works as it did:
// keys, checkpoints, decisions, branch_from, and no branch files appear.
func TestSingleBranchWorkflowIsUnchanged(t *testing.T) {
	home := t.TempDir()
	s, _ := NewSpace(home, "ideas")
	g, _ := s.NewGraph("pricing", "")
	k1, _ := s.IssueKey(g.ID, "", "claude-desktop")
	addAs(t, s, g.ID, k1, "A")
	b := addAs(t, s, g.ID, k1, "B")
	if _, _, err := s.DecideAs(g.ID, k1, Node{Title: "Pricing", Decision: &Choice{Choice: "$15/month", By: ByUser}}, ""); err != nil {
		t.Fatal(err)
	}
	k2, _, err := s.BranchFrom(g.ID, k1, b.ID, "claude-desktop")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddAs(g.ID, k1, Node{Title: "old"}); !errors.Is(err, ErrBehind) || errors.Is(err, ErrBranchClosed) {
		t.Fatalf("old chat: %v", err)
	}
	addAs(t, s, g.ID, k2, "D")
	if _, err := s.ContextFor(g.ID, k2); err != nil {
		t.Fatal(err)
	}
	if exists(s.branchesPath(g.ID)) {
		t.Fatal("a graph without branch operations got branches.json")
	}
	if _, ok := rawGraph(t, s, g.ID)["branch_seq"]; ok {
		t.Fatal("graph.json got branch_seq")
	}
}

// The same workflow on a graph with records: the selected branch's tip moves
// with every write, and branch_from goes through branches.
func TestChatsWriteToTheSelectedBranch(t *testing.T) {
	home := t.TempDir()
	s, _ := NewSpace(home, "ideas")
	g, _ := s.NewGraph("pricing", "")
	k1, _ := s.IssueKey(g.ID, "", "claude-desktop")
	addAs(t, s, g.ID, k1, "A")
	b := addAs(t, s, g.ID, k1, "B")
	c := addAs(t, s, g.ID, k1, "C")
	if _, err := s.NewBranch(g.ID, b.ID, "alt"); err != nil {
		t.Fatal(err)
	}
	d := addAs(t, s, g.ID, k1, "D")
	info := consistent(t, s, g.ID)
	if info.Branches[0].Tip != d.ID {
		t.Fatalf("selected tip: %+v", info.Branches[0])
	}
	k2, _, err := s.BranchFrom(g.ID, k1, c.ID, "claude-desktop")
	if err != nil {
		t.Fatal(err)
	}
	e := addAs(t, s, g.ID, k2, "E")
	info = consistent(t, s, g.ID)
	if sel := info.Branches[0]; sel.Tip != e.ID || sel.Name != "from C" {
		t.Fatalf("branch_from should select a new branch at C: %+v", sel)
	}
	if old := byTip(info, d.ID); old == nil || old.Status != Live {
		t.Fatalf("the line left behind stays live, never abandoned by itself: %+v", old)
	}
}

// ---------------------------------------------------------------------------
// Lifecycle

func TestBranchLifecycle(t *testing.T) {
	s, g, m := demo(t)
	kD, _ := s.IssueKey(g.ID, m["D"].ID, "test")
	kC, _ := s.IssueKey(g.ID, m["C"].ID, "test")
	cID := byTip(branches(t, s, g.ID), m["C"].ID).ID

	// Select C, with a reason: its tip is the head, D's line becomes live.
	sel, err := s.SelectBranch(g.ID, "C", "agencies pay more")
	if err != nil {
		t.Fatal(err)
	}
	if sel.ID != cID || sel.Status != Selected || sel.Reason != "agencies pay more" || head(t, s, g.ID) != m["C"].ID {
		t.Fatalf("select C: %+v head %s", sel, head(t, s, g.ID))
	}
	info := consistent(t, s, g.ID)
	main := byTip(info, m["D"].ID)
	if main.Status != Live || main.Reason != "" {
		t.Fatalf("the previously selected branch becomes live, with no reason: %+v", main)
	}
	if !exists(s.formatPath()) {
		t.Fatal("recording branches marks the space's format")
	}
	// Selecting without a reason records none.
	if b, _ := s.SelectBranch(g.ID, "main", ""); b.Reason != "" {
		t.Fatalf("a reason was invented: %+v", b)
	}
	if h := b(t, s, g.ID, m["D"].ID).History; h[len(h)-1].Reason != "" || h[len(h)-1].Via != "select" {
		t.Fatalf("history: %+v", h)
	}

	// The selected branch can't be parked or abandoned.
	if _, err := s.ParkBranch(g.ID, "main", ""); err == nil {
		t.Fatal("parked the selected branch")
	}
	// Park C: its chat is refused with a clear error, and the key is kept.
	if _, err := s.ParkBranch(g.ID, "C", "later"); err != nil {
		t.Fatal(err)
	}
	_, err = s.AddAs(g.ID, kC, Node{Title: "x"})
	var closed *ClosedError
	if !errors.As(err, &closed) || closed.Status != Parked || !errors.Is(err, ErrBehind) {
		t.Fatalf("a parked branch's chat: %v", err)
	}
	if !strings.Contains(err.Error(), "parked") {
		t.Fatalf("message: %v", err)
	}
	chats, _ := s.loadChats(g.ID)
	if _, ok := chats[kC]; !ok {
		t.Fatal("parking deleted the chat's key")
	}
	// Abandon it, then resume: live again, nothing rewritten.
	before, _ := s.Nodes(g.ID)
	if b, err := s.AbandonBranch(g.ID, "C", "too niche"); err != nil || b.Status != Abandoned || b.Reason != "too niche" {
		t.Fatalf("abandon: %+v %v", b, err)
	}
	if _, err := s.AddAs(g.ID, kC, Node{Title: "x"}); !errors.As(err, &closed) || closed.Status != Abandoned {
		t.Fatalf("an abandoned branch's chat: %v", err)
	}
	if b, err := s.ResumeBranch(g.ID, "C"); err != nil || b.Status != Live {
		t.Fatalf("resume: %+v %v", b, err)
	}
	after, _ := s.Nodes(g.ID)
	if len(after) != len(before) {
		t.Fatal("lifecycle changes touched nodes")
	}
	// Resumed but not selected: C's chat dates from before the records, so
	// it is unbound and keeps the old rule (it writes only at the selected
	// branch's tip). Chats bound to a branch are tested in parallel_test.go.
	if _, err := s.AddAs(g.ID, kC, Node{Title: "x"}); !errors.Is(err, ErrBehind) || errors.As(err, &closed) {
		t.Fatalf("an unbound chat on a live, unselected branch: %v", err)
	}
	// Selected again, its chat at the tip writes again.
	if _, err := s.SelectBranch(g.ID, cID, ""); err != nil {
		t.Fatal(err)
	}
	c2 := addAs(t, s, g.ID, kC, "C2")
	// Selection is about the head, not about who writes: D's chat (bound to
	// main when the records were made) keeps writing to main, now live, and
	// the head stays on C's branch.
	d2, err := s.AddAs(g.ID, kD, Node{Title: "D2"})
	if err != nil {
		t.Fatalf("D's chat on its live branch: %v", err)
	}
	if head(t, s, g.ID) != c2.ID || b(t, s, g.ID, d2.ID).Status != Live {
		t.Fatalf("a live branch's write moved the head: head %s", head(t, s, g.ID))
	}
	// Writes never resume a branch by themselves.
	if _, err := s.ParkBranch(g.ID, "main", ""); err != nil {
		t.Fatal(err)
	}
	var closedD *ClosedError
	if _, err := s.AddAs(g.ID, kD, Node{Title: "x"}); !errors.As(err, &closedD) {
		t.Fatalf("a bound chat on a parked branch: %v", err)
	}
	if st := b(t, s, g.ID, d2.ID).Status; st != Parked {
		t.Fatalf("a write changed a parked branch to %s", st)
	}
	// Selection never changes another branch's status except selected → live.
	if _, err := s.SelectBranch(g.ID, "main", ""); err != nil {
		t.Fatal(err)
	}
	if st := byTip(branches(t, s, g.ID), head(t, s, g.ID)).Status; st != Selected {
		t.Fatal(st)
	}
	consistent(t, s, g.ID)
}

// b finds a branch by tip.
func b(t *testing.T, s *Space, gid, tip string) Branch {
	t.Helper()
	x := byTip(branches(t, s, gid), tip)
	if x == nil {
		t.Fatalf("no branch ends at %s", tip)
	}
	return *x
}

// Make active and continue from go through branches once a graph has
// records, and the old line is never abandoned by itself.
func TestActivateGoesThroughBranches(t *testing.T) {
	s, g, m := demo(t)
	if _, err := s.ResumeBranch(g.ID, "C"); err != nil { // records the branches
		t.Fatal(err)
	}
	if _, err := s.Activate(g.ID, m["C"].ID); err != nil {
		t.Fatal(err)
	}
	info := consistent(t, s, g.ID)
	if byTip(info, m["C"].ID).Status != Selected || byTip(info, m["D"].ID).Status != Live || len(info.Branches) != 2 {
		t.Fatalf("make active C: %+v", info.Branches)
	}
	// From the middle of a line: a new branch there.
	if _, err := s.Activate(g.ID, m["A"].ID); err != nil {
		t.Fatal(err)
	}
	info = consistent(t, s, g.ID)
	if x := byTip(info, m["A"].ID); x == nil || x.Status != Selected || x.Fork != m["A"].ID {
		t.Fatalf("continue from A: %+v", info.Branches)
	}
	if byTip(info, m["C"].ID).Status != Live {
		t.Fatal("C's line should be live")
	}
}

func TestForgetWithBranches(t *testing.T) {
	s, g, m := demo(t)
	if _, err := s.ResumeBranch(g.ID, "C"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Forget(g.ID, m["C"].ID); err != nil {
		t.Fatal(err)
	}
	info := consistent(t, s, g.ID)
	if len(info.Branches) != 1 {
		t.Fatalf("C's branch should go with it: %+v", info.Branches)
	}
	// Forgetting the head's subtree moves the selected branch back with it.
	if _, err := s.Forget(g.ID, m["D"].ID); err != nil {
		t.Fatal(err)
	}
	info = consistent(t, s, g.ID)
	if info.Branches[0].Tip != m["B"].ID || head(t, s, g.ID) != m["B"].ID {
		t.Fatalf("after forgetting D: %+v", info.Branches)
	}
}

// ---------------------------------------------------------------------------
// Confirmations never leak

func TestConfirmationsDontLeakBetweenBranches(t *testing.T) {
	for _, recorded := range []bool{false, true} {
		t.Run(fmt.Sprintf("recorded=%v", recorded), func(t *testing.T) {
			s := newSpace(t)
			g, _ := s.NewGraph("g", "")
			a := add(t, s, g.ID, "", "A")
			prop, err := s.Add(g.ID, Node{Parent: a.ID, Kind: Decision, Title: "Hosting", Decision: &Choice{Choice: "Vercel", By: ByAgent, Evidence: "Host it on Vercel."}})
			if err != nil {
				t.Fatal(err)
			}
			if recorded {
				if _, err := s.NewBranch(g.ID, a.ID, "early"); err != nil {
					t.Fatal(err)
				}
			}
			anchor := add(t, s, g.ID, prop.ID, "turn 2")
			if err := s.Confirm(g.ID, prop.ID, anchor.ID, "Deploy it on Vercel."); err != nil {
				t.Fatal(err)
			}
			count, _ := s.Nodes(g.ID)
			// On the confirming path: accepted.
			path, _ := s.Path(g.ID, anchor.ID)
			if d := path[1].Decision; d.By != ByUser || d.ProposedBy != ByAgent || d.Accepted != "Deploy it on Vercel." || d.Evidence != "Host it on Vercel." {
				t.Fatalf("on its path: %+v", d)
			}
			// The node file is untouched.
			raw, _ := s.loadNode(g.ID, prop.ID)
			if raw.Decision.By != ByAgent || raw.Decision.Accepted != "" {
				t.Fatalf("the node file was edited: %+v", raw.Decision)
			}
			// A branch forked later, from the proposal itself (before the anchor).
			if _, err := s.Activate(g.ID, prop.ID); err != nil {
				t.Fatal(err)
			}
			other := add(t, s, g.ID, prop.ID, "other line")
			path, _ = s.Path(g.ID, other.ID)
			if d := path[1].Decision; d.By != ByAgent || d.Accepted != "" {
				t.Fatalf("the confirmation leaked into a later fork: %+v", d)
			}
			if cur := CurrentDecisions(path); len(cur) != 1 || cur[0].Decision.By != ByAgent {
				t.Fatalf("current decisions on the other line: %+v", cur)
			}
			pack, _ := s.Context(g.ID, "")
			if strings.Contains(pack.Markdown, "Deploy it on Vercel") {
				t.Fatal("the other line's context holds the confirmation")
			}
			// No node is added for a confirmation, so nothing new can be current.
			after, _ := s.Nodes(g.ID)
			if len(after) != len(count)+1 { // +1: "other line"
				t.Fatalf("nodes: %d → %d", len(count), len(after))
			}
			// The confirming path still has it.
			path, _ = s.Path(g.ID, anchor.ID)
			if path[1].Decision.By != ByUser {
				t.Fatal("lost on its own path")
			}
			// A confirmation must come after its decision on the same path.
			if err := s.Confirm(g.ID, prop.ID, a.ID, "x"); err == nil {
				t.Fatal("confirmed from before the decision")
			}
			// Forgetting the anchor forgets the person's sentence.
			if _, err := s.Activate(g.ID, other.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Forget(g.ID, anchor.ID); err != nil {
				t.Fatal(err)
			}
			if grepDir(t, s.Dir, "Deploy it on Vercel") {
				t.Fatal("the confirmation's sentence outlived its anchor")
			}
		})
	}
}

// ---------------------------------------------------------------------------
// revises and provenance

func TestRevisesCantCrossBranches(t *testing.T) {
	s, g, m := demo(t)
	if _, err := s.ResumeBranch(g.ID, "C"); err != nil {
		t.Fatal(err)
	}
	// A decision on C's line, then try to revise it from D's line.
	if _, err := s.SelectBranch(g.ID, "C", ""); err != nil {
		t.Fatal(err)
	}
	onC, err := s.Add(g.ID, Node{Parent: m["C"].ID, Kind: Decision, Title: "Audience", Decision: &Choice{Choice: "agencies"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectBranch(g.ID, "main", ""); err != nil {
		t.Fatal(err)
	}
	unlock, _ := s.lock()
	gr, f, err := s.writable(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.addLocked(g.ID, gr, f, Node{Parent: gr.Head, Kind: Decision, Title: "Audience", Decision: &Choice{Choice: "freelancers"}, Revises: onC.ID}, nil)
	unlock()
	if !errors.Is(err, ErrRevisesOff) {
		t.Fatalf("a revises across branches: %v", err)
	}
	// Through a chat, too.
	k, _ := s.IssueKey(g.ID, m["D"].ID, "t")
	if _, _, err := s.DecideAs(g.ID, k, Node{Title: "Audience", Decision: &Choice{Choice: "freelancers"}}, onC.ID); err == nil {
		t.Fatal("DecideAs revised a decision on another branch")
	}
	consistent(t, s, g.ID)
}

func TestCopiesKeepProvenance(t *testing.T) {
	s, g, m := demo(t)
	if _, err := s.ResumeBranch(g.ID, "C"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SelectBranch(g.ID, "C", ""); err != nil {
		t.Fatal(err)
	}
	old, _ := s.Add(g.ID, Node{Parent: m["C"].ID, Kind: Decision, Title: "Seats", Decision: &Choice{Choice: "5 seats"}})
	dec, _, err := s.DecideAs(g.ID, mustKey(t, s, g.ID, old.ID), Node{Title: "Seats", Decision: &Choice{Choice: "10 seats"}}, old.ID)
	if err != nil || dec.Revises != old.ID {
		t.Fatalf("revise on C: %+v %v", dec, err)
	}
	if _, err := s.SelectBranch(g.ID, "main", ""); err != nil {
		t.Fatal(err)
	}
	cp, err := s.Copy(g.ID, dec.ID, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cp.Revises != "" || cp.Parent != m["D"].ID || cp.CopiedFrom != "demo › C" {
		t.Fatalf("copy: %+v", cp)
	}
	list, _ := s.Copies(g.ID)
	if len(list) != 1 || list[0].Node != cp.ID || list[0].FromNode != dec.ID || list[0].FromBranch != "C" {
		t.Fatalf("provenance: %+v", list)
	}
	// It's a reference only: D's line has its own current decision.
	path, _ := s.ActivePath(g.ID)
	if cur := CurrentDecisions(path); len(cur) != 1 || cur[0].ID != cp.ID {
		t.Fatalf("current on D's line: %+v", cur)
	}
	// Forgetting the source keeps the provenance; forgetting the copy drops it.
	if _, err := s.Forget(g.ID, dec.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.Copies(g.ID); len(list) != 1 {
		t.Fatal("provenance lost with its source")
	}
	if _, err := s.Forget(g.ID, cp.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.Copies(g.ID); len(list) != 0 {
		t.Fatal("provenance outlived its copy")
	}
}

func mustKey(t *testing.T, s *Space, gid, tip string) string {
	t.Helper()
	k, err := s.IssueKey(gid, tip, "t")
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// ---------------------------------------------------------------------------
// Interrupted changes

var errCrash = errors.New("crash")

func crashAfter(t *testing.T, step string) {
	t.Helper()
	crashAt = func(s string) error {
		if s == step {
			return errCrash
		}
		return nil
	}
	t.Cleanup(func() { crashAt = nil })
}

// A chat's write stopped after each step is finished or harmless: the next
// read finds a consistent graph, the head is where the branches say, and
// the chat can go on writing.
func TestInterruptedWritesRecover(t *testing.T) {
	for _, step := range []string{"node", "branches", "graph", "chats"} {
		t.Run(step, func(t *testing.T) {
			s, g, m := demo(t)
			if _, err := s.ResumeBranch(g.ID, "C"); err != nil {
				t.Fatal(err)
			}
			k := mustKey(t, s, g.ID, m["D"].ID)
			crashAfter(t, step)
			_, err := s.AddAs(g.ID, k, Node{Title: "E"})
			if !errors.Is(err, errCrash) {
				t.Fatalf("expected the crash, got %v", err)
			}
			crashAt = nil
			fresh, _ := OpenSpace(s.Dir)
			info := consistent(t, fresh, g.ID)
			h := head(t, fresh, g.ID)
			switch step {
			case "node":
				// Only the node file: the head didn't move, and the node is
				// a line of its own off the selected one.
				if h != m["D"].ID || len(info.Recovered) != 0 {
					t.Fatalf("head %s, recovered %v", h, info.Recovered)
				}
			case "branches":
				if h == m["D"].ID || len(info.Recovered) != 1 {
					t.Fatalf("the change should be finished: head %s, recovered %v", h, info.Recovered)
				}
			default:
				if h == m["D"].ID {
					t.Fatalf("head %s", h)
				}
			}
			if step != "node" {
				if e, err := fresh.loadNode(g.ID, h); err != nil || e.Title != "E" || e.Parent != m["D"].ID {
					t.Fatalf("the head should be E: %+v %v", e, err)
				}
			}
			// The chat goes on: its own unfinished move is finished.
			next, err := fresh.AddAs(g.ID, k, Node{Title: "F"})
			if err != nil {
				t.Fatalf("the chat can't go on: %v", err)
			}
			if next.Parent != h {
				t.Fatalf("F under %s, head was %s", next.Parent, h)
			}
			consistent(t, fresh, g.ID)
			// Another chat at D never gets the move meant for this one.
			if step != "node" {
				other := mustKey(t, fresh, g.ID, m["D"].ID)
				if _, err := fresh.AddAs(g.ID, other, Node{Title: "x"}); !errors.Is(err, ErrBehind) {
					t.Fatalf("another chat took this chat's move: %v", err)
				}
			}
		})
	}
}

// Selection, the first recording of branches and forget, each stopped after
// every step, are finished or left as they were, never half-done.
func TestInterruptedBranchChangesRecover(t *testing.T) {
	ops := map[string]func(s *Space, g Graph, m map[string]Node) error{
		"first record": func(s *Space, g Graph, m map[string]Node) error {
			_, err := s.ParkBranch(g.ID, "C", "")
			return err
		},
		"select": func(s *Space, g Graph, m map[string]Node) error {
			_, err := s.SelectBranch(g.ID, "C", "why")
			return err
		},
		"forget head": func(s *Space, g Graph, m map[string]Node) error {
			_, err := s.Forget(g.ID, m["D"].ID)
			return err
		},
		"activate": func(s *Space, g Graph, m map[string]Node) error {
			_, err := s.Activate(g.ID, m["A"].ID)
			return err
		},
	}
	for name, op := range ops {
		for _, step := range []string{"branches", "graph"} {
			t.Run(name+"/"+step, func(t *testing.T) {
				s, g, m := demo(t)
				if name != "first record" {
					if _, err := s.ResumeBranch(g.ID, "C"); err != nil {
						t.Fatal(err)
					}
				}
				crashAfter(t, step)
				if err := op(s, g, m); !errors.Is(err, errCrash) {
					t.Fatalf("expected the crash, got %v", err)
				}
				crashAt = nil
				fresh, _ := OpenSpace(s.Dir)
				consistent(t, fresh, g.ID)
				f, _ := fresh.loadBranchFile(g.ID)
				if h := head(t, fresh, g.ID); h != f.Head {
					t.Fatalf("head %s, branches say %s", h, f.Head)
				}
				want := map[string]string{"first record": m["D"].ID, "select": m["C"].ID, "forget head": m["B"].ID, "activate": m["A"].ID}[name]
				if h := head(t, fresh, g.ID); h != want {
					t.Fatalf("head %s, want %s (the change should be finished)", h, want)
				}
			})
		}
	}
}

// ---------------------------------------------------------------------------
// Concurrency

// Two processes writing from two chats at the same tip: exactly one wins
// each round, the other is behind, and the graph stays consistent.
func TestConcurrentWritersAcrossProcesses(t *testing.T) {
	if os.Getenv("ALOG_BRANCH_WRITER") != "" {
		return
	}
	s, g, m := demo(t)
	if _, err := s.ResumeBranch(g.ID, "C"); err != nil {
		t.Fatal(err)
	}
	tip := m["D"].ID
	for round := 0; round < 4; round++ {
		keys := []string{mustKey(t, s, g.ID, tip), mustKey(t, s, g.ID, tip)}
		var wg sync.WaitGroup
		out := make([]string, 2)
		for i, k := range keys {
			wg.Add(1)
			go func(i int, k string) {
				defer wg.Done()
				cmd := exec.Command(os.Args[0], "-test.run=^TestHelperBranchWriter$")
				cmd.Env = append(os.Environ(), "ALOG_BRANCH_WRITER=1", "ALOG_DIR="+s.Dir, "ALOG_GRAPH="+g.ID, "ALOG_KEY="+k)
				b, _ := cmd.CombinedOutput()
				out[i] = string(b)
			}(i, k)
		}
		wg.Wait()
		wins := 0
		for _, o := range out {
			switch {
			case strings.Contains(o, "WROTE"):
				wins++
			case strings.Contains(o, "BEHIND"):
			default:
				t.Fatalf("writer: %s", o)
			}
		}
		if wins != 1 {
			t.Fatalf("round %d: %d writers won: %v", round, wins, out)
		}
		tip = head(t, s, g.ID)
		consistent(t, s, g.ID)
	}
}

func TestHelperBranchWriter(t *testing.T) {
	if os.Getenv("ALOG_BRANCH_WRITER") == "" {
		t.Skip("helper process")
	}
	s, err := OpenSpace(os.Getenv("ALOG_DIR"))
	if err != nil {
		fmt.Println("ERR", err)
		return
	}
	_, err = s.AddAs(os.Getenv("ALOG_GRAPH"), os.Getenv("ALOG_KEY"), Node{Title: "write"})
	switch {
	case err == nil:
		fmt.Println("WROTE")
	case errors.Is(err, ErrBehind):
		fmt.Println("BEHIND")
	default:
		fmt.Println("ERR", err)
	}
}

// Writers, selections and lifecycle changes racing in one process, each with
// its own handle on the space: every change is whole, and the records and
// graph.json agree at the end.
func TestConcurrentBranchChanges(t *testing.T) {
	s, g, m := demo(t)
	if _, err := s.ResumeBranch(g.ID, "C"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			x, _ := OpenSpace(s.Dir)
			for j := 0; j < 5; j++ {
				switch (i + j) % 4 {
				case 0:
					if gr, err := x.loadGraph(g.ID); err == nil {
						_, _ = x.Add(g.ID, Node{Parent: gr.Head, Title: "w"})
					}
				case 1:
					_, _ = x.SelectBranch(g.ID, "C", "")
				case 2:
					_, _ = x.SelectBranch(g.ID, "main", "")
				case 3:
					_, _ = x.ParkBranch(g.ID, "C", "")
					_, _ = x.ResumeBranch(g.ID, "C")
				}
			}
		}(i)
	}
	wg.Wait()
	info := consistent(t, s, g.ID)
	n := 0
	for _, x := range info.Branches {
		if x.Status == Selected {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d selected branches", n)
	}
	_ = m
}

// ---------------------------------------------------------------------------
// Older binaries

// oldGraph is graph.json as an older alog reads and writes it.
type oldGraph struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Head    string    `json:"head,omitempty"`
	Branch  string    `json:"branch,omitempty"`
	Created time.Time `json:"created"`
}

func oldRewrite(t *testing.T, s *Space, gid string, change func(*oldGraph)) {
	t.Helper()
	p := filepath.Join(s.graphDir(gid), "graph.json")
	var g oldGraph
	if err := readJSON(p, &g); err != nil {
		t.Fatal(err)
	}
	change(&g)
	if err := writeJSON(p, g); err != nil {
		t.Fatal(err)
	}
}

// oldAdd adds a node at the head the way an older alog does: the node file,
// then graph.json without branch_seq.
func oldAdd(t *testing.T, s *Space, gid, title string) Node {
	t.Helper()
	var n Node
	oldRewrite(t, s, gid, func(g *oldGraph) {
		n = Node{ID: newID("n", func(string) bool { return false }), Parent: g.Head, Kind: Idea, Title: title, Created: now()}
		if err := writeJSON(s.nodePath(gid, n.ID), n); err != nil {
			t.Fatal(err)
		}
		g.Head = n.ID
	})
	return n
}

func recordedDemo(t *testing.T) (*Space, Graph, map[string]Node) {
	t.Helper()
	s, g, m := demo(t)
	if _, err := s.ResumeBranch(g.ID, "C"); err != nil {
		t.Fatal(err)
	}
	return s, g, m
}

// An older alog renaming the graph drops branch_seq but leaves the head:
// that's unambiguous, so branch_seq is written back.
func TestOlderBinaryRenameIsRestored(t *testing.T) {
	s, g, _ := recordedDemo(t)
	oldRewrite(t, s, g.ID, func(g *oldGraph) { g.Name = "renamed" })
	info := consistent(t, s, g.ID)
	if len(info.Recovered) != 1 || !strings.Contains(info.Recovered[0], "without branch_seq") {
		t.Fatalf("recovered: %v", info.Recovered)
	}
	if gr, _ := s.loadGraph(g.ID); gr.Name != "renamed" {
		t.Fatal("the rename was lost")
	}
}

// An older alog adding at the head needs review: writes and selection are
// refused, nothing is guessed, and either resolution keeps both lines.
func TestOlderBinaryHeadMoveNeedsReview(t *testing.T) {
	for _, how := range []string{KeepBranches, AdoptHead} {
		t.Run(how, func(t *testing.T) {
			s, g, m := recordedDemo(t)
			k := mustKey(t, s, g.ID, m["D"].ID)
			x := oldAdd(t, s, g.ID, "written by old alog")
			kOld := mustKey(t, s, g.ID, x.ID)

			info := branches(t, s, g.ID)
			r := info.Review
			if r == nil || !r.HeadMismatch || r.BranchesHead != m["D"].ID || r.GraphHead != x.ID || len(r.Between) != 1 || r.Between[0] != x.ID {
				t.Fatalf("review: %+v", r)
			}
			// Nothing was reconciled by itself.
			if gr, _ := s.loadGraph(g.ID); gr.Head != x.ID || gr.BranchSeq != 0 {
				t.Fatalf("graph.json changed by reading: %+v", gr)
			}
			for name, err := range map[string]error{
				"add old chat": func() error { _, err := s.AddAs(g.ID, kOld, Node{Title: "y"}); return err }(),
				"add new chat": func() error { _, err := s.AddAs(g.ID, k, Node{Title: "y"}); return err }(),
				"select":       func() error { _, err := s.SelectBranch(g.ID, "C", ""); return err }(),
				"park":         func() error { _, err := s.ParkBranch(g.ID, "C", ""); return err }(),
				"activate":     func() error { _, err := s.Activate(g.ID, m["C"].ID); return err }(),
				"add (cli)":    func() error { _, err := s.Add(g.ID, Node{Parent: x.ID, Title: "y"}); return err }(),
			} {
				if !errors.Is(err, ErrNeedsReview) {
					t.Fatalf("%s during review: %v", name, err)
				}
			}
			// A code turn is still kept, off the head.
			code, err := s.AddCode(g.ID, CodeAt{Node: x.ID}, Node{Title: "turn", Snapshot: "abc123"})
			if err != nil || code.Moved || code.Branch != "" || head(t, s, g.ID) != x.ID {
				t.Fatalf("code turn during review: %+v %v", code, err)
			}
			if _, err := s.RepointBranch(g.ID, "C", m["C"].ID); err == nil {
				t.Fatal("repointed before the head was resolved")
			}
			before, _ := s.Nodes(g.ID)

			if err := s.ResolveHead(g.ID, how); err != nil {
				t.Fatal(err)
			}
			info = consistent(t, s, g.ID)
			after, _ := s.Nodes(g.ID)
			if len(after) != len(before) {
				t.Fatal("resolving deleted nodes")
			}
			switch how {
			case KeepBranches:
				if head(t, s, g.ID) != m["D"].ID {
					t.Fatal("the head should be back at D")
				}
				if x := byTip(info, x.ID); x == nil || x.Status != Parked || x.Reason != "" {
					t.Fatalf("the old binary's line should be kept, parked, with no reason: %+v", info.Branches)
				}
				addAs(t, s, g.ID, k, "after review")
			case AdoptHead:
				if head(t, s, g.ID) != x.ID {
					t.Fatal("the head should be the adopted one")
				}
				if sel := info.Branches[0]; sel.Tip != x.ID || sel.Name != "main" {
					t.Fatalf("main should be extended to the old binary's node: %+v", sel)
				}
				addAs(t, s, g.ID, kOld, "after review")
			}
		})
	}
}

// An older alog forgetting nodes leaves branch records pointing at nothing:
// that needs review, and is resolved branch by branch.
func TestOlderBinaryForgetNeedsReview(t *testing.T) {
	s, g, m := recordedDemo(t)
	// Forget C the old way: delete the file, leave the records.
	if err := os.Remove(s.nodePath(g.ID, m["C"].ID)); err != nil {
		t.Fatal(err)
	}
	info := branches(t, s, g.ID)
	if info.Review == nil || info.Review.HeadMismatch || len(info.Review.Missing) != 1 {
		t.Fatalf("review: %+v", info.Review)
	}
	if _, err := s.Add(g.ID, Node{Parent: m["D"].ID, Title: "y"}); !errors.Is(err, ErrNeedsReview) {
		t.Fatalf("write during review: %v", err)
	}
	if _, err := s.DropBranch(g.ID, "main"); err == nil {
		t.Fatal("dropped a branch that isn't missing")
	}
	if _, err := s.DropBranch(g.ID, "C"); err != nil {
		t.Fatal(err)
	}
	consistent(t, s, g.ID)

	// Forgetting the head's subtree the old way: head moved, tip gone.
	s, g, m = recordedDemo(t)
	_ = os.Remove(s.nodePath(g.ID, m["D"].ID))
	oldRewrite(t, s, g.ID, func(g *oldGraph) { g.Head = m["B"].ID })
	if err := s.ResolveHead(g.ID, KeepBranches); err == nil {
		t.Fatal("put the head back on a forgotten node")
	}
	if err := s.ResolveHead(g.ID, AdoptHead); err != nil {
		t.Fatal(err)
	}
	info = branches(t, s, g.ID)
	if info.Review == nil || len(info.Review.Missing) != 1 {
		t.Fatalf("the old main still needs resolving: %+v", info.Review)
	}
	if _, err := s.RepointBranch(g.ID, info.Review.Missing[0], m["A"].ID); err != nil {
		t.Fatal(err)
	}
	info = consistent(t, s, g.ID)
	if head(t, s, g.ID) != m["B"].ID {
		t.Fatal("repointing a live branch moved the head")
	}
}

// What an older alog rewrites loses nothing: confirmations, branch records
// and provenance aren't in the files it rewrites.
func TestOlderBinaryRewritesLoseNothing(t *testing.T) {
	s := newSpace(t)
	g, _ := s.NewGraph("g", "")
	a := add(t, s, g.ID, "", "A")
	p, _ := s.Add(g.ID, Node{Parent: a.ID, Kind: Decision, Title: "Hosting", Decision: &Choice{Choice: "Vercel", By: ByAgent}})
	anchor := add(t, s, g.ID, p.ID, "turn")
	if err := s.Confirm(g.ID, p.ID, anchor.ID, "Yes, Vercel."); err != nil {
		t.Fatal(err)
	}
	if _, err := s.NewBranch(g.ID, a.ID, "alt"); err != nil {
		t.Fatal(err)
	}
	// An older alog edits the decision node and rewrites chats.json.
	var raw map[string]any
	_ = readJSON(s.nodePath(g.ID, p.ID), &raw)
	raw["title"] = "Hosting platform"
	_ = writeJSON(s.nodePath(g.ID, p.ID), raw)
	_ = writeJSON(s.chatsPath(g.ID), map[string]Chat{})
	path, _ := s.Path(g.ID, anchor.ID)
	if path[1].Decision.Accepted != "Yes, Vercel." || path[1].Title != "Hosting platform" {
		t.Fatalf("after an old rewrite: %+v", path[1])
	}
	info := consistent(t, s, g.ID)
	if len(info.Branches) != 2 {
		t.Fatal("branch records lost")
	}
	// What older binaries show under-claims: the file still says the agent.
	n, _ := s.loadNode(g.ID, p.ID)
	if n.Decision.By != ByAgent {
		t.Fatal("the node file claims the person")
	}
}

func TestNewerFormatIsRefused(t *testing.T) {
	s, g, _ := recordedDemo(t)
	data, _ := os.ReadFile(s.formatPath())
	if strings.TrimSpace(string(data)) != "2" {
		t.Fatalf("format marker %q", data)
	}
	_ = g
	if err := os.WriteFile(s.formatPath(), []byte("4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenSpace(s.Dir); !errors.Is(err, ErrNewerFormat) {
		t.Fatalf("open: %v", err)
	}
}
