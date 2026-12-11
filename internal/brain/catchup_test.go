package brain

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

// Two sessions on one direction: A and B both at CP2 on main.
func twoSessions(t *testing.T) (s *Space, g Graph, kA, kB string, p1, p2 Node) {
	t.Helper()
	s, g, kA, p1, p2 = saasPoints(t)
	kB = mustKey(t, s, g.ID, p2.ID)
	return
}

func nodeCount(t *testing.T, s *Space, gid string) int {
	t.Helper()
	ns, err := s.Nodes(gid)
	if err != nil {
		t.Fatal(err)
	}
	return len(ns)
}

func chatTip(t *testing.T, s *Space, gid, key string) string {
	t.Helper()
	chats, err := s.loadChats(gid)
	if err != nil {
		t.Fatal(err)
	}
	return chats[key].Tip
}

// wantCatchUp checks a save was refused with a catch-up to latest, and that
// nothing was written but the chat's tip.
func wantCatchUp(t *testing.T, s *Space, gid, key string, d PointDelta, latest string) {
	t.Helper()
	n := nodeCount(t, s, gid)
	before := tips(t, s, gid)
	h := head(t, s, gid)
	if d.Title == "" {
		d.Title = "late"
	}
	_, err := s.SavePoint(gid, key, d)
	var up *CatchUpError
	if !errors.As(err, &up) || up.Latest.ID != latest {
		t.Fatalf("want a catch-up to %s, got %v", latest, err)
	}
	if nodeCount(t, s, gid) != n || head(t, s, gid) != h {
		t.Fatal("a catch-up wrote a point or moved the head")
	}
	unchangedBut(t, before, tips(t, s, gid))
	if chatTip(t, s, gid, key) != latest {
		t.Fatal("the chat wasn't moved to the latest point")
	}
}

// B is behind a child A saved: B's change isn't applied. B catches up, its
// old delta is refused as stale, and only a change sent against the latest
// point is saved, keeping A's decision.
func TestCatchUpAfterAChild(t *testing.T) {
	s, g, kA, kB, _, p2 := twoSessions(t)
	a := save(t, s, g.ID, kA, PointDelta{Base: p2.ID, Add: []PointDecision{dec("Trial", "14 days")}}).Node
	late := PointDelta{Base: p2.ID, Title: "late", Add: []PointDecision{dec("Launch", "US first")}}
	wantCatchUp(t, s, g.ID, kB, late, a.ID)

	n := nodeCount(t, s, g.ID)
	var stale *PointStaleError
	if _, err := s.SavePoint(g.ID, kB, late); !errors.As(err, &stale) || stale.Current != a.ID {
		t.Fatalf("the old delta again: %v", err)
	}
	if nodeCount(t, s, g.ID) != n {
		t.Fatal("the stale delta was saved")
	}
	late.Base = a.ID
	r := save(t, s, g.ID, kB, late)
	if r.Placement != PlaceChild || r.Node.Parent != a.ID || !strings.Contains(choicesOf(r.Node), "Trial=14 days") || !strings.Contains(choicesOf(r.Node), "Launch=US first") {
		t.Fatalf("resent: %+v %s", r, choicesOf(r.Node))
	}
	// A is now behind B, and catches up the same way.
	wantCatchUp(t, s, g.ID, kA, PointDelta{Base: a.ID, Add: []PointDecision{dec("Support", "email")}}, r.Node.ID)
}

// A changed CP2 ($15 → $29, Stack removed, both set in CP2, so A's point
// follows CP2). B, still at CP2, can't bring back $15 or the stack: its delta
// against CP2 is refused, and after the catch-up its change lands on A's
// point, as a copy of CP2 merging it.
func TestCatchUpAfterAReplacementNeverRestoresOldDecisions(t *testing.T) {
	s, g, kA, kB, _, p2 := twoSessions(t)
	a := save(t, s, g.ID, kA, PointDelta{Base: p2.ID,
		Modify: []DecisionChange{{ID: idOf(t, p2, "Price"), Choice: "$29/month"}},
		Remove: []string{idOf(t, p2, "Stack")}}).Node
	if a.Supersedes != "" || a.Parent != p2.ID {
		t.Fatalf("A's replacement: %+v", a)
	}
	late := PointDelta{Base: p2.ID, Title: "late", Modify: []DecisionChange{{ID: idOf(t, p2, "Free plan"), Choice: "3 clients"}}}
	wantCatchUp(t, s, g.ID, kB, late, a.ID)
	// The old delta, or a re-add of what A dropped, against the old point.
	for _, d := range []PointDelta{late, {Base: p2.ID, Title: "x", Add: []PointDecision{dec("Stack", "Next.js + Supabase")}}} {
		if _, err := s.SavePoint(g.ID, kB, d); !errors.Is(err, ErrStale) {
			t.Fatalf("stale delta: %v", err)
		}
	}
	late.Base = a.ID
	r := save(t, s, g.ID, kB, late)
	got := choicesOf(r.Node)
	if r.Node.Supersedes != a.ID || r.Node.Parent != p2.ID || !strings.Contains(got, "Price=$29/month") || strings.Contains(got, "$15") || strings.Contains(got, "Stack") || !strings.Contains(got, "Free plan=3 clients") {
		t.Fatalf("after catch-up: %s", got)
	}
}

// Two sessions started on an empty graph: the one that saves second catches
// up to the first point instead of being refused, even once the graph has
// more points, as long as it has one line.
func TestCatchUpFromAnEmptyGraph(t *testing.T) {
	s, g, kA := pointGraph(t)
	kB := mustKey(t, s, g.ID, "")
	p1 := cp1(t, s, g.ID, kA)
	wantCatchUp(t, s, g.ID, kB, PointDelta{Add: []PointDecision{dec("Audience", "agencies")}}, p1.ID)

	s2, g2, kA2 := pointGraph(t)
	kB2 := mustKey(t, s2, g2.ID, "")
	q1 := cp1(t, s2, g2.ID, kA2)
	q2 := save(t, s2, g2.ID, kA2, PointDelta{Base: q1.ID, Add: []PointDecision{dec("Trial", "none")}}).Node
	wantCatchUp(t, s2, g2.ID, kB2, PointDelta{Add: []PointDecision{dec("Audience", "agencies")}}, q2.ID)
}

// A switch of the selected branch doesn't carry a behind chat across: it
// catches up on its own branch only, and the newly selected one is untouched.
func TestCatchUpStaysOnItsBranchAcrossASwitch(t *testing.T) {
	s, g, kA, kB, p1, p2 := twoSessions(t)
	main := selectedBranch(t, s, g.ID).ID
	x, kX := explore(t, s, g.ID, p1.ID, "agencies")
	xp := save(t, s, g.ID, kX, PointDelta{Base: p1.ID, Add: []PointDecision{dec("Seats", "$12")}}).Node
	if _, err := s.SelectBranch(g.ID, x, "try it"); err != nil {
		t.Fatal(err)
	}
	a := save(t, s, g.ID, kA, PointDelta{Base: p2.ID, Add: []PointDecision{dec("Trial", "14 days")}}).Node
	if head(t, s, g.ID) != xp.ID {
		t.Fatal("a save on main moved the head off the selected branch")
	}
	wantCatchUp(t, s, g.ID, kB, PointDelta{Base: p2.ID, Add: []PointDecision{dec("Launch", "US")}}, a.ID)
	if b, _, _ := s.ChatBranch(g.ID, kB); b.ID != main {
		t.Fatalf("B moved to branch %s", b.ID)
	}
	if tipOf(t, s, g.ID, x) != xp.ID {
		t.Fatal("the selected branch moved")
	}
	r := save(t, s, g.ID, kB, PointDelta{Base: a.ID, Add: []PointDecision{dec("Launch", "US")}})
	if r.Branch != main || strings.Contains(choicesOf(r.Node), "Seats") {
		t.Fatalf("B's save: %+v", r)
	}
}

// A moved onto an alternative. B stays on main, which didn't move, so B
// saves without a catch-up; a chat on the alternative that falls behind
// catches up there, never on main, and main's chats never on it.
func TestCatchUpNeverCrossesAnAlternative(t *testing.T) {
	s, g, kA, kB, _, p2 := twoSessions(t)
	main := selectedBranch(t, s, g.ID).ID
	d := save(t, s, g.ID, kA, PointDelta{Base: p2.ID, Intent: IntentAlternative, Modify: []DecisionChange{{ID: idOf(t, p2, "Audience"), Choice: "agencies"}}})
	if d.Placement != PlaceBranch {
		t.Fatal(d.Placement)
	}
	r := save(t, s, g.ID, kB, PointDelta{Base: p2.ID, Add: []PointDecision{dec("Trial", "14 days")}})
	if r.Branch != main || r.Placement != PlaceChild || strings.Contains(choicesOf(r.Node), "agencies") {
		t.Fatalf("B on main: %+v", r)
	}
	// A second chat on the alternative, then A moves it on.
	kD := mustKey(t, s, g.ID, d.Node.ID)
	a2 := save(t, s, g.ID, kA, PointDelta{Base: d.Node.ID, Add: []PointDecision{dec("Seats", "$12")}}).Node
	wantCatchUp(t, s, g.ID, kD, PointDelta{Base: d.Node.ID, Add: []PointDecision{dec("Approvals", "yes")}}, a2.ID)
	if b, _, _ := s.ChatBranch(g.ID, kD); b.ID != d.Branch {
		t.Fatal("the alternative's chat changed branch")
	}
	// Main's chat behind main: caught up on main.
	kM := mustKey(t, s, g.ID, r.Node.ID)
	m2 := save(t, s, g.ID, kB, PointDelta{Base: r.Node.ID, Add: []PointDecision{dec("Launch", "US")}}).Node
	wantCatchUp(t, s, g.ID, kM, PointDelta{Base: r.Node.ID, Add: []PointDecision{dec("Support", "email")}}, m2.ID)
	if strings.Contains(choicesOf(m2), "Seats") || strings.Contains(choicesOf(a2), "Trial") {
		t.Fatal("decisions crossed directions")
	}
}

// No catch-up where the existing protections apply: a parked or abandoned
// branch, an unbound chat left on another line, a retired chat, and a line
// whose latest node isn't a point.
func TestNoCatchUpWhereWritesAreRefused(t *testing.T) {
	s, g, kA, kB, p1, p2 := twoSessions(t)
	a := save(t, s, g.ID, kA, PointDelta{Base: p2.ID, Add: []PointDecision{dec("Trial", "14 days")}}).Node
	main := selectedBranch(t, s, g.ID).ID
	x, _ := explore(t, s, g.ID, p1.ID, "parked line")
	if _, err := s.SelectBranch(g.ID, x, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ParkBranch(g.ID, main, "later"); err != nil {
		t.Fatal(err)
	}
	var closed *ClosedError
	if _, err := s.SavePoint(g.ID, kB, PointDelta{Base: p2.ID, Title: "x", Add: []PointDecision{dec("Launch", "US")}}); !errors.As(err, &closed) {
		t.Fatalf("parked: %v", err)
	}
	if chatTip(t, s, g.ID, kB) != p2.ID {
		t.Fatal("a parked branch's chat was moved")
	}
	_ = a

	// An unbound chat on an old line: behind, as before.
	s2, g2, k2, _, q2 := saasPoints(t)
	old := mustKey(t, s2, g2.ID, q2.ID)
	f, _ := s2.loadBranchFile(g2.ID)
	delete(f.Bindings, old)
	_ = s2.saveBranchFile(g2.ID, f)
	save(t, s2, g2.ID, k2, PointDelta{Base: q2.ID, Add: []PointDecision{dec("Trial", "x")}})
	if _, err := s2.SavePoint(g2.ID, old, PointDelta{Base: q2.ID, Title: "x", Add: []PointDecision{dec("Launch", "US")}}); !errors.Is(err, ErrBehind) {
		t.Fatalf("unbound: %v", err)
	}

	// The line's latest node isn't a point (an auto-mode node after it).
	s3, g3, k3, _, r2 := saasPoints(t)
	other := mustKey(t, s3, g3.ID, r2.ID)
	if _, err := s3.AddAs(g3.ID, k3, Node{Title: "auto checkpoint"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s3.SavePoint(g3.ID, other, PointDelta{Base: r2.ID, Title: "x", Add: []PointDecision{dec("Launch", "US")}}); !errors.Is(err, ErrBehind) {
		t.Fatalf("non-point tip: %v", err)
	}
	if chatTip(t, s3, g3.ID, other) != r2.ID {
		t.Fatal("moved to a non-point")
	}
}

// Many sessions save against the same point at once: one point is written,
// every other session is caught up, and none of their changes is applied.
func TestConcurrentSessionsCatchUp(t *testing.T) {
	s, g, _, _, p2 := saasPoints(t)
	keys := make([]string, 6)
	for i := range keys {
		keys[i] = mustKey(t, s, g.ID, p2.ID)
	}
	errs := make([]error, len(keys))
	var wg sync.WaitGroup
	for i, k := range keys {
		wg.Add(1)
		go func(i int, k string) {
			defer wg.Done()
			sp, _ := OpenSpace(s.Dir)
			_, errs[i] = sp.SavePoint(g.ID, k, PointDelta{Base: p2.ID, Title: "x", Add: []PointDecision{dec(fmt.Sprintf("Topic %d", i), "yes")}})
		}(i, k)
	}
	wg.Wait()
	written, caught := 0, 0
	for i, err := range errs {
		var up *CatchUpError
		switch {
		case err == nil:
			written++
		case errors.As(err, &up):
			caught++
		default:
			t.Errorf("session %d: %v", i, err)
		}
	}
	nodes, _ := s.Nodes(g.ID)
	if written != 1 || caught != len(keys)-1 || len(nodes) != 3 {
		t.Fatalf("%d written, %d caught up, %d nodes", written, caught, len(nodes))
	}
	latest := head(t, s, g.ID)
	n, _ := s.Node(g.ID, latest)
	if len(n.Decisions) != len(p2.Decisions)+1 {
		t.Fatalf("the written point has %d decisions", len(n.Decisions))
	}
	for _, k := range keys {
		if chatTip(t, s, g.ID, k) != latest {
			t.Fatal("a session isn't at the latest point")
		}
	}
	consistent(t, s, g.ID)
}
