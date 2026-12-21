package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"alog/internal/brain"
)

// pointGraph builds, through checkpoints:
//
//	first ─┬─ trial (merged into raise)
//	       ├─ raise ── annual (merged into agencies)
//	       └─ agencies ── seats (selected) ── flat (an alternative, its own branch)
type pointGraph struct {
	sp                                                 *brain.Space
	g                                                  brain.Graph
	first, trial, raise, annual, agencies, seats, flat brain.Node
	audience, price, billingQ                          string
}

func buildPointGraph(t *testing.T, home string) pointGraph {
	t.Helper()
	sp, err := brain.NewSpace(home, "ideas")
	if err != nil {
		t.Fatal(err)
	}
	g, _ := sp.NewGraph("saas", "")
	key, err := sp.IssueKey(g.ID, "", "test")
	if err != nil {
		t.Fatal(err)
	}
	var pg pointGraph
	pg.sp, pg.g = sp, g
	save := func(d brain.PointDelta, want brain.Placement) brain.Node {
		t.Helper()
		r, err := sp.SavePoint(g.ID, key, d)
		if err != nil || r.Placement != want {
			t.Fatalf("save %q: %v %v", d.Title, r.Placement, err)
		}
		return r.Node
	}
	pg.first = save(brain.PointDelta{Title: "Freelancers", Add: []brain.PointDecision{
		{Topic: "Audience", Choice: "Solo freelancers"},
		{Topic: "Price", Choice: "$15/month"},
		{Topic: "Free plan", Choice: "2 clients"},
	}, AddQuestions: []string{"Annual billing?", "Which countries?"}}, brain.PlaceFirst)
	for _, d := range pg.first.Decisions {
		switch d.Topic {
		case "Audience":
			pg.audience = d.ID
		case "Price":
			pg.price = d.ID
		}
	}
	pg.billingQ = pg.first.OpenQuestions[0].ID
	pg.trial = save(brain.PointDelta{Base: pg.first.ID, Title: "Trial", Add: []brain.PointDecision{{Topic: "Trial", Choice: "14 days"}}}, brain.PlaceChild)
	pg.raise = save(brain.PointDelta{Base: pg.trial.ID, Title: "Raise", Modify: []brain.DecisionChange{{ID: pg.price, Choice: "$29/month"}}}, brain.PlaceReplace)
	pg.annual = save(brain.PointDelta{Base: pg.raise.ID, Title: "Annual", Add: []brain.PointDecision{{Topic: "Billing", Choice: "Annual at 20% off"}},
		ResolveQuestions: []string{pg.billingQ}}, brain.PlaceChild)
	pg.agencies = save(brain.PointDelta{Base: pg.annual.ID, Title: "Agencies", Modify: []brain.DecisionChange{{ID: pg.audience, Choice: "Small agencies"}}}, brain.PlaceReplace)
	pg.seats = save(brain.PointDelta{Base: pg.agencies.ID, Title: "Seats", Add: []brain.PointDecision{{Topic: "Seats", Choice: "$12 a seat"}}}, brain.PlaceChild)
	pg.flat = save(brain.PointDelta{Base: pg.seats.ID, Title: "Flat", Modify: []brain.DecisionChange{{ID: pg.price, Choice: "$49 flat"}},
		Intent: brain.IntentAlternative}, brain.PlaceBranch)
	return pg
}

// pointOf is the node API's point view of id.
func pointOf(t *testing.T, h http.Handler, host string, pg pointGraph, id string) pointView {
	t.Helper()
	rec, _ := get(t, h, host, "/api/node/ideas/"+pg.g.ID+"/"+id)
	if rec.Code != 200 {
		t.Fatalf("node %s: %d %s", id, rec.Code, rec.Body)
	}
	var out struct {
		Point *pointView `json:"point"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Point == nil {
		t.Fatalf("node %s: no point view: %v %s", id, err, rec.Body)
	}
	return *out.Point
}

func changeOf(v pointView, topic string) decisionView {
	for _, d := range v.Decisions {
		if d.Topic == topic {
			return d
		}
	}
	return decisionView{}
}

func TestPointViews(t *testing.T) {
	s, h, host := graphServer(t)
	pg := buildPointGraph(t, s.Home)

	t.Run("first", func(t *testing.T) {
		v := pointOf(t, h, host, pg, pg.first.ID)
		if v.Relation != relFirst || v.Previous != nil || len(v.Decisions) != 3 || len(v.Questions) != 2 {
			t.Fatalf("%+v", v)
		}
		for _, d := range v.Decisions {
			if d.Change != "new" || d.History != nil {
				t.Fatalf("first point decision %+v", d)
			}
		}
	})

	t.Run("a merged point is history and names its copy", func(t *testing.T) {
		v := pointOf(t, h, host, pg, pg.trial.ID)
		if v.Relation != relChild || v.Previous.ID != pg.first.ID || len(v.ReplacedBy) != 1 || v.ReplacedBy[0].ID != pg.raise.ID {
			t.Fatalf("%+v", v)
		}
		if changeOf(v, "Trial").Change != "new" || changeOf(v, "Price").Change != "same" {
			t.Fatalf("changes: %+v", v.Decisions)
		}
	})

	t.Run("a copy compares with the point it merges", func(t *testing.T) {
		v := pointOf(t, h, host, pg, pg.raise.ID)
		if v.Relation != relReplace || v.Previous.ID != pg.trial.ID || len(v.ReplacedBy) != 1 || v.ReplacedBy[0].ID != pg.agencies.ID {
			t.Fatalf("%+v", v)
		}
		if v.CopyOf == nil || v.CopyOf.ID != pg.first.ID || len(v.Merged) != 1 || v.Merged[0].ID != pg.trial.ID {
			t.Fatalf("copy of %+v, merged %+v", v.CopyOf, v.Merged)
		}
		p := changeOf(v, "Price")
		if p.Change != "changed" || p.Was == nil || p.Was.Choice != "$15/month" || p.Choice != "$29/month" {
			t.Fatalf("price: %+v", p)
		}
		if len(p.History) != 2 || p.History[0].Choice != "$15/month" || p.History[0].Point.ID != pg.first.ID || p.History[1].Point.ID != pg.raise.ID {
			t.Fatalf("history: %+v", p.History)
		}
		if changeOf(v, "Trial").Change != "same" {
			t.Fatalf("trial carried over: %+v", changeOf(v, "Trial"))
		}
	})

	t.Run("resolved questions", func(t *testing.T) {
		v := pointOf(t, h, host, pg, pg.annual.ID)
		if v.Relation != relChild || len(v.Resolved) != 1 || v.Resolved[0].ID != pg.billingQ || len(v.Questions) != 1 || v.Questions[0].Change != "same" {
			t.Fatalf("%+v", v)
		}
		if len(v.ReplacedBy) != 1 || v.ReplacedBy[0].ID != pg.agencies.ID {
			t.Fatalf("merged into: %+v", v.ReplacedBy)
		}
	})

	t.Run("an audience change is a copy like any other", func(t *testing.T) {
		v := pointOf(t, h, host, pg, pg.agencies.ID)
		if v.Relation != relReplace || v.Previous.ID != pg.annual.ID || v.CopyOf.ID != pg.first.ID || len(v.Merged) != 2 {
			t.Fatalf("%+v", v)
		}
		if a := changeOf(v, "Audience"); a.Change != "changed" || a.Was.Choice != "Solo freelancers" {
			t.Fatalf("audience: %+v", a)
		}
		// Its decisions came from Annual, not from its parent First.
		if changeOf(v, "Billing").Change != "same" || len(v.Removed) != 0 || len(v.Resolved) != 0 {
			t.Fatalf("compared with the wrong point: %+v", v)
		}
	})

	t.Run("an alternative follows the point it forks at", func(t *testing.T) {
		v := pointOf(t, h, host, pg, pg.flat.ID)
		if v.Relation != relChild || v.Previous.ID != pg.seats.ID {
			t.Fatalf("%+v", v)
		}
		p := changeOf(v, "Price")
		if p.Change != "changed" || len(p.History) != 3 {
			t.Fatalf("price: %+v", p)
		}
	})

	t.Run("other nodes have no point view", func(t *testing.T) {
		sp2, _ := brain.NewSpace(s.Home, "notes")
		g2, _ := sp2.NewGraph("x", "")
		n, _ := sp2.Add(g2.ID, brain.Node{Title: "idea"})
		_, body := get(t, h, host, "/api/node/notes/"+g2.ID+"/"+n.ID)
		if _, ok := body["point"]; ok || body["node"] == nil {
			t.Fatalf("idea node: %v", body)
		}
	})
}

func TestPointGraphJSON(t *testing.T) {
	s, h, host := graphServer(t)
	pg := buildPointGraph(t, s.Home)
	rec, _ := get(t, h, host, "/api/graph/ideas/"+pg.g.ID)
	var out struct {
		Nodes []brain.Node `json:"nodes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	links := map[string][2]string{}
	for _, n := range out.Nodes {
		links[n.ID] = [2]string{n.Parent, n.Supersedes}
	}
	want := map[string][2]string{
		pg.raise.ID: {pg.first.ID, pg.trial.ID}, pg.agencies.ID: {pg.first.ID, pg.annual.ID}, pg.flat.ID: {pg.seats.ID, ""},
		pg.first.ID: {}, pg.trial.ID: {pg.first.ID, ""}, pg.annual.ID: {pg.raise.ID, ""}, pg.seats.ID: {pg.agencies.ID, ""},
	}
	for id, w := range want {
		if links[id] != w {
			t.Fatalf("%s: links %v, want %v", id, links[id], w)
		}
	}
}

// The web view adds decisions and notes at the head. After a point that
// would hide the point from the next checkpoint, so it is refused, and
// nothing is written.
func TestNoWebAdditionsAfterAPoint(t *testing.T) {
	s, h, host := graphServer(t)
	pg := buildPointGraph(t, s.Home)
	before, _ := pg.sp.Nodes(pg.g.ID)
	for _, kind := range []string{"decision", "note"} {
		code, body := send(t, h, host, "/api/graph/ideas/"+pg.g.ID+"/add",
			map[string]any{"kind": kind, "parent": pg.annual.ID, "title": "x", "decision": map[string]any{"choice": "y"}}, call{token: s.token})
		if code != http.StatusConflict || !strings.Contains(body["error"].(string), "decision points") {
			t.Fatalf("%s: %d %v", kind, code, body)
		}
	}
	after, _ := pg.sp.Nodes(pg.g.ID)
	if len(after) != len(before) {
		t.Fatalf("nodes %d → %d", len(before), len(after))
	}
	// Points stay read-only through the edit API too.
	code, _ := send(t, h, host, "/api/node/ideas/"+pg.g.ID+"/"+pg.annual.ID+"/edit", map[string]any{"title": "changed"}, call{token: s.token})
	if code == 200 {
		t.Fatal("a point was edited")
	}
}

// The user's sketch: 1 → add clients → add trial, then the price from 1
// changes. The copy sits under 1 and merges both later points, and each of
// them names the copy it went into.
func TestPointViewOfADeepMerge(t *testing.T) {
	s, h, host := graphServer(t)
	sp, _ := brain.NewSpace(s.Home, "ideas")
	g, _ := sp.NewGraph("sketch", "")
	key, _ := sp.IssueKey(g.ID, "", "test")
	save := func(d brain.PointDelta) brain.Node {
		t.Helper()
		r, err := sp.SavePoint(g.ID, key, d)
		if err != nil {
			t.Fatal(err)
		}
		return r.Node
	}
	one := save(brain.PointDelta{Title: "1", Add: []brain.PointDecision{{Topic: "Audience", Choice: "freelancers"}, {Topic: "Price", Choice: "$15"}}})
	clients := save(brain.PointDelta{Base: one.ID, Title: "clients", Add: []brain.PointDecision{{Topic: "Clients", Choice: "unlimited"}}})
	trial := save(brain.PointDelta{Base: clients.ID, Title: "trial", Add: []brain.PointDecision{{Topic: "Trial", Choice: "14 days"}}})
	var price string
	for _, d := range trial.Decisions {
		if d.Topic == "Price" {
			price = d.ID
		}
	}
	cp := save(brain.PointDelta{Base: trial.ID, Title: "copy", Modify: []brain.DecisionChange{{ID: price, Choice: "$29"}}})
	pg := pointGraph{g: g}

	v := pointOf(t, h, host, pg, cp.ID)
	if v.Relation != relReplace || v.CopyOf.ID != one.ID || len(v.Merged) != 2 || v.Merged[0].ID != trial.ID || v.Merged[1].ID != clients.ID {
		t.Fatalf("copy: %+v", v)
	}
	for _, id := range []string{clients.ID, trial.ID} {
		if m := pointOf(t, h, host, pg, id); len(m.ReplacedBy) != 1 || m.ReplacedBy[0].ID != cp.ID {
			t.Fatalf("%s merged into %+v", id, m.ReplacedBy)
		}
	}
	if m := pointOf(t, h, host, pg, one.ID); len(m.ReplacedBy) != 0 {
		t.Fatalf("the copied point isn't merged: %+v", m.ReplacedBy)
	}
}

// Options are "open" until one is picked, then "picked" (a branch ends at
// it), while the other stays open. An aside has no point view and no branch.
func TestOptionAndAsideViews(t *testing.T) {
	s, h, host := graphServer(t)
	sp, _ := brain.NewSpace(s.Home, "ideas")
	g, _ := sp.NewGraph("pay", "")
	key, _ := sp.IssueKey(g.ID, "", "test")
	save := func(d brain.PointDelta) brain.PointResult {
		t.Helper()
		r, err := sp.SavePoint(g.ID, key, d)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	p1 := save(brain.PointDelta{Title: "1", Add: []brain.PointDecision{{Topic: "Price", Choice: "$15"}}}).Node
	aside := save(brain.PointDelta{Base: p1.ID, Intent: brain.IntentAside, Title: "VAT", Summary: "How EU VAT works."}).Node
	opts := save(brain.PointDelta{Base: p1.ID, Options: []brain.PointOption{
		{Title: "Stripe", Add: []brain.PointDecision{{Topic: "Payments", Choice: "Stripe"}}},
		{Title: "Paddle", Add: []brain.PointDecision{{Topic: "Payments", Choice: "Paddle"}}},
	}}).Options
	pg := pointGraph{g: g}
	if v := pointOf(t, h, host, pg, opts[1].ID); v.Option != "open" || changeOf(v, "Payments").Change != "new" || v.Previous.ID != p1.ID {
		t.Fatalf("open option: %+v", v)
	}
	save(brain.PointDelta{Base: p1.ID, Pick: opts[1].ID})
	if v := pointOf(t, h, host, pg, opts[1].ID); v.Option != "picked" {
		t.Fatalf("picked option: %+v", v.Option)
	}
	if v := pointOf(t, h, host, pg, opts[0].ID); v.Option != "open" {
		t.Fatalf("the other option: %+v", v.Option)
	}
	_, body := get(t, h, host, "/api/node/ideas/"+g.ID+"/"+aside.ID)
	if _, ok := body["point"]; ok {
		t.Fatal("an aside has a point view")
	}
	_, body = get(t, h, host, "/api/graph/ideas/"+g.ID)
	if bs, _ := body["branches"].(map[string]any)["branches"].([]any); len(bs) != 1 {
		t.Fatalf("branches: %v", body["branches"])
	}
}

func TestChangeKind(t *testing.T) {
	agent := brain.PointDecision{Topic: "Phone", Choice: "S25", Why: "8 Elite", By: brain.ByAgent}
	accepted := brain.PointDecision{Topic: "Phone", Choice: "S25", Why: "in budget", By: brain.ByUser, Rejected: []string{"S24"}}
	if k := changeKind(agent, accepted); k != "accepted" {
		t.Fatalf("agent's pick taken up by the user: %q", k)
	}
	other := accepted
	other.Choice = "S26"
	if k := changeKind(agent, other); k != "changed" {
		t.Fatalf("user picked something else: %q", k)
	}
	if k := changeKind(accepted, brain.PointDecision{Topic: "Phone", Choice: "S25", Why: "camera", By: brain.ByUser}); k != "changed" {
		t.Fatalf("user's own decision edited: %q", k)
	}
}

func TestSurfaces(t *testing.T) {
	n := func(source, surface string) brain.Node { return brain.Node{Source: source, Surface: surface} }
	cases := []struct {
		name  string
		nodes []brain.Node
		code  bool
		want  string
	}{
		{"desktop chat", []brain.Node{n("local-agent-mode-alog", "")}, false, "desktop-chat"},
		{"old claude code counts as the terminal", []brain.Node{n("claude-code", "")}, true, "terminal"},
		{"code tab", []brain.Node{n("claude-code", "code-tab")}, true, "code-tab"},
		{"both claude code surfaces", []brain.Node{n("claude-code", "terminal"), n("claude-code", "code-tab")}, true, "code-tab,terminal"},
		{"web nodes say nothing: a folder space is the terminal", []brain.Node{n("web", "")}, true, "terminal"},
		{"empty ideas space is a chat's", nil, false, "desktop-chat"},
	}
	for _, c := range cases {
		if got := strings.Join(surfacesOf(c.nodes, c.code), ","); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}
