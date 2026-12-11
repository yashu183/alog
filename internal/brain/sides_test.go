package brain

import (
	"errors"
	"strings"
	"testing"
)

// A .NET multi-tenant chat where the user stops to learn about vertical
// slicing and asks to save it: an aside beside the current point. Nothing
// moves, it isn't a branch, and the next checkpoint continues the line.
func TestAnAsideStandsBesideTheLine(t *testing.T) {
	s, g, key := pointGraph(t)
	p1 := save(t, s, g.ID, key, PointDelta{Title: "Tenancy", Add: []PointDecision{dec("Tenancy", "database per tenant")}}).Node
	before := tips(t, s, g.ID)

	r := save(t, s, g.ID, key, PointDelta{Base: p1.ID, Intent: IntentAside, Title: "Vertical slicing",
		Summary: "Organising code by feature instead of by layer."})
	if r.Placement != PlaceAside || r.Node.Kind != Aside || r.Node.Parent != p1.ID || len(r.Node.Decisions) != 0 {
		t.Fatalf("aside: %+v", r)
	}
	if head(t, s, g.ID) != p1.ID || len(tips(t, s, g.ID)) != len(before) {
		t.Fatal("an aside moved the head or added a branch")
	}
	ctx, _ := s.ContextFor(g.ID, key)
	if !strings.Contains(ctx.Markdown, "Side topics saved here") || !strings.Contains(ctx.Markdown, "Vertical slicing: Organising code by feature") {
		t.Fatalf("context:\n%s", ctx.Markdown)
	}
	next := save(t, s, g.ID, key, PointDelta{Base: p1.ID, Add: []PointDecision{dec("Auth", "per-tenant Entra ID")}})
	if next.Placement != PlaceChild || next.Node.Parent != p1.ID {
		t.Fatalf("next checkpoint: %+v", next)
	}
	// Further on, the aside is no longer at the current point.
	if ctx, _ = s.ContextFor(g.ID, key); strings.Contains(ctx.Markdown, "Side topics") {
		t.Fatal("an earlier point's aside is in the context")
	}
	if info := consistent(t, s, g.ID); len(info.Branches) != 1 {
		t.Fatalf("branches: %+v", info.Branches)
	}

	// An aside holds no decisions, needs a summary, and is never edited.
	for _, d := range []PointDelta{
		{Base: next.Node.ID, Intent: IntentAside, Title: "x", Summary: "y", Add: []PointDecision{dec("A", "b")}},
		{Base: next.Node.ID, Intent: IntentAside, Title: "x"},
	} {
		if _, err := s.SavePoint(g.ID, key, d); !errors.Is(err, ErrInvalidDelta) {
			t.Fatalf("aside %+v: %v", d, err)
		}
	}
	if _, err := s.Edit(g.ID, r.Node.ID, func(n *Node) { n.Title = "changed" }); !errors.Is(err, ErrPointImmutable) {
		t.Fatalf("edit an aside: %v", err)
	}
	if _, err := s.Add(g.ID, Node{Kind: Aside, Parent: next.Node.ID, Title: "x"}); !errors.Is(err, ErrPointOnly) {
		t.Fatalf("add an aside: %v", err)
	}
}

// Claude suggests Stripe or Paddle: two option points beside the current
// point, Claude's proposals, nothing moves and no branch. Picking Paddle
// moves the chat and its branch onto it; Stripe stays as an option not taken.
func TestOptionsThenAPick(t *testing.T) {
	s, g, key, _, p2 := saasPoints(t)
	before := tips(t, s, g.ID)
	r := save(t, s, g.ID, key, PointDelta{Base: p2.ID, Options: []PointOption{
		{Title: "Stripe", Summary: "Best API", Add: []PointDecision{dec("Payments", "Stripe")}},
		{Title: "Paddle", Summary: "Handles VAT", Add: []PointDecision{dec("Payments", "Paddle")}, Modify: []DecisionChange{{ID: idOf(t, p2, "Price"), Choice: "$19/month"}}},
	}})
	if r.Placement != PlaceOptions || len(r.Options) != 2 || r.Node.ID != p2.ID {
		t.Fatalf("options: %+v", r)
	}
	stripe, paddle := r.Options[0], r.Options[1]
	for _, o := range r.Options {
		if !o.Option || o.Parent != p2.ID || o.Kind != Point || len(o.Decisions) != len(p2.Decisions)+1 {
			t.Fatalf("option: %+v", o)
		}
	}
	for _, d := range paddle.Decisions {
		if d.Topic == "Payments" && d.By != ByAgent || d.Topic == "Price" && (d.By != ByAgent || d.Choice != "$19/month") {
			t.Fatalf("paddle decision: %+v", d)
		}
	}
	if head(t, s, g.ID) != p2.ID || len(tips(t, s, g.ID)) != len(before) {
		t.Fatal("options moved the head or added a branch")
	}
	ctx, _ := s.ContextFor(g.ID, key)
	for _, want := range []string{"not picked yet", "`" + paddle.ID + "` **Paddle**: Handles VAT", "adds **Payments:** Paddle", "changes **Price:** $15/month → $19/month"} {
		if !strings.Contains(ctx.Markdown, want) {
			t.Fatalf("context lacks %q:\n%s", want, ctx.Markdown)
		}
	}

	// Picking one, with the user's confirmation of its decisions.
	main := selectedBranch(t, s, g.ID)
	pk := save(t, s, g.ID, key, PointDelta{Base: p2.ID, Pick: paddle.ID})
	if pk.Placement != PlacePicked || pk.Node.ID != paddle.ID || pk.Branch != main.ID {
		t.Fatalf("pick: %+v", pk)
	}
	if head(t, s, g.ID) != paddle.ID || tips(t, s, g.ID)[main.ID] != paddle.ID {
		t.Fatal("the pick didn't move the branch and the head")
	}
	ctx, _ = s.ContextFor(g.ID, key)
	if !strings.Contains(ctx.Markdown, "**Current point:** "+paddle.ID) || strings.Contains(ctx.Markdown, "not picked yet") {
		t.Fatalf("context after the pick:\n%s", ctx.Markdown)
	}
	next := save(t, s, g.ID, key, PointDelta{Base: paddle.ID, Add: []PointDecision{dec("Invoices", "Paddle's")}})
	if next.Node.Parent != paddle.ID {
		t.Fatalf("after the pick: %+v", next)
	}
	if info := consistent(t, s, g.ID); len(info.Branches) != 1 {
		t.Fatalf("Stripe became a branch: %+v", info.Branches)
	}
	_ = stripe
}

// A pick can carry changes: they apply after the option, in the same save.
// Only an option at the current point can be picked, and options are sent
// alone, two or more, each changing something.
func TestPickWithChangesAndRefusals(t *testing.T) {
	s, g, key, _, p2 := saasPoints(t)
	opts := save(t, s, g.ID, key, PointDelta{Base: p2.ID, Options: []PointOption{
		{Title: "Monthly", Add: []PointDecision{dec("Billing", "monthly")}},
		{Title: "Annual", Add: []PointDecision{dec("Billing", "annual")}},
	}}).Options
	r := save(t, s, g.ID, key, PointDelta{Base: p2.ID, Pick: opts[1].ID, Title: "Annual, confirmed",
		Modify: []DecisionChange{{ID: idOf(t, opts[1], "Billing"), By: ByUser}}})
	if r.Placement != PlaceChild || r.Picked == nil || r.Picked.ID != opts[1].ID || r.Node.Parent != opts[1].ID {
		t.Fatalf("pick with changes: %+v", r)
	}
	if head(t, s, g.ID) != r.Node.ID {
		t.Fatal("head")
	}

	cur := r.Node
	bad := []PointDelta{
		{Base: cur.ID, Pick: opts[0].ID}, // not at the current point any more
		{Base: cur.ID, Pick: p2.ID},      // not an option
		{Base: cur.ID, Options: []PointOption{{Title: "one", Add: []PointDecision{dec("X", "y")}}}},
		{Base: cur.ID, Options: []PointOption{{Title: "a", Add: []PointDecision{dec("X", "y")}}, {Title: "b"}}},
		{Base: cur.ID, Add: []PointDecision{dec("Z", "z")}, Options: []PointOption{{Title: "a", Add: []PointDecision{dec("X", "y")}}, {Title: "b", Add: []PointDecision{dec("X", "z")}}}},
	}
	for i, d := range bad {
		if _, err := s.SavePoint(g.ID, key, d); !errors.Is(err, ErrInvalidDelta) {
			t.Fatalf("bad %d: %v", i, err)
		}
	}
	// Options against a point the chat has moved on from are stale.
	if _, err := s.SavePoint(g.ID, key, PointDelta{Base: p2.ID, Options: []PointOption{{Title: "a", Add: []PointDecision{dec("X", "y")}}, {Title: "b", Add: []PointDecision{dec("X", "z")}}}}); !errors.Is(err, ErrStale) {
		t.Fatalf("stale options: %v", err)
	}
	consistent(t, s, g.ID)
}
