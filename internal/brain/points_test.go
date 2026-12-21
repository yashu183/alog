package brain

import (
	"bytes"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
)

// pointGraph is an empty graph with one chat, as new_graph makes it.
func pointGraph(t *testing.T) (*Space, Graph, string) {
	t.Helper()
	s := newSpace(t)
	g, err := s.NewGraph("Freelancer SaaS", "")
	if err != nil {
		t.Fatal(err)
	}
	return s, g, mustKey(t, s, g.ID, "")
}

func save(t *testing.T, s *Space, gid, key string, d PointDelta) PointResult {
	t.Helper()
	if d.Title == "" {
		d.Title = "checkpoint"
	}
	r, err := s.SavePoint(gid, key, d)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	return r
}

func dec(topic, choice string) PointDecision { return PointDecision{Topic: topic, Choice: choice} }

func idOf(t *testing.T, n Node, topic string) string {
	t.Helper()
	for _, d := range n.Decisions {
		if d.Topic == topic {
			return d.ID
		}
	}
	t.Fatalf("no decision %q in %s", topic, n.ID)
	return ""
}

func choicesOf(n Node) string {
	var out []string
	for _, d := range n.Decisions {
		out = append(out, d.Topic+"="+d.Choice)
	}
	return strings.Join(out, ", ")
}

func ptr[T any](v T) *T { return &v }

// cp1 is the first point: audience and free plan.
func cp1(t *testing.T, s *Space, gid, key string) Node {
	t.Helper()
	r := save(t, s, gid, key, PointDelta{Title: "Audience", Add: []PointDecision{
		{Topic: "Audience", Choice: "solo designers and consultants", Why: "proposals matter most to them"},
		dec("Free plan", "2 clients"),
	}, AddQuestions: []string{"Usage-based trial?"}})
	if r.Placement != PlaceFirst {
		t.Fatalf("first point placed %s", r.Placement)
	}
	return r.Node
}

// The first checkpoint is a root point holding everything decided, with ids
// alog gave, the open questions apart, and the format marker raised.
func TestFirstPoint(t *testing.T) {
	s, g, key := pointGraph(t)
	p := cp1(t, s, g.ID, key)
	if p.Kind != Point || p.Schema != PointSchema || p.Parent != "" || p.Supersedes != "" || p.Created.IsZero() {
		t.Fatalf("first point: %+v", p)
	}
	if choicesOf(p) != "Audience=solo designers and consultants, Free plan=2 clients" {
		t.Fatalf("decisions: %s", choicesOf(p))
	}
	for _, d := range p.Decisions {
		if !strings.HasPrefix(d.ID, "d") || d.By != ByUser {
			t.Fatalf("decision %+v", d)
		}
	}
	if len(p.OpenQuestions) != 1 || !strings.HasPrefix(p.OpenQuestions[0].ID, "q") {
		t.Fatalf("questions: %+v", p.OpenQuestions)
	}
	if head(t, s, g.ID) != p.ID {
		t.Fatal("the first point isn't the head")
	}
	if data, _ := os.ReadFile(s.formatPath()); strings.TrimSpace(string(data)) != "3" {
		t.Fatalf("format marker %q", data)
	}
	// A first checkpoint with nothing in it is refused.
	s2, g2, k2 := pointGraph(t)
	if _, err := s2.SavePoint(g2.ID, k2, PointDelta{Title: "empty"}); !errors.Is(err, ErrInvalidDelta) {
		t.Fatalf("empty first point: %v", err)
	}
}

// Additions only: a child of the current point, with every earlier decision
// carried over unchanged, ids and all.
func TestAdditionsMakeAChild(t *testing.T) {
	s, g, key := pointGraph(t)
	p1 := cp1(t, s, g.ID, key)
	r := save(t, s, g.ID, key, PointDelta{Base: p1.ID, Title: "Trial", Add: []PointDecision{dec("Trial", "14 days")}})
	p2 := r.Node
	if r.Placement != PlaceChild || p2.Parent != p1.ID || p2.Supersedes != "" {
		t.Fatalf("addition: %s under %s", r.Placement, p2.Parent)
	}
	if choicesOf(p2) != "Audience=solo designers and consultants, Free plan=2 clients, Trial=14 days" {
		t.Fatalf("snapshot: %s", choicesOf(p2))
	}
	for _, topic := range []string{"Audience", "Free plan"} {
		if idOf(t, p1, topic) != idOf(t, p2, topic) {
			t.Fatalf("%s changed id", topic)
		}
	}
	if len(p2.OpenQuestions) != 1 || p2.OpenQuestions[0] != p1.OpenQuestions[0] {
		t.Fatalf("questions not carried: %+v", p2.OpenQuestions)
	}
	if len(r.Changes.Added) != 1 || r.Changes.Replaces() {
		t.Fatalf("changes: %+v", r.Changes)
	}
	if head(t, s, g.ID) != p2.ID {
		t.Fatal("head")
	}
}

// A modified decision set in an earlier point: a copy of that point, as its
// child, with the change and everything saved since merged in. It supersedes
// the current point. The old points stay exactly as they were.
func TestAChangeCopiesThePointItWasSetIn(t *testing.T) {
	s, g, key := pointGraph(t)
	p1 := cp1(t, s, g.ID, key)
	p2 := save(t, s, g.ID, key, PointDelta{Base: p1.ID, Add: []PointDecision{dec("Price", "$15/month")}}).Node
	p3 := save(t, s, g.ID, key, PointDelta{Base: p2.ID, Add: []PointDecision{dec("Launch", "US first")}}).Node
	before, _ := os.ReadFile(s.nodePath(g.ID, p3.ID))

	price := idOf(t, p3, "Price")
	r := save(t, s, g.ID, key, PointDelta{Base: p3.ID, Title: "Price raised",
		Modify: []DecisionChange{{ID: price, Choice: "$29/month", Rejected: &[]string{"$15/month"}}}})
	p4 := r.Node
	if r.Placement != PlaceReplace || p4.Parent != p2.ID || p4.Supersedes != p3.ID {
		t.Fatalf("change: %s, parent %s, supersedes %s", r.Placement, p4.Parent, p4.Supersedes)
	}
	if idOf(t, p4, "Price") != price || choicesOf(p4) != "Audience=solo designers and consultants, Free plan=2 clients, Price=$29/month, Launch=US first" {
		t.Fatalf("snapshot: %s", choicesOf(p4))
	}
	if after, _ := os.ReadFile(s.nodePath(g.ID, p3.ID)); !bytes.Equal(before, after) {
		t.Fatal("the superseded point was rewritten")
	}
	if head(t, s, g.ID) != p4.ID {
		t.Fatal("head")
	}
	consistent(t, s, g.ID)
}

// A removal is a change too, and only an explicit removal drops a decision:
// one left out of the delta stays.
func TestRemovalIsExplicitAndMakesASibling(t *testing.T) {
	s, g, key := pointGraph(t)
	p1 := cp1(t, s, g.ID, key)
	r := save(t, s, g.ID, key, PointDelta{Base: p1.ID, Add: []PointDecision{dec("Launch", "US first")}})
	// A delta that mentions only the new decision drops nothing.
	if choicesOf(r.Node) != "Audience=solo designers and consultants, Free plan=2 clients, Launch=US first" {
		t.Fatalf("an unmentioned decision was dropped: %s", choicesOf(r.Node))
	}
	p2 := r.Node
	r = save(t, s, g.ID, key, PointDelta{Base: p2.ID, Remove: []string{idOf(t, p2, "Free plan")}})
	if r.Placement != PlaceReplace || r.Node.Supersedes != p2.ID || r.Node.Parent != p1.ID {
		t.Fatalf("removal: %+v", r)
	}
	if choicesOf(r.Node) != "Audience=solo designers and consultants, Launch=US first" {
		t.Fatalf("snapshot: %s", choicesOf(r.Node))
	}
}

// Additions with a change of an earlier point's decision: one copy with both.
func TestAdditionsWithAChangeAreAReplacement(t *testing.T) {
	s, g, key := pointGraph(t)
	p1 := cp1(t, s, g.ID, key)
	p2 := save(t, s, g.ID, key, PointDelta{Base: p1.ID, Add: []PointDecision{dec("Price", "$15/month")}}).Node
	r := save(t, s, g.ID, key, PointDelta{Base: p2.ID,
		Add:    []PointDecision{dec("Trial", "14 days")},
		Modify: []DecisionChange{{ID: idOf(t, p2, "Free plan"), Choice: "3 clients"}}})
	if r.Placement != PlaceReplace || r.Node.Parent != p1.ID || r.Node.Supersedes != p2.ID ||
		len(r.Changes.Added) != 1 || len(r.Changes.Modified) != 1 {
		t.Fatalf("mixed: %+v", r)
	}
	if choicesOf(r.Node) != "Audience=solo designers and consultants, Free plan=3 clients, Price=$15/month, Trial=14 days" {
		t.Fatalf("snapshot: %s", choicesOf(r.Node))
	}
}

// Nothing new is no point: an empty delta, a modify that changes nothing,
// and a decision added again just as it is.
func TestNoChangeWritesNothing(t *testing.T) {
	s, g, key := pointGraph(t)
	p1 := cp1(t, s, g.ID, key)
	nodes := func() int { ns, _ := s.Nodes(g.ID); return len(ns) }
	n := nodes()
	for name, d := range map[string]PointDelta{
		"empty":       {Base: p1.ID},
		"same modify": {Base: p1.ID, Modify: []DecisionChange{{ID: idOf(t, p1, "Free plan"), Choice: "2 clients"}}},
		"same add":    {Base: p1.ID, Add: []PointDecision{dec("free plan", "2 clients")}},
		"same q":      {Base: p1.ID, AddQuestions: []string{"usage-based trial?"}},
	} {
		r := save(t, s, g.ID, key, d)
		if r.Placement != PlaceUnchanged || r.Node.ID != p1.ID {
			t.Fatalf("%s: %+v", name, r)
		}
	}
	if nodes() != n || head(t, s, g.ID) != p1.ID {
		t.Fatal("a point was written for nothing")
	}
}

// Unknown, repeated or self-given ids refuse the whole delta: nothing of it
// is applied, and nothing is written.
func TestInvalidIDsRefuseTheWholeDelta(t *testing.T) {
	s, g, key := pointGraph(t)
	p1 := cp1(t, s, g.ID, key)
	free := idOf(t, p1, "Free plan")
	good := []PointDecision{dec("Trial", "14 days")}
	for name, d := range map[string]PointDelta{
		"unknown modify":   {Add: good, Modify: []DecisionChange{{ID: "dffffffff", Choice: "x"}}},
		"unknown remove":   {Add: good, Remove: []string{"dffffffff"}},
		"unknown question": {Add: good, ResolveQuestions: []string{"qffffffff"}},
		"question as id":   {Add: good, Remove: []string{p1.OpenQuestions[0].ID}},
		"twice":            {Add: good, Modify: []DecisionChange{{ID: free, Choice: "3 clients"}}, Remove: []string{free}},
		"own id":           {Add: []PointDecision{{ID: "d12345678", Topic: "Trial", Choice: "14 days"}}},
		"topic taken":      {Add: []PointDecision{dec("Free plan", "3 clients")}},
		"no choice":        {Add: []PointDecision{{Topic: "Trial"}}},
		"bad by":           {Add: []PointDecision{{Topic: "Trial", Choice: "x", By: "boss"}}},
		"topic clash":      {Modify: []DecisionChange{{ID: free, Topic: "Audience"}}},
	} {
		d.Base, d.Title = p1.ID, "x"
		if _, err := s.SavePoint(g.ID, key, d); !errors.Is(err, ErrInvalidDelta) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if head(t, s, g.ID) != p1.ID {
		t.Fatal("a refused delta wrote a point")
	}
	// The error names the unknown id, so Claude can correct it.
	_, err := s.SavePoint(g.ID, key, PointDelta{Base: p1.ID, Title: "x", Remove: []string{"dffffffff"}})
	if err == nil || !strings.Contains(err.Error(), "dffffffff") {
		t.Fatalf("error: %v", err)
	}
}

// Open questions are separate from decisions: they never count as one, and
// adding, rewording or resolving them makes a child, never a replacement.
func TestOpenQuestions(t *testing.T) {
	s, g, key := pointGraph(t)
	p1 := cp1(t, s, g.ID, key)
	q := p1.OpenQuestions[0].ID
	r := save(t, s, g.ID, key, PointDelta{Base: p1.ID,
		ModifyQuestions: []Question{{ID: q, Text: "Usage-based or 14-day trial?"}},
		AddQuestions:    []string{"Which payment provider?"}})
	if r.Placement != PlaceChild || len(r.Node.OpenQuestions) != 2 || r.Node.OpenQuestions[0].ID != q ||
		r.Node.OpenQuestions[0].Text != "Usage-based or 14-day trial?" || len(r.Node.Decisions) != 2 {
		t.Fatalf("questions: %+v", r)
	}
	r = save(t, s, g.ID, key, PointDelta{Base: r.Node.ID, ResolveQuestions: []string{q}, Add: []PointDecision{dec("Trial", "14 days")}})
	if r.Placement != PlaceChild || len(r.Node.OpenQuestions) != 1 || len(r.Node.Decisions) != 3 {
		t.Fatalf("resolve: %+v", r)
	}
	if _, err := s.SavePoint(g.ID, key, PointDelta{Base: r.Node.ID, Title: "x", ModifyQuestions: []Question{{ID: r.Node.OpenQuestions[0].ID}}}); !errors.Is(err, ErrInvalidDelta) {
		t.Fatalf("emptying a question: %v", err)
	}
	ctx, _ := s.ContextFor(g.ID, key)
	if !strings.Contains(ctx.Markdown, "Open questions (not decisions):") || !strings.Contains(ctx.Markdown, "`"+r.Node.OpenQuestions[0].ID+"`") {
		t.Fatalf("context:\n%s", ctx.Markdown)
	}
}

// Changing the first point makes a new root that supersedes it.
// A change of a decision set in the current point needs no copy: the new
// point follows it, holding the change. That includes the first point.
func TestAChangeOfTheCurrentPointFollowsIt(t *testing.T) {
	s, g, key := pointGraph(t)
	p1 := cp1(t, s, g.ID, key)
	r := save(t, s, g.ID, key, PointDelta{Base: p1.ID, Modify: []DecisionChange{{ID: idOf(t, p1, "Free plan"), Choice: "none"}}})
	if r.Placement != PlaceChild || r.Node.Parent != p1.ID || r.Node.Supersedes != "" || !strings.Contains(choicesOf(r.Node), "Free plan=none") {
		t.Fatalf("change of the root's decision: %+v", r)
	}
	if head(t, s, g.ID) != r.Node.ID {
		t.Fatal("head")
	}
	path, _ := s.ActivePath(g.ID)
	if len(path) != 2 || path[1].ID != r.Node.ID {
		t.Fatalf("active path: %+v", path)
	}
	consistent(t, s, g.ID)
	if r := save(t, s, g.ID, key, PointDelta{Base: r.Node.ID, Add: []PointDecision{dec("Trial", "none")}}); r.Node.Parent != path[1].ID {
		t.Fatalf("next: %+v", r)
	}
}

// Points are only written by checkpoints, and never edited.
func TestPointsAreImmutable(t *testing.T) {
	s, g, key := pointGraph(t)
	p1 := cp1(t, s, g.ID, key)
	if _, err := s.Edit(g.ID, p1.ID, func(n *Node) { n.Title = "changed" }); !errors.Is(err, ErrPointImmutable) {
		t.Fatalf("edit: %v", err)
	}
	if _, err := s.Add(g.ID, Node{Parent: p1.ID, Kind: Point, Title: "fake"}); !errors.Is(err, ErrPointOnly) {
		t.Fatalf("add: %v", err)
	}
	if _, err := s.AddAs(g.ID, key, Node{Kind: Point, Title: "fake"}); !errors.Is(err, ErrPointOnly) {
		t.Fatalf("add as: %v", err)
	}
}

// A delta against an older point is stale, unless it changes nothing against
// the current one: a retried save that already happened isn't saved twice.
func TestStaleAndRetriedCheckpoints(t *testing.T) {
	s, g, key := pointGraph(t)
	p1 := cp1(t, s, g.ID, key)
	d := PointDelta{Base: p1.ID, Title: "Trial", Add: []PointDecision{dec("Trial", "14 days")}}
	p2 := save(t, s, g.ID, key, d).Node
	if r := save(t, s, g.ID, key, d); r.Placement != PlaceUnchanged || r.Node.ID != p2.ID {
		t.Fatalf("retry: %+v", r)
	}
	_, err := s.SavePoint(g.ID, key, PointDelta{Base: p1.ID, Title: "x", Add: []PointDecision{dec("Launch", "US")}})
	var stale *PointStaleError
	if !errors.As(err, &stale) || stale.Current != p2.ID || !errors.Is(err, ErrStale) {
		t.Fatalf("stale: %v", err)
	}
}

// Context shows the latest point in full, with the ids a checkpoint names;
// earlier points on the path only point to it.
func TestContextShowsTheCurrentPoint(t *testing.T) {
	s, g, key := pointGraph(t)
	p1 := cp1(t, s, g.ID, key)
	p2 := save(t, s, g.ID, key, PointDelta{Base: p1.ID, Add: []PointDecision{{Topic: "Price", Choice: "$15/month", Why: "cheap to start", Rejected: []string{"$29"}}}}).Node
	ctx, err := s.ContextFor(g.ID, key)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"**Current point:** " + p2.ID,
		"`" + idOf(t, p2, "Price") + "` **Price:** $15/month (decided by the user)",
		"Why: cheap to start", "Rejected: $29",
		"Its decisions are carried into point #2, the latest.",
	} {
		if !strings.Contains(ctx.Markdown, want) {
			t.Errorf("context lacks %q:\n%s", want, ctx.Markdown)
		}
	}
}

// ---------------------------------------------------------------------------
// Branches

// pointsOnBranches is a recorded graph: main selected with CP1 → CP2, and a
// live branch explored from CP1 with its own chat.
func pointsOnBranches(t *testing.T) (s *Space, g Graph, main, live string, kMain, kLive string, p1, p2 Node) {
	t.Helper()
	s, g, kMain = pointGraph(t)
	p1 = cp1(t, s, g.ID, kMain)
	p2 = save(t, s, g.ID, kMain, PointDelta{Base: p1.ID, Add: []PointDecision{dec("Price", "$15/month")}}).Node
	live, kLive = explore(t, s, g.ID, p1.ID, "agencies")
	info := branches(t, s, g.ID)
	for _, b := range info.Branches {
		if b.Status == Selected {
			main = b.ID
		}
	}
	return
}

// The selected branch moves the head; a live branch moves only its own tip,
// even when it replaces its point. No other branch changes.
func TestPointsStayOnTheirBranch(t *testing.T) {
	s, g, main, live, kMain, kLive, p1, p2 := pointsOnBranches(t)
	before := tips(t, s, g.ID)

	r := save(t, s, g.ID, kLive, PointDelta{Base: p1.ID, Add: []PointDecision{dec("Seats", "$12/seat")}})
	if r.Branch != live || r.Placement != PlaceChild || r.Node.Parent != p1.ID || head(t, s, g.ID) != p2.ID {
		t.Fatalf("live child: %+v, head %s", r, head(t, s, g.ID))
	}
	r2 := save(t, s, g.ID, kLive, PointDelta{Base: r.Node.ID, Modify: []DecisionChange{{ID: idOf(t, r.Node, "Free plan"), Choice: "3 clients"}}})
	if r2.Placement != PlaceReplace || r2.Node.Parent != p1.ID || r2.Node.Supersedes != r.Node.ID || head(t, s, g.ID) != p2.ID {
		t.Fatalf("live replacement: %+v", r2)
	}
	unchangedBut(t, before, tips(t, s, g.ID), live)
	if tipOf(t, s, g.ID, live) != r2.Node.ID {
		t.Fatal("the live branch's tip")
	}
	// main's decisions never reach the live branch, and the reverse.
	if strings.Contains(choicesOf(r2.Node), "Price") {
		t.Fatalf("main's decision on the live branch: %s", choicesOf(r2.Node))
	}
	r3 := save(t, s, g.ID, kMain, PointDelta{Base: p2.ID, Modify: []DecisionChange{{ID: idOf(t, p2, "Price"), Choice: "$29/month"}}})
	if r3.Branch != main || head(t, s, g.ID) != r3.Node.ID || strings.Contains(choicesOf(r3.Node), "Seats") {
		t.Fatalf("main: %+v", r3)
	}
	if tipOf(t, s, g.ID, live) != r2.Node.ID {
		t.Fatal("main's save moved the live branch")
	}
	consistent(t, s, g.ID)
}

// Parked or abandoned: refused with the branch's status, nothing written,
// and the branch isn't resumed. Retired and unknown chats are refused too.
func TestClosedBranchesRefusePoints(t *testing.T) {
	s, g, _, live, kMain, kLive, p1, _ := pointsOnBranches(t)
	for _, op := range []func() error{
		func() error { _, err := s.ParkBranch(g.ID, live, "later"); return err },
		func() error { _, err := s.AbandonBranch(g.ID, live, "no"); return err },
	} {
		if err := op(); err != nil {
			t.Fatal(err)
		}
		_, err := s.SavePoint(g.ID, kLive, PointDelta{Base: p1.ID, Title: "x", Add: []PointDecision{dec("Seats", "$12")}})
		var closed *ClosedError
		if !errors.As(err, &closed) {
			t.Fatalf("closed branch: %v", err)
		}
		if tipOf(t, s, g.ID, live) != p1.ID {
			t.Fatal("a closed branch took a point")
		}
	}
	for _, b := range branches(t, s, g.ID).Branches {
		if b.ID == live && b.Status != Abandoned {
			t.Fatalf("status %s", b.Status)
		}
	}
	if _, err := s.SavePoint(g.ID, "akffffffffffffffff", PointDelta{Title: "x"}); !errors.Is(err, ErrNoKey) {
		t.Fatalf("unknown key: %v", err)
	}
	// branch_from retires the chat it leaves.
	if _, _, err := s.BranchFrom(g.ID, kMain, p1.ID, "t"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SavePoint(g.ID, kMain, PointDelta{Title: "x", Add: []PointDecision{dec("Seats", "$12")}}); !errors.Is(err, ErrRetired) {
		t.Fatalf("retired: %v", err)
	}
}

// A chat with no binding (from before branch records) saves only while it is
// at the selected tip; a binding pointing at a missing branch is refused.
func TestPointBindings(t *testing.T) {
	s, g, main, _, kMain, _, _, p2 := pointsOnBranches(t)
	// An unbound chat at the head.
	f, _ := s.loadBranchFile(g.ID)
	delete(f.Bindings, kMain)
	if err := s.saveBranchFile(g.ID, f); err != nil {
		t.Fatal(err)
	}
	r := save(t, s, g.ID, kMain, PointDelta{Base: p2.ID, Add: []PointDecision{dec("Trial", "none")}})
	if r.Branch != main {
		t.Fatalf("unbound chat saved on %s", r.Branch)
	}
	if f, _ := s.loadBranchFile(g.ID); f.Bindings[kMain] != main {
		t.Fatal("the chat wasn't bound to the branch it saved on")
	}
	// A binding to a branch that doesn't exist.
	f, _ = s.loadBranchFile(g.ID)
	f.Bindings[kMain] = "bgone"
	if err := s.saveBranchFile(g.ID, f); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SavePoint(g.ID, kMain, PointDelta{Base: r.Node.ID, Title: "x", Add: []PointDecision{dec("Launch", "US")}}); !errors.Is(err, ErrBranchGone) {
		t.Fatalf("missing branch: %v", err)
	}
}

// Points in a graph that has nodes but no branch records yet: its branches
// are recorded, and the point goes on the head's branch.
func TestPointsOnAGraphWithoutRecords(t *testing.T) {
	s := newSpace(t)
	g, _ := s.NewGraph("old", "")
	a := add(t, s, g.ID, "", "A")
	k := mustKey(t, s, g.ID, a.ID)
	r := save(t, s, g.ID, k, PointDelta{Add: []PointDecision{dec("Audience", "agencies")}})
	if r.Placement != PlaceFirst || r.Node.Parent != a.ID || r.Branch == "" || head(t, s, g.ID) != r.Node.ID {
		t.Fatalf("first point after old nodes: %+v", r)
	}
	consistent(t, s, g.ID)
}

// Two saves against the same point at once: exactly one is written, the other
// is told the chat moved on (or that nothing is new). Never two points.
func TestConcurrentCheckpoints(t *testing.T) {
	s, g, key := pointGraph(t)
	p1 := cp1(t, s, g.ID, key)
	var wg sync.WaitGroup
	results := make([]error, 8)
	placed := make([]Placement, 8)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sp, _ := OpenSpace(s.Dir)
			r, err := sp.SavePoint(g.ID, key, PointDelta{Base: p1.ID, Title: "x", Add: []PointDecision{dec("Trial", "14 days")}})
			results[i], placed[i] = err, r.Placement
		}(i)
	}
	wg.Wait()
	written := 0
	for i, err := range results {
		switch {
		case err == nil && placed[i] == PlaceChild:
			written++
		case err == nil && placed[i] == PlaceUnchanged:
		default:
			t.Errorf("save %d: %v (%s)", i, err, placed[i])
		}
	}
	nodes, _ := s.Nodes(g.ID)
	if written != 1 || len(nodes) != 2 {
		t.Fatalf("%d written, %d nodes", written, len(nodes))
	}
}

// A save stopped after each step leaves a consistent graph, the other
// branch untouched, and the chat able to save again: the interrupted point
// is either kept (its branch moved) or simply not there.
func TestInterruptedPointSavesRecover(t *testing.T) {
	for _, step := range []string{"node", "branches", "graph", "chats"} {
		t.Run(step, func(t *testing.T) {
			s, g, _, live, _, kLive, p1, p2 := pointsOnBranches(t)
			r := save(t, s, g.ID, kLive, PointDelta{Base: p1.ID, Add: []PointDecision{dec("Seats", "$12/seat")}})
			before := tips(t, s, g.ID)
			crashAfter(t, step)
			_, err := s.SavePoint(g.ID, kLive, PointDelta{Base: r.Node.ID, Title: "x",
				Modify: []DecisionChange{{ID: idOf(t, r.Node, "Free plan"), Choice: "3 clients"}}})
			if !errors.Is(err, errCrash) {
				t.Fatalf("expected the crash, got %v", err)
			}
			crashAt = nil
			fresh, _ := OpenSpace(s.Dir)
			consistent(t, fresh, g.ID)
			if head(t, fresh, g.ID) != p2.ID {
				t.Fatal("the head moved")
			}
			unchangedBut(t, before, tips(t, fresh, g.ID), live)
			// The retry either finds the change already saved, or saves it.
			ctx, err := fresh.ContextFor(g.ID, kLive)
			if err != nil {
				t.Fatal(err)
			}
			cur := ctx.Path[len(ctx.Path)-1]
			r2 := save(t, fresh, g.ID, kLive, PointDelta{Base: cur.ID, Modify: []DecisionChange{{ID: idOf(t, cur, "Free plan"), Choice: "3 clients"}}})
			if step == "node" {
				if r2.Placement != PlaceReplace || r2.Node.Supersedes != r.Node.ID {
					t.Fatalf("retry after a lost write: %+v", r2)
				}
			} else if r2.Placement != PlaceUnchanged {
				t.Fatalf("retry after a kept write: %+v", r2)
			}
			if tip := tipOf(t, fresh, g.ID, live); tip != r2.Node.ID {
				t.Fatalf("live tip %s, want %s", tip, r2.Node.ID)
			}
			consistent(t, fresh, g.ID)
		})
	}
}

// A change keeps the fields it doesn't name, and the Rejected list changes
// only when set.
func TestModifyKeepsWhatItDoesntName(t *testing.T) {
	s, g, key := pointGraph(t)
	p1 := cp1(t, s, g.ID, key)
	aud := idOf(t, p1, "Audience")
	r := save(t, s, g.ID, key, PointDelta{Base: p1.ID, Modify: []DecisionChange{{ID: aud, Choice: "agencies of 5-50"}}})
	var d PointDecision
	for _, x := range r.Node.Decisions {
		if x.ID == aud {
			d = x
		}
	}
	if d.Why != "proposals matter most to them" || d.Choice != "agencies of 5-50" {
		t.Fatalf("modified: %+v", d)
	}
	r = save(t, s, g.ID, key, PointDelta{Base: r.Node.ID, Modify: []DecisionChange{{ID: aud, Rejected: ptr([]string{"enterprises"})}}})
	for _, x := range r.Node.Decisions {
		if x.ID == aud && (len(x.Rejected) != 1 || x.Choice != "agencies of 5-50") {
			t.Fatalf("rejected: %+v", x)
		}
	}
}

// The user's sketch: 1 (audience, price, free plan, 2 questions) → add
// clients → add trial, then the price from 1 changes. The new point is a
// copy of 1, under 1, with the new price and both later points merged in. The
// merged line is history, not a branch: the graph still has one.
func TestAChangeMergesEverythingSinceTheOrigin(t *testing.T) {
	s, g, key := pointGraph(t)
	p1 := save(t, s, g.ID, key, PointDelta{Title: "1", Add: []PointDecision{
		dec("Audience", "solo freelancers"), dec("Price", "$15/month"), dec("Free plan", "2 clients"),
	}, AddQuestions: []string{"Annual billing?", "Which countries?"}}).Node
	a := save(t, s, g.ID, key, PointDelta{Base: p1.ID, Title: "add clients", Add: []PointDecision{dec("Clients", "unlimited on paid")}}).Node
	b := save(t, s, g.ID, key, PointDelta{Base: a.ID, Title: "add trial", Add: []PointDecision{dec("Trial", "14 days")}}).Node
	r := save(t, s, g.ID, key, PointDelta{Base: b.ID, Title: "1 copied", Modify: []DecisionChange{{ID: idOf(t, b, "Price"), Choice: "$29/month"}}})
	if r.Placement != PlaceReplace || r.Node.Parent != p1.ID || r.Node.Supersedes != b.ID {
		t.Fatalf("copy: %+v", r)
	}
	want := "Audience=solo freelancers, Price=$29/month, Free plan=2 clients, Clients=unlimited on paid, Trial=14 days"
	if choicesOf(r.Node) != want || len(r.Node.OpenQuestions) != 2 {
		t.Fatalf("copy holds %s, %d questions", choicesOf(r.Node), len(r.Node.OpenQuestions))
	}
	info := branches(t, s, g.ID)
	if len(info.Branches) != 1 || info.Branches[0].Tip != r.Node.ID || info.Branches[0].Status != Selected {
		t.Fatalf("branches: %+v", info.Branches)
	}
	// The next checkpoint continues from the copy.
	if n := save(t, s, g.ID, key, PointDelta{Base: r.Node.ID, Add: []PointDecision{dec("Launch", "US")}}); n.Node.Parent != r.Node.ID {
		t.Fatalf("next: %+v", n)
	}
	consistent(t, s, g.ID)
}

// The demo's checkpoints, with no clicks in the web view: the audience
// change is a change like any other (a copy, merging everything since), and
// only the flat price, kept as an alternative, starts a branch. The merged
// points add none, whether the graph's branches were recorded before or after.
func TestTheDemoHasTwoBranches(t *testing.T) {
	s, g, key := pointGraph(t)
	p1 := save(t, s, g.ID, key, PointDelta{Title: "Proposal", Add: []PointDecision{
		dec("Audience", "solo freelancers"), dec("Price", "$15/month"), dec("Free plan", "2 clients"),
	}}).Node
	trial := save(t, s, g.ID, key, PointDelta{Base: p1.ID, Add: []PointDecision{dec("Trial", "14 days")}}).Node
	raise := save(t, s, g.ID, key, PointDelta{Base: trial.ID, Modify: []DecisionChange{{ID: idOf(t, trial, "Price"), Choice: "$29/month"}}}).Node
	annual := save(t, s, g.ID, key, PointDelta{Base: raise.ID, Add: []PointDecision{dec("Billing", "annual 20% off")}}).Node
	agencies := save(t, s, g.ID, key, PointDelta{Base: annual.ID, Modify: []DecisionChange{{ID: idOf(t, annual, "Audience"), Choice: "small agencies"}}})
	if agencies.Placement != PlaceReplace || agencies.Node.Parent != p1.ID || agencies.Node.Supersedes != annual.ID {
		t.Fatalf("agencies: %+v", agencies)
	}
	seats := save(t, s, g.ID, key, PointDelta{Base: agencies.Node.ID, Add: []PointDecision{dec("Seats", "$12")}}).Node
	flat := save(t, s, g.ID, key, PointDelta{Base: seats.ID, Intent: IntentAlternative, Modify: []DecisionChange{{ID: idOf(t, seats, "Price"), Choice: "$49 flat"}}})
	if flat.Placement != PlaceBranch || flat.Node.Parent != seats.ID {
		t.Fatalf("flat: %+v", flat)
	}
	info := branches(t, s, g.ID)
	var tips []string
	for _, b := range info.Branches {
		tips = append(tips, b.Tip)
	}
	if len(info.Branches) != 2 || !slices.Contains(tips, seats.ID) || !slices.Contains(tips, flat.Node.ID) {
		t.Fatalf("%d branches: %+v", len(info.Branches), info.Branches)
	}
}

// Plain checkpoints (ideas) after a point don't break the line of decisions:
// the next point carries the point's decisions and follows the last idea.
func TestAPointAfterPlainCheckpointsCarriesDecisions(t *testing.T) {
	s, g, key := pointGraph(t)
	p := cp1(t, s, g.ID, key)
	idea, err := s.AddAs(g.ID, key, Node{Kind: Idea, Title: "A plain checkpoint", Summary: "saved by an older alog"})
	if err != nil {
		t.Fatal(err)
	}
	r := save(t, s, g.ID, key, PointDelta{Base: idea.ID, Title: "Price", Add: []PointDecision{dec("Price", "$15/month")}})
	if r.Placement != PlaceChild || r.Node.Parent != idea.ID {
		t.Fatalf("placed %s under %s, want a child of the idea %s", r.Placement, r.Node.Parent, idea.ID)
	}
	if got := choicesOf(r.Node); got != "Audience=solo designers and consultants, Free plan=2 clients, Price=$15/month" {
		t.Fatalf("decisions: %s (carried from %s)", got, p.ID)
	}
	// The current point's id is still accepted as the base.
	idea2, err := s.AddAs(g.ID, key, Node{Kind: Idea, Title: "Another", Summary: "x"})
	if err != nil {
		t.Fatal(err)
	}
	r = save(t, s, g.ID, key, PointDelta{Base: r.Node.ID, Title: "Stack", Add: []PointDecision{dec("Stack", "Go")}})
	if r.Node.Parent != idea2.ID || len(r.Node.Decisions) != 4 {
		t.Fatalf("second: parent %s, %d decisions", r.Node.Parent, len(r.Node.Decisions))
	}
}
