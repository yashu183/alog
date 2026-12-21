package brain

import (
	"errors"
	"strings"
	"testing"
)

// saasPoints is the freelancer SaaS so far: a first point with the audience,
// then a second with pricing and the stack.
func saasPoints(t *testing.T) (s *Space, g Graph, key string, p1, p2 Node) {
	t.Helper()
	s, g, key = pointGraph(t)
	p1 = save(t, s, g.ID, key, PointDelta{Title: "Audience", Add: []PointDecision{
		dec("Audience", "solo freelancers"),
	}}).Node
	p2 = save(t, s, g.ID, key, PointDelta{Base: p1.ID, Title: "Plan", Add: []PointDecision{
		dec("Price", "$15/month"), dec("Free plan", "2 clients"), dec("Email provider", "Resend"), dec("Stack", "Next.js + Supabase"),
	}}).Node
	return
}

func selectedBranch(t *testing.T, s *Space, gid string) Branch {
	t.Helper()
	for _, b := range branches(t, s, gid).Branches {
		if b.Status == Selected {
			return b
		}
	}
	t.Fatal("no selected branch")
	return Branch{}
}

// A change is a change, whatever it touches: $15 → $29 (set in the current
// point) follows it, a trial is a child, a change of something set earlier
// copies that point, the audience too, and so does changing most of the
// decisions at once. None of them starts a branch.
func TestChangesNeverBranchByThemselves(t *testing.T) {
	s, g, key, p1, p2 := saasPoints(t)
	n := len(tips(t, s, g.ID)) // recorded branches only: a superseded point's line is worked out, not recorded

	r := save(t, s, g.ID, key, PointDelta{Base: p2.ID, Modify: []DecisionChange{{ID: idOf(t, p2, "Price"), Choice: "$29/month"}}})
	if r.Placement != PlaceChild || r.Node.Supersedes != "" || r.Node.Parent != p2.ID {
		t.Fatalf("price change: %+v", r)
	}
	r = save(t, s, g.ID, key, PointDelta{Base: r.Node.ID, Add: []PointDecision{dec("Trial", "14 days")}})
	if r.Placement != PlaceChild {
		t.Fatalf("trial: %+v", r)
	}
	trial := r.Node
	r = save(t, s, g.ID, key, PointDelta{Base: r.Node.ID, Modify: []DecisionChange{{ID: idOf(t, r.Node, "Email provider"), Choice: "Postmark"}}})
	if r.Placement != PlaceReplace || r.Node.Parent != p2.ID || r.Node.Supersedes != trial.ID {
		t.Fatalf("minor technical change: %+v", r)
	}
	// Solo freelancers → agencies: a copy of the first point, everything
	// since merged in.
	cur := r.Node
	r = save(t, s, g.ID, key, PointDelta{Base: cur.ID, Title: "Agencies",
		Modify: []DecisionChange{{ID: idOf(t, cur, "Audience"), Choice: "small agencies (5-50)"}}})
	if r.Placement != PlaceReplace || r.Node.Parent != p1.ID || r.Node.Supersedes != cur.ID || head(t, s, g.ID) != r.Node.ID {
		t.Fatalf("audience change: %+v", r)
	}
	if choicesOf(r.Node) != "Audience=small agencies (5-50), Price=$29/month, Free plan=2 clients, Email provider=Postmark, Stack=Next.js + Supabase, Trial=14 days" {
		t.Fatalf("snapshot: %s", choicesOf(r.Node))
	}
	// Most of the decisions at once.
	cur = r.Node
	d := PointDelta{Base: cur.ID, Remove: []string{idOf(t, cur, "Trial")}}
	for _, topic := range []string{"Price", "Free plan", "Stack", "Email provider"} {
		d.Modify = append(d.Modify, DecisionChange{ID: idOf(t, cur, topic), Choice: "other"})
	}
	if r = save(t, s, g.ID, key, d); r.Placement == PlaceBranch {
		t.Fatalf("many changes: %+v", r)
	}
	if got := len(tips(t, s, g.ID)); got != n {
		t.Fatalf("%d branches, want %d: a change started one", got, n)
	}
	consistent(t, s, g.ID)
}

// "Keep this as an alternative": alog starts a new live branch at the
// current point, saves the alternative there as its child, and moves the chat
// onto it. The original branch, its tip, the selected branch and the head
// don't change.
func TestAnAlternativeForksAtTheCurrentPoint(t *testing.T) {
	s, g, key, _, p2 := saasPoints(t)
	main := selectedBranch(t, s, g.ID)
	before := tips(t, s, g.ID)

	r := save(t, s, g.ID, key, PointDelta{Base: p2.ID, Title: "Agency pricing", Intent: IntentAlternative,
		Modify: []DecisionChange{{ID: idOf(t, p2, "Price"), Choice: "$49 flat"}}})
	if r.Placement != PlaceBranch || r.From != main.ID || r.Branch == main.ID || r.Node.Parent != p2.ID || r.Node.Supersedes != "" {
		t.Fatalf("alternative: %+v", r)
	}
	if r.BranchName != "Price: $49 flat" {
		t.Fatalf("branch name %q", r.BranchName)
	}
	if choicesOf(r.Node) != "Audience=solo freelancers, Price=$49 flat, Free plan=2 clients, Email provider=Resend, Stack=Next.js + Supabase" {
		t.Fatalf("snapshot: %s", choicesOf(r.Node))
	}
	if head(t, s, g.ID) != p2.ID || selectedBranch(t, s, g.ID).ID != main.ID {
		t.Fatal("the head or the selection moved")
	}
	after := tips(t, s, g.ID)
	unchangedBut(t, before, after, r.Branch)
	if after[r.Branch] != r.Node.ID {
		t.Fatal("the new branch doesn't end at the new point")
	}
	for _, b := range branches(t, s, g.ID).Branches {
		if b.ID == r.Branch && (b.Status != Live || b.Fork != p2.ID || len(b.History) != 1 || b.History[0].Via != IntentAlternative) {
			t.Fatalf("new branch: %+v", b)
		}
	}
	// The chat continues on the new branch, and nothing of it reaches main.
	if f, _ := s.loadBranchFile(g.ID); f.Bindings[key] != r.Branch {
		t.Fatal("the chat isn't on the new branch")
	}
	r2 := save(t, s, g.ID, key, PointDelta{Base: r.Node.ID, Add: []PointDecision{dec("Seats", "unlimited")}})
	if r2.Placement != PlaceChild || r2.Branch != r.Branch || r2.Node.Parent != r.Node.ID {
		t.Fatalf("next save: %+v", r2)
	}
	path, _ := s.ActivePath(g.ID)
	for _, n := range path {
		if n.ID == r.Node.ID || n.ID == r2.Node.ID {
			t.Fatal("the alternative reached the selected path")
		}
	}
	consistent(t, s, g.ID)
}

// Only continue and alternative are intents ("replace", from older clients,
// is a plain change), and the first checkpoint can't be an alternative.
func TestIntents(t *testing.T) {
	s, g, key, p1, p2 := saasPoints(t)
	main := selectedBranch(t, s, g.ID)
	r := save(t, s, g.ID, key, PointDelta{Base: p2.ID, Intent: "replace",
		Modify: []DecisionChange{{ID: idOf(t, p2, "Audience"), Choice: "small agencies"}}})
	if r.Placement != PlaceReplace || r.Branch != main.ID || r.Node.Supersedes != p2.ID || r.Node.Parent != p1.ID {
		t.Fatalf("replace: %+v", r)
	}
	if _, err := s.SavePoint(g.ID, key, PointDelta{Base: r.Node.ID, Title: "x", Intent: "fork", Add: []PointDecision{dec("Trial", "none")}}); !errors.Is(err, ErrInvalidDelta) {
		t.Fatalf("bad intent: %v", err)
	}
	s2, g2, k2 := pointGraph(t)
	if _, err := s2.SavePoint(g2.ID, k2, PointDelta{Title: "x", Intent: IntentAlternative, Add: []PointDecision{dec("Audience", "agencies")}}); !errors.Is(err, ErrInvalidDelta) {
		t.Fatalf("alternative without a current point: %v", err)
	}
}

// An alternative on a live branch that isn't selected forks at the chat's
// point there, and the live branch keeps its tip. An alternative to the
// first point forks at it.
func TestAlternativesFromALiveBranchAndFromTheRoot(t *testing.T) {
	s, g, _, live, _, kLive, p1, p2 := pointsOnBranches(t)
	l1 := save(t, s, g.ID, kLive, PointDelta{Base: p1.ID, Add: []PointDecision{dec("Seats", "$12")}}).Node
	before := tips(t, s, g.ID)
	r := save(t, s, g.ID, kLive, PointDelta{Base: l1.ID, Intent: IntentAlternative,
		Modify: []DecisionChange{{ID: idOf(t, l1, "Audience"), Choice: "enterprises"}}})
	if r.Placement != PlaceBranch || r.From != live || r.Node.Parent != l1.ID {
		t.Fatalf("alternative from live: %+v", r)
	}
	unchangedBut(t, before, tips(t, s, g.ID), r.Branch)
	if head(t, s, g.ID) != p2.ID {
		t.Fatal("head moved")
	}

	// The root: CP1 is the chat's only point.
	s, g, key := pointGraph(t)
	root := cp1(t, s, g.ID, key)
	r = save(t, s, g.ID, key, PointDelta{Base: root.ID, Intent: IntentAlternative, Modify: []DecisionChange{{ID: idOf(t, root, "Audience"), Choice: "agencies"}}})
	if r.Placement != PlaceBranch || r.Node.Parent != root.ID || head(t, s, g.ID) != root.ID {
		t.Fatalf("root alternative: %+v", r)
	}
	consistent(t, s, g.ID)
}

// Two chats on the same graph: one moves onto an alternative, the other
// keeps saving on main with main's decisions only. Nothing mixes either way.
func TestAlternativesDontMix(t *testing.T) {
	s, g, key, _, p2 := saasPoints(t)
	other := mustKey(t, s, g.ID, p2.ID)
	r := save(t, s, g.ID, key, PointDelta{Base: p2.ID, Intent: IntentAlternative, Modify: []DecisionChange{{ID: idOf(t, p2, "Audience"), Choice: "agencies"}}})
	if r.Placement != PlaceBranch {
		t.Fatal(r.Placement)
	}
	m := save(t, s, g.ID, other, PointDelta{Base: p2.ID, Add: []PointDecision{dec("Trial", "14 days")}})
	if m.Placement != PlaceChild || m.Branch != r.From || strings.Contains(choicesOf(m.Node), "agencies") {
		t.Fatalf("main after the alternative: %+v %s", m, choicesOf(m.Node))
	}
	a := save(t, s, g.ID, key, PointDelta{Base: r.Node.ID, Add: []PointDecision{dec("Seats", "$12")}})
	if strings.Contains(choicesOf(a.Node), "Trial") || !strings.Contains(choicesOf(a.Node), "agencies") {
		t.Fatalf("agency line: %s", choicesOf(a.Node))
	}
	ctxMain, _ := s.ContextFor(g.ID, other)
	ctxAlt, _ := s.ContextFor(g.ID, key)
	if strings.Contains(ctxMain.Markdown, "agencies") || strings.Contains(ctxAlt.Markdown, "Trial") {
		t.Fatal("a context mixes the two directions")
	}
}

// An alternative's save stopped after each step never leaves the chat half-moved:
// stopped before branches.json, there's no new branch and the chat is where
// it was; after it, the new branch has its point and the chat follows. The
// original branch is untouched either way.
func TestInterruptedAlternativeRecovers(t *testing.T) {
	for _, step := range []string{"node", "branches", "graph", "chats"} {
		t.Run(step, func(t *testing.T) {
			s, g, key, _, p2 := saasPoints(t)
			main := selectedBranch(t, s, g.ID)
			before := tips(t, s, g.ID)
			d := PointDelta{Base: p2.ID, Title: "Agencies", Intent: IntentAlternative, Modify: []DecisionChange{{ID: idOf(t, p2, "Audience"), Choice: "agencies"}}}
			crashAfter(t, step)
			if _, err := s.SavePoint(g.ID, key, d); !errors.Is(err, errCrash) {
				t.Fatalf("expected the crash, got %v", err)
			}
			crashAt = nil
			fresh, _ := OpenSpace(s.Dir)
			consistent(t, fresh, g.ID)
			if head(t, fresh, g.ID) != p2.ID || selectedBranch(t, fresh, g.ID).ID != main.ID {
				t.Fatal("the original direction moved")
			}
			f, _ := fresh.loadBranchFile(g.ID)
			after := tips(t, fresh, g.ID)
			if after[main.ID] != before[main.ID] {
				t.Fatal("main's tip moved")
			}
			if step == "node" {
				if len(after) != len(before) || f.Bindings[key] != main.ID {
					t.Fatalf("a crash before branches.json left a branch or a rebinding: %v, bound to %s", after, f.Bindings[key])
				}
				// The retry branches as if nothing happened.
				if r := save(t, fresh, g.ID, key, d); r.Placement != PlaceBranch {
					t.Fatalf("retry: %+v", r)
				}
				return
			}
			nb := f.Bindings[key]
			if nb == main.ID || after[nb] == "" {
				t.Fatalf("the chat wasn't moved with the new branch: bound to %s", nb)
			}
			// The chat's context is the new branch's point, and a retry
			// changes nothing.
			ctx, err := fresh.ContextFor(g.ID, key)
			if err != nil || ctx.Path[len(ctx.Path)-1].ID != after[nb] {
				t.Fatalf("context after recovery: %v", err)
			}
			d.Base = after[nb]
			if r := save(t, fresh, g.ID, key, d); r.Placement != PlaceUnchanged {
				t.Fatalf("retry: %+v", r)
			}
		})
	}
}

// An alternative never takes over a branch by name: the same one twice, or a
// name already in use, gets a distinct branch with a distinct name, and the
// existing branch keeps its tip.
func TestAlternativeBranchNamesNeverCollide(t *testing.T) {
	s, g, key, _, p2 := saasPoints(t)
	other := mustKey(t, s, g.ID, p2.ID)
	agencies := func(k string) PointDelta {
		return PointDelta{Base: p2.ID, Title: "Agencies", Intent: IntentAlternative, Modify: []DecisionChange{{ID: idOf(t, p2, "Audience"), Choice: "agencies"}}}
	}
	r1 := save(t, s, g.ID, key, agencies(key))
	before := tips(t, s, g.ID)
	r2 := save(t, s, g.ID, other, agencies(other))
	if r1.Branch == r2.Branch || r1.BranchName != "Audience: agencies" || r2.BranchName != "Audience: agencies (2)" {
		t.Fatalf("names %q (%s), %q (%s)", r1.BranchName, r1.Branch, r2.BranchName, r2.Branch)
	}
	unchangedBut(t, before, tips(t, s, g.ID), r2.Branch)

	// An asked-for name already taken, in any case, is made distinct too.
	third := mustKey(t, s, g.ID, p2.ID)
	r3 := save(t, s, g.ID, third, PointDelta{Base: p2.ID, Intent: IntentAlternative, BranchName: "AUDIENCE: AGENCIES",
		Modify: []DecisionChange{{ID: idOf(t, p2, "Price"), Choice: "$49"}}})
	if r3.Branch == r1.Branch || r3.Branch == r2.Branch || strings.EqualFold(r3.BranchName, r1.BranchName) {
		t.Fatalf("explicit name reused a branch: %+v", r3)
	}
	seen := map[string]bool{}
	for _, b := range branches(t, s, g.ID).Branches {
		if !b.Implicit {
			if seen[strings.ToLower(b.Name)] {
				t.Fatalf("two branches named %q", b.Name)
			}
			seen[strings.ToLower(b.Name)] = true
		}
	}
	consistent(t, s, g.ID)
}
