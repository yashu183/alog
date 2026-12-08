package brain

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
)

// Phase 2: chats bound to branches, writing in parallel. See DESIGN.md,
// "Branches".

// explore starts a branch at nid and returns its id and chat key.
func explore(t *testing.T, s *Space, gid, nid, name string) (string, string) {
	t.Helper()
	x, err := s.Explore(gid, nid, name, "test")
	if err != nil {
		t.Fatalf("explore %s: %v", nid, err)
	}
	if x.Branch.Status != Live || x.Key == "" {
		t.Fatalf("explore: %+v", x)
	}
	return x.Branch.ID, x.Key
}

// tipOf is a recorded branch's tip, by id.
func tipOf(t *testing.T, s *Space, gid, id string) string {
	t.Helper()
	for _, b := range branches(t, s, gid).Branches {
		if b.ID == id {
			return b.Tip
		}
	}
	t.Fatalf("no branch %s", id)
	return ""
}

// tips is every recorded branch's tip, by id, to show nothing else moved.
func tips(t *testing.T, s *Space, gid string) map[string]string {
	t.Helper()
	m := map[string]string{}
	for _, b := range branches(t, s, gid).Branches {
		if !b.Implicit {
			m[b.ID] = b.Tip
		}
	}
	return m
}

// unchangedBut checks every branch but the ones named kept its tip.
func unchangedBut(t *testing.T, before, after map[string]string, moved ...string) {
	t.Helper()
	for id, tip := range before {
		if contains(moved, id) {
			continue
		}
		if after[id] != tip {
			t.Fatalf("branch %s moved from %s to %s", id, tip, after[id])
		}
	}
}

func selectedID(t *testing.T, s *Space, gid string) string {
	t.Helper()
	info := branches(t, s, gid)
	for _, b := range info.Branches {
		if b.Status == Selected {
			return b.ID
		}
	}
	t.Fatal("nothing selected")
	return ""
}

func pathTitles(t *testing.T, p Pack) string {
	t.Helper()
	var out []string
	for _, n := range p.Path {
		out = append(out, n.Title)
	}
	return strings.Join(out, ",")
}

// ---------------------------------------------------------------------------
// Explore and parallel writes

// Explore from the head: the original branch stays selected, the head stays,
// and the two chats then write to their own branches only.
func TestTwoChatsWriteTwoLiveBranches(t *testing.T) {
	s, g, m := recordedDemo(t)
	main := selectedID(t, s, g.ID)
	k1 := mustKey(t, s, g.ID, m["D"].ID) // the head: bound to main
	x, kx := explore(t, s, g.ID, m["D"].ID, "agency pricing")
	if selectedID(t, s, g.ID) != main || head(t, s, g.ID) != m["D"].ID {
		t.Fatal("explore changed the selection or the head")
	}
	if tipOf(t, s, g.ID, x) != m["D"].ID {
		t.Fatal("the explored branch should start at D, sharing main's tip")
	}

	before := tips(t, s, g.ID)
	e := addAs(t, s, g.ID, kx, "E on x")
	after := tips(t, s, g.ID)
	if after[x] != e.ID || head(t, s, g.ID) != m["D"].ID {
		t.Fatalf("x's write: tip %s head %s", after[x], head(t, s, g.ID))
	}
	unchangedBut(t, before, after, x)
	consistent(t, s, g.ID)

	before = after
	f := addAs(t, s, g.ID, k1, "F on main")
	after = tips(t, s, g.ID)
	if after[main] != f.ID || head(t, s, g.ID) != f.ID || f.Parent != m["D"].ID {
		t.Fatalf("main's write: tip %s head %s parent %s", after[main], head(t, s, g.ID), f.Parent)
	}
	unchangedBut(t, before, after, main)
	consistent(t, s, g.ID)

	// Each reads only its own line.
	px, err := s.ContextFor(g.ID, kx)
	if err != nil {
		t.Fatal(err)
	}
	p1, err := s.ContextFor(g.ID, k1)
	if err != nil {
		t.Fatal(err)
	}
	if got := pathTitles(t, px); got != "A,B,D,E on x" {
		t.Fatalf("x's context: %s", got)
	}
	if got := pathTitles(t, p1); got != "A,B,D,F on main" {
		t.Fatalf("main's context: %s", got)
	}
	// A second write on each keeps going.
	addAs(t, s, g.ID, kx, "E2")
	addAs(t, s, g.ID, k1, "F2")
	consistent(t, s, g.ID)
}

// Explore works from any node: an existing branch's tip, the middle of a
// line, a line nothing is on now, and on a graph with no records yet (which
// it records first, leaving the head where it was).
func TestExploreFromAnyNode(t *testing.T) {
	s, g, m := demo(t) // no records yet
	k := mustKey(t, s, g.ID, m["D"].ID)
	if _, err := s.loadBranchFile(g.ID); err != nil {
		t.Fatal(err)
	}
	from := map[string]string{
		"the abandoned line's tip": m["C"].ID,
		"the middle of a line":     m["A"].ID,
		"the head":                 m["D"].ID,
	}
	for what, nid := range from {
		before := tips(t, s, g.ID)
		x, kx := explore(t, s, g.ID, nid, "")
		if head(t, s, g.ID) != m["D"].ID {
			t.Fatalf("explore from %s moved the head", what)
		}
		after := tips(t, s, g.ID)
		unchangedBut(t, before, after, x)
		n := addAs(t, s, g.ID, kx, "on "+what)
		if n.Parent != nid || tipOf(t, s, g.ID, x) != n.ID {
			t.Fatalf("from %s: wrote under %s", what, n.Parent)
		}
	}
	// The chat that was at the head keeps writing to main through all of it.
	d2 := addAs(t, s, g.ID, k, "D2")
	if head(t, s, g.ID) != d2.ID {
		t.Fatal("main's chat stopped being main's")
	}
	consistent(t, s, g.ID)
}

// Several branches ending at one node are told apart by their chats'
// bindings, never by the node: each write goes to its own branch.
func TestBranchesSharingATip(t *testing.T) {
	s, g, m := recordedDemo(t)
	main := selectedID(t, s, g.ID)
	kMain := mustKey(t, s, g.ID, m["D"].ID)
	x, kx := explore(t, s, g.ID, m["B"].ID, "x")
	y, ky := explore(t, s, g.ID, m["B"].ID, "y")
	z, kz := explore(t, s, g.ID, m["D"].ID, "z") // shares main's tip, the head

	before := tips(t, s, g.ID)
	nx := addAs(t, s, g.ID, kx, "X1")
	after := tips(t, s, g.ID)
	unchangedBut(t, before, after, x)
	if after[x] != nx.ID || after[y] != m["B"].ID {
		t.Fatal("x's write went elsewhere")
	}

	before = after
	ny := addAs(t, s, g.ID, ky, "Y1")
	after = tips(t, s, g.ID)
	unchangedBut(t, before, after, y)
	if ny.Parent != m["B"].ID || after[y] != ny.ID {
		t.Fatal("y's write went elsewhere")
	}

	before = after
	nz := addAs(t, s, g.ID, kz, "Z1")
	after = tips(t, s, g.ID)
	unchangedBut(t, before, after, z)
	if head(t, s, g.ID) != m["D"].ID || after[main] != m["D"].ID {
		t.Fatal("z's write moved main or the head")
	}

	before = after
	addAs(t, s, g.ID, kMain, "M1")
	after = tips(t, s, g.ID)
	unchangedBut(t, before, after, main)
	if after[z] != nz.ID {
		t.Fatal("main's write moved z")
	}
	consistent(t, s, g.ID)
}

// Where several unselected branches end at a node, nothing guesses: a new key
// there stays unbound (and so can't write), Make active starts a branch of
// its own, and a code turn with no branch goes on none.
func TestAmbiguousTipsAreNeverGuessed(t *testing.T) {
	s, g, m := recordedDemo(t)
	x, _ := explore(t, s, g.ID, m["B"].ID, "x")
	y, _ := explore(t, s, g.ID, m["B"].ID, "y")

	k := mustKey(t, s, g.ID, m["B"].ID)
	f, _ := s.loadBranchFile(g.ID)
	if _, bound := f.Bindings[k]; bound {
		t.Fatal("a key at a shared tip was bound by guessing")
	}
	before := tips(t, s, g.ID)
	if _, err := s.AddAs(g.ID, k, Node{Title: "?"}); !errors.Is(err, ErrBehind) {
		t.Fatalf("an unbound chat at a shared, unselected tip wrote: %v", err)
	}
	if _, ok, err := s.ChatBranch(g.ID, k); ok || err != nil {
		t.Fatalf("ChatBranch: %v %v", ok, err)
	}

	// B is on the head's line, so a session there joins the head, as code
	// sessions always have. C is the tip of the live branch C and of z, and
	// on no selected line: nothing to go by there.
	z, _ := explore(t, s, g.ID, m["C"].ID, "z")
	before = tips(t, s, g.ID)
	turn, err := s.AddCode(g.ID, CodeAt{Node: m["C"].ID}, Node{Title: "turn", Snapshot: "abc"})
	if err != nil || turn.Branch != "" || turn.Moved || turn.Node.Parent != m["C"].ID {
		t.Fatalf("a code turn at a shared tip: %+v %v", turn, err)
	}
	unchangedBut(t, before, tips(t, s, g.ID))
	if tipOf(t, s, g.ID, z) != m["C"].ID {
		t.Fatal("z moved")
	}

	if _, err := s.Activate(g.ID, m["B"].ID); err != nil {
		t.Fatal(err)
	}
	sel := selectedID(t, s, g.ID)
	if sel == x || sel == y {
		t.Fatal("Make active picked one of two branches by guessing")
	}
	if tipOf(t, s, g.ID, x) != m["B"].ID || tipOf(t, s, g.ID, y) != m["B"].ID {
		t.Fatal("Make active moved x or y")
	}
	consistent(t, s, g.ID)
}

// A binding that names no branch (dropped, forgotten, or bad) is refused,
// never replaced by a guess from the chat's tip, even when the tip is the
// head.
func TestMissingOrInvalidBindings(t *testing.T) {
	for _, bad := range []string{"bgone", ""} {
		t.Run(fmt.Sprintf("%q", bad), func(t *testing.T) {
			s, g, m := recordedDemo(t)
			k := mustKey(t, s, g.ID, m["D"].ID) // at the head, the selected tip
			f, _ := s.loadBranchFile(g.ID)
			f.Bindings[k] = bad
			if err := s.saveBranchFile(g.ID, f); err != nil {
				t.Fatal(err)
			}
			nodes, _ := s.Nodes(g.ID)
			before := tips(t, s, g.ID)

			_, err := s.AddAs(g.ID, k, Node{Title: "x"})
			if !errors.Is(err, ErrBranchGone) || !errors.Is(err, ErrBehind) {
				t.Fatalf("write: %v", err)
			}
			if _, _, err := s.DecideAs(g.ID, k, Node{Title: "x", Decision: &Choice{Choice: "x"}}, ""); !errors.Is(err, ErrBranchGone) {
				t.Fatalf("decide: %v", err)
			}
			if _, err := s.ContextFor(g.ID, k); !errors.Is(err, ErrBranchGone) {
				t.Fatalf("context: %v", err)
			}
			if _, _, err := s.ChatBranch(g.ID, k); !errors.Is(err, ErrBranchGone) {
				t.Fatalf("ChatBranch: %v", err)
			}
			after, _ := s.Nodes(g.ID)
			if len(after) != len(nodes) {
				t.Fatal("a node was written")
			}
			unchangedBut(t, before, tips(t, s, g.ID))
			consistent(t, s, g.ID)
		})
	}

	// A forgotten branch takes its chat's key with it.
	s, g, m := recordedDemo(t)
	x, kx := explore(t, s, g.ID, m["B"].ID, "x")
	x1 := addAs(t, s, g.ID, kx, "X1")
	if _, err := s.Forget(g.ID, x1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddAs(g.ID, kx, Node{Title: "x"}); !errors.Is(err, ErrNoKey) {
		t.Fatalf("a forgotten branch's chat: %v", err)
	}
	for _, b := range branches(t, s, g.ID).Branches {
		if b.ID == x {
			t.Fatal("the forgotten branch is still there")
		}
	}
	consistent(t, s, g.ID)
}

// ---------------------------------------------------------------------------
// Lifecycle with bound chats

func TestBoundChatsFollowTheLifecycle(t *testing.T) {
	s, g, m := recordedDemo(t)
	x, kx := explore(t, s, g.ID, m["D"].ID, "x")
	addAs(t, s, g.ID, kx, "X1")
	tip := tipOf(t, s, g.ID, x)
	for _, status := range []string{Parked, Abandoned} {
		var err error
		if status == Parked {
			_, err = s.ParkBranch(g.ID, x, "later")
		} else {
			_, err = s.AbandonBranch(g.ID, x, "")
		}
		if err != nil {
			t.Fatal(err)
		}
		var closed *ClosedError
		if _, err := s.AddAs(g.ID, kx, Node{Title: "x"}); !errors.As(err, &closed) || closed.Status != status || !errors.Is(err, ErrBehind) {
			t.Fatalf("%s: write %v", status, err)
		}
		if _, _, err := s.DecideAs(g.ID, kx, Node{Decision: &Choice{Choice: "y"}}, ""); !errors.As(err, &closed) {
			t.Fatalf("%s: decide %v", status, err)
		}
		if _, err := s.ContextFor(g.ID, kx); !errors.As(err, &closed) {
			t.Fatalf("%s: context %v", status, err)
		}
		if tipOf(t, s, g.ID, x) != tip {
			t.Fatal("a refused write moved the branch")
		}
		if _, err := s.ResumeBranch(g.ID, x); err != nil {
			t.Fatal(err)
		}
		// Resumed: live again, and its chat goes on, without the head.
		n := addAs(t, s, g.ID, kx, "after "+status)
		tip = n.ID
		if tipOf(t, s, g.ID, x) != n.ID || head(t, s, g.ID) != m["D"].ID {
			t.Fatal("the resumed branch's write went wrong")
		}
		for _, b := range branches(t, s, g.ID).Branches {
			if b.ID == x && b.Status != Live {
				t.Fatalf("a write changed the status to %s", b.Status)
			}
		}
	}
	// Selecting it moves the head to it; its chat writes there, now moving
	// the head too, and main's chat keeps writing to main, now live.
	k1 := mustKey(t, s, g.ID, m["D"].ID)
	if _, err := s.SelectBranch(g.ID, x, "agencies pay more"); err != nil {
		t.Fatal(err)
	}
	n := addAs(t, s, g.ID, kx, "X selected")
	if head(t, s, g.ID) != n.ID {
		t.Fatal("the selected branch's write didn't move the head")
	}
	addAs(t, s, g.ID, k1, "main, live")
	if head(t, s, g.ID) != n.ID {
		t.Fatal("a live branch's write moved the head")
	}
	consistent(t, s, g.ID)
}

// branch_from keeps its meaning: the old chat stops, wherever it was, and the
// new chat writes to the newly selected branch. Make active stops the chats
// of the line it leaves, but not chats on other branches.
func TestBranchFromIsUnchanged(t *testing.T) {
	s, g, m := recordedDemo(t)
	k1 := mustKey(t, s, g.ID, m["D"].ID)
	_, kx := explore(t, s, g.ID, m["D"].ID, "x")
	x1 := addAs(t, s, g.ID, kx, "X1")
	main := selectedID(t, s, g.ID)

	k2, target, err := s.BranchFrom(g.ID, k1, m["B"].ID, "test")
	if err != nil || target.ID != m["B"].ID {
		t.Fatal(err)
	}
	if head(t, s, g.ID) != m["B"].ID {
		t.Fatal("branch_from didn't move the head")
	}
	// The old chat stops, though its line (main) is live now.
	if _, err := s.AddAs(g.ID, k1, Node{Title: "x"}); !errors.Is(err, ErrRetired) || !errors.Is(err, ErrBehind) {
		t.Fatalf("the chat branch_from left: %v", err)
	}
	if _, err := s.ContextFor(g.ID, k1); !errors.Is(err, ErrBehind) {
		t.Fatalf("its context: %v", err)
	}
	for _, b := range branches(t, s, g.ID).Branches {
		if b.ID == main && b.Status != Live {
			t.Fatalf("main became %s", b.Status)
		}
	}
	// The explored chat isn't touched.
	if n := addAs(t, s, g.ID, kx, "X2"); n.Parent != x1.ID {
		t.Fatal("the explored chat lost its place")
	}
	// The new chat writes to the new selected branch.
	n := addAs(t, s, g.ID, k2, "after B")
	if head(t, s, g.ID) != n.ID || n.Parent != m["B"].ID {
		t.Fatal("the new chat's write")
	}

	// branch_from from an explored chat stops that chat too.
	k3, _, err := s.BranchFrom(g.ID, kx, x1.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddAs(g.ID, kx, Node{Title: "x"}); !errors.Is(err, ErrRetired) {
		t.Fatalf("the explored chat after branch_from: %v", err)
	}
	if n := addAs(t, s, g.ID, k3, "from X1"); n.Parent != x1.ID || head(t, s, g.ID) != n.ID {
		t.Fatal("the new chat from X1")
	}
	// Make active (Continue here) stops the selected line's chats, not others.
	_, ky := explore(t, s, g.ID, m["A"].ID, "y")
	if _, err := s.Activate(g.ID, m["C"].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddAs(g.ID, k3, Node{Title: "x"}); !errors.Is(err, ErrRetired) {
		t.Fatalf("the chat of the line Make active left: %v", err)
	}
	addAs(t, s, g.ID, ky, "Y1")
	consistent(t, s, g.ID)
}

// ---------------------------------------------------------------------------
// Suggestions

// Confirming a suggestion at the head moves the head's chats on main only:
// a chat explored from the head stays at its own branch's tip.
func TestConfirmedSuggestionsMoveOnlyMainsChats(t *testing.T) {
	s, g, m := recordedDemo(t)
	k1 := mustKey(t, s, g.ID, m["D"].ID)
	x, kx := explore(t, s, g.ID, m["D"].ID, "x")
	list, err := s.Suggest(g.ID, m["D"].ID, []Suggestion{{Choice: Choice{Choice: "Charge per seat"}, Evidence: "we'll charge per seat"}})
	if err != nil || len(list) != 1 {
		t.Fatalf("suggest: %v %v", list, err)
	}
	dec, err := s.ConfirmSuggestion(g.ID, list[0].ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n := addAs(t, s, g.ID, k1, "after"); n.Parent != dec.ID {
		t.Fatal("main's chat didn't follow the confirmed decision")
	}
	if n := addAs(t, s, g.ID, kx, "on x"); n.Parent != m["D"].ID || tipOf(t, s, g.ID, x) != n.ID {
		t.Fatal("the explored chat followed main's decision")
	}
	consistent(t, s, g.ID)
}

// ---------------------------------------------------------------------------
// Code turns

func TestCodeTurnsFollowTheirBranch(t *testing.T) {
	s, g, m := recordedDemo(t)
	main := selectedID(t, s, g.ID)
	code := func(at CodeAt) CodeTurn {
		t.Helper()
		turn, err := s.AddCode(g.ID, at, Node{Title: "turn", Snapshot: "abc"})
		if err != nil {
			t.Fatal(err)
		}
		return turn
	}
	// A first turn binds to the selected branch and moves the head.
	t1 := code(CodeAt{})
	if t1.Branch != main || !t1.Moved || head(t, s, g.ID) != t1.Node.ID {
		t.Fatalf("first turn: %+v", t1)
	}
	at := CodeAt{Node: t1.Node.ID, Branch: t1.Branch}

	// Another branch selected: the session's branch is live, and its turns
	// extend it without the head.
	x, _ := explore(t, s, g.ID, m["B"].ID, "x")
	if _, err := s.SelectBranch(g.ID, x, ""); err != nil {
		t.Fatal(err)
	}
	t2 := code(at)
	if t2.Branch != main || t2.Moved || tipOf(t, s, g.ID, main) != t2.Node.ID || head(t, s, g.ID) != m["B"].ID {
		t.Fatalf("turn on a live branch: %+v", t2)
	}
	at.Node = t2.Node.ID

	// Parked: the turn is still recorded on it, its status and history stay,
	// and the branch's decision chats are still refused.
	kMain := mustKey(t, s, g.ID, t2.Node.ID)
	f, _ := s.loadBranchFile(g.ID)
	f.bind(kMain, main)
	_ = s.saveBranchFile(g.ID, f)
	if _, err := s.ParkBranch(g.ID, main, "on hold"); err != nil {
		t.Fatal(err)
	}
	hist := len(b(t, s, g.ID, t2.Node.ID).History)
	t3 := code(at)
	got := b(t, s, g.ID, t3.Node.ID)
	if t3.Branch != main || t3.Moved || got.Status != Parked || len(got.History) != hist || got.Reason != "on hold" {
		t.Fatalf("turn on a parked branch: %+v %+v", t3, got)
	}
	var closed *ClosedError
	if _, err := s.AddAs(g.ID, kMain, Node{Title: "x"}); !errors.As(err, &closed) {
		t.Fatalf("a decision chat on the parked branch after a code turn: %v", err)
	}
	at.Node = t3.Node.ID

	// A session further back on its branch's line joins its tip, as sessions
	// on the head's line join the head.
	t4 := code(CodeAt{Node: t2.Node.ID, Branch: main})
	if t4.Branch != main || t4.Node.Parent != t3.Node.ID {
		t.Fatalf("a session behind on its branch's line: %+v", t4)
	}
	// One whose node is off its branch's line goes on no branch.
	t4b := code(CodeAt{Node: m["C"].ID, Branch: main})
	if t4b.Branch != "" || t4b.Node.Parent != m["C"].ID || tipOf(t, s, g.ID, main) != t4.Node.ID {
		t.Fatalf("a session off its branch's line: %+v", t4b)
	}
	// A session whose branch is gone goes on no branch, never the selected one.
	t5 := code(CodeAt{Node: m["B"].ID, Branch: "bgone"})
	if t5.Branch != "" || t5.Moved || tipOf(t, s, g.ID, x) != m["B"].ID {
		t.Fatalf("a session whose branch is gone: %+v", t5)
	}
	consistent(t, s, g.ID)
}

// ---------------------------------------------------------------------------
// Interrupted writes and concurrency

// A write to a live branch stopped after each step: the next read finds a
// consistent graph, the head never moved, no other branch moved, and the
// chat goes on.
func TestInterruptedLiveBranchWritesRecover(t *testing.T) {
	for _, step := range []string{"node", "branches", "graph", "chats"} {
		t.Run(step, func(t *testing.T) {
			s, g, m := recordedDemo(t)
			k1 := mustKey(t, s, g.ID, m["D"].ID)
			x, kx := explore(t, s, g.ID, m["D"].ID, "x")
			before := tips(t, s, g.ID)
			crashAfter(t, step)
			if _, err := s.AddAs(g.ID, kx, Node{Title: "E"}); !errors.Is(err, errCrash) {
				t.Fatalf("expected the crash, got %v", err)
			}
			crashAt = nil
			fresh, _ := OpenSpace(s.Dir)
			consistent(t, fresh, g.ID)
			if head(t, fresh, g.ID) != m["D"].ID {
				t.Fatal("the head moved")
			}
			unchangedBut(t, before, tips(t, fresh, g.ID), x)
			n := addAs(t, fresh, g.ID, kx, "E2")
			want := m["D"].ID
			if step != "node" {
				want = before[x] // the tip moved with the write
				if tip := tipOf(t, fresh, g.ID, x); n.ID != tip {
					t.Fatal("E2 isn't x's tip")
				}
				if n.Parent == m["D"].ID {
					t.Fatal("the interrupted write was lost or repeated")
				}
			} else if n.Parent != want {
				t.Fatalf("E2 under %s", n.Parent)
			}
			// main's chat, at the same node x started from, was never moved.
			if n := addAs(t, fresh, g.ID, k1, "main"); n.Parent != m["D"].ID {
				t.Fatalf("main's chat was moved: wrote under %s", n.Parent)
			}
			consistent(t, fresh, g.ID)
		})
	}
}

// Explore stopped after each step leaves either nothing, or a branch with no
// chat: never a chat that isn't bound.
func TestInterruptedExploreRecovers(t *testing.T) {
	for _, step := range []string{"branches", "graph", "chats"} {
		t.Run(step, func(t *testing.T) {
			s, g, m := recordedDemo(t)
			crashAfter(t, step)
			if _, err := s.Explore(g.ID, m["D"].ID, "x", "test"); !errors.Is(err, errCrash) {
				t.Fatalf("expected the crash, got %v", err)
			}
			crashAt = nil
			fresh, _ := OpenSpace(s.Dir)
			consistent(t, fresh, g.ID)
			if head(t, fresh, g.ID) != m["D"].ID {
				t.Fatal("the head moved")
			}
			f, _ := fresh.loadBranchFile(g.ID)
			chats, _ := fresh.loadChats(g.ID)
			for k := range chats {
				if _, ok := f.Bindings[k]; !ok && chats[k].Tip == m["D"].ID {
					t.Fatalf("a chat at D isn't bound: %s", k)
				}
			}
		})
	}
}

// Two processes write at once to two branches that end at the same node:
// both writes land, each on its own branch, every round.
func TestParallelWritersAcrossProcesses(t *testing.T) {
	if os.Getenv("ALOG_BRANCH_WRITER") != "" {
		return
	}
	s, g, m := recordedDemo(t)
	main := selectedID(t, s, g.ID)
	k1 := mustKey(t, s, g.ID, m["D"].ID)
	x, kx := explore(t, s, g.ID, m["D"].ID, "x")
	for round := 0; round < 4; round++ {
		var wg sync.WaitGroup
		out := make([]string, 2)
		for i, k := range []string{k1, kx} {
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
		for _, o := range out {
			if !strings.Contains(o, "WROTE") {
				t.Fatalf("round %d: %v", round, out)
			}
		}
		consistent(t, s, g.ID)
	}
	pm, _ := s.pathRaw(g.ID, tipOf(t, s, g.ID, main))
	px, _ := s.pathRaw(g.ID, tipOf(t, s, g.ID, x))
	if len(pm) != 3+4 || len(px) != 3+4 || head(t, s, g.ID) != tipOf(t, s, g.ID, main) {
		t.Fatalf("main %d nodes, x %d nodes", len(pm), len(px))
	}
}

// Many chats on many branches, writing at once in one process: every write
// lands on its chat's branch, in order.
func TestParallelWritersInOneProcess(t *testing.T) {
	s, g, m := recordedDemo(t)
	type chat struct{ branch, key string }
	chats := []chat{{selectedID(t, s, g.ID), mustKey(t, s, g.ID, m["D"].ID)}}
	for i, nid := range []string{m["D"].ID, m["D"].ID, m["B"].ID, m["C"].ID} {
		x, k := explore(t, s, g.ID, nid, fmt.Sprintf("b%d", i))
		chats = append(chats, chat{x, k})
	}
	start := tips(t, s, g.ID)
	const writes = 5
	var wg sync.WaitGroup
	errs := make(chan error, len(chats)*writes)
	for _, c := range chats {
		wg.Add(1)
		go func(c chat) {
			defer wg.Done()
			sp, _ := OpenSpace(s.Dir)
			for i := 0; i < writes; i++ {
				if _, err := sp.AddAs(g.ID, c.key, Node{Title: fmt.Sprintf("%s-%d", c.branch, i)}); err != nil {
					errs <- err
				}
			}
		}(c)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	for _, c := range chats {
		path, _ := s.pathRaw(g.ID, tipOf(t, s, g.ID, c.branch))
		var own []string
		for _, n := range path {
			if strings.HasPrefix(n.Title, "b") && strings.Contains(n.Title, "-") {
				own = append(own, n.Title)
			}
		}
		if len(own) != writes || path[len(path)-writes-1].ID != start[c.branch] {
			t.Fatalf("branch %s got %v", c.branch, own)
		}
		for i, title := range own {
			if title != fmt.Sprintf("%s-%d", c.branch, i) {
				t.Fatalf("branch %s got %v", c.branch, own)
			}
		}
	}
	consistent(t, s, g.ID)
}

// ---------------------------------------------------------------------------
// Older binaries

// An older alog sees an explored chat at the head as the head's chat, and may
// write there. That moves the head outside the records: it is reviewed, not
// reconciled, and both lines are kept.
func TestOlderBinaryWriteFromAnExploredChatIsReviewed(t *testing.T) {
	s, g, m := recordedDemo(t)
	x, kx := explore(t, s, g.ID, m["D"].ID, "x")
	old := oldAdd(t, s, g.ID, "written by an old alog")
	info := branches(t, s, g.ID)
	if info.Review == nil || !info.Review.HeadMismatch {
		t.Fatal("an older binary's write wasn't reviewed")
	}
	if _, err := s.AddAs(g.ID, kx, Node{Title: "x"}); !errors.Is(err, ErrNeedsReview) {
		t.Fatalf("writes during review: %v", err)
	}
	if err := s.ResolveHead(g.ID, KeepBranches); err != nil {
		t.Fatal(err)
	}
	if head(t, s, g.ID) != m["D"].ID {
		t.Fatal("keep-branches should put the head back")
	}
	if _, err := s.Node(g.ID, old.ID); err != nil {
		t.Fatal("the old binary's node was lost")
	}
	if n := addAs(t, s, g.ID, kx, "X1"); tipOf(t, s, g.ID, x) != n.ID || n.Parent != m["D"].ID {
		t.Fatal("the explored chat after review")
	}
	consistent(t, s, g.ID)
}

// The bindings survive an older alog rewriting chats.json, since they aren't
// in it.
func TestOlderBinaryChatsRewriteKeepsBindings(t *testing.T) {
	s, g, m := recordedDemo(t)
	x, kx := explore(t, s, g.ID, m["D"].ID, "x")
	type oldChat struct {
		Key, Tip, Source string
	}
	chats, _ := s.loadChats(g.ID)
	rewritten := map[string]oldChat{}
	for k, c := range chats {
		rewritten[k] = oldChat{c.Key, c.Tip, c.Source}
	}
	if err := writeJSON(s.chatsPath(g.ID), rewritten); err != nil {
		t.Fatal(err)
	}
	if n := addAs(t, s, g.ID, kx, "X1"); tipOf(t, s, g.ID, x) != n.ID || head(t, s, g.ID) != m["D"].ID {
		t.Fatal("the binding was lost")
	}
}
