package capture

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"alog/internal/brain"
	"alog/internal/event"
)

const scratch = "/Users/me/Library/Application Support/Claude/scratch-workspaces/a/b/scratch-2026-12-07-8fb23a"

var long = strings.Repeat("Use TOML, keep secrets out of the file, tag errors by stage. ", 10)

type sess struct {
	t    *testing.T
	home string
	id   Session
	cwd  string
}

func newSess(t *testing.T, home, cwd string) *sess {
	return &sess{t: t, home: home, id: Session{"claude-code", "s-" + t.Name() + cwd}, cwd: cwd}
}

func (s *sess) send(kind event.Kind, payload any) bool {
	s.t.Helper()
	b, _ := json.Marshal(payload)
	queued, err := Handle(s.home, event.Event{Agent: s.id.Agent, Session: s.id.ID, Cwd: s.cwd, Kind: kind, Payload: b})
	if err != nil {
		s.t.Fatal(err)
	}
	return queued
}

// turn runs one turn through the hooks and the worker.
func (s *sess) turn(prompt, reply string) {
	s.t.Helper()
	s.send(event.Prompt, event.PromptPayload{Text: prompt})
	if s.send(event.TurnEnd, event.TurnEndPayload{Summary: reply}) {
		if err := Work(s.home, s.id, nil); err != nil {
			s.t.Fatal(err)
		}
	}
}

// graph returns the space's only graph and its active path, oldest first.
func graph(t *testing.T, home, space string) (*brain.Space, brain.Graph, []brain.Node) {
	t.Helper()
	s, err := brain.FindSpace(home, space)
	if err != nil {
		t.Fatal(err)
	}
	gs, _ := s.Graphs()
	if len(gs) != 1 {
		t.Fatalf("graphs: %+v", gs)
	}
	path, err := s.ActivePath(gs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	return s, gs[0], path
}

// Pasted text comes wrapped in tags: the prompt is what's inside.
func TestPastedPromptsAreUnwrapped(t *testing.T) {
	if got := CleanPrompt("<pasted_content id=\"647c\">\nBuild a SaaS.\n</pasted_content id=\"647c\">"); got != "Build a SaaS." {
		t.Fatalf("got %q", got)
	}
}

// A checkpoint has a heading and a short summary: the reply's opening
// paragraph, not the whole reply. No decisions are made up.
func TestTheCheckpointIsShort(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("Help me design the config", "Use a strict TOML file.\n\n"+long)
	_, g, path := graph(t, home, ScratchSpace)
	if g.Name != "Help me design the config" || len(path) != 1 || path[0].Summary != "Use a strict TOML file." {
		t.Fatalf("graph %q: %+v", g.Name, path)
	}
}

// Quick questions don't make a graph. Once a session has one, every turn is
// saved, short or not.
func TestAQuickQuestionMakesNoGraph(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("what's 2+2?", "4")
	if spaces, _ := brain.ListSpaces(home); len(spaces) != 0 {
		t.Fatal("a quick question was saved")
	}
	s.turn("Now help me plan a pricing model", long)
	s.turn("and annual?", "Two months free.")
	if _, _, path := graph(t, home, ScratchSpace); len(path) != 2 {
		t.Fatalf("path: %+v", path)
	}
}

// Sessions in a folder go to a space named after it. Two sessions about the
// same thing get two graphs.
func TestFolderSpacesAndNameClashes(t *testing.T) {
	home := t.TempDir()
	for _, cwd := range []string{"/Users/me/code/pgbak", "/Users/me/code/pgbak/"} {
		s := newSess(t, home, cwd)
		s.turn("Design the config", long)
	}
	s, _ := brain.FindSpace(home, "pgbak")
	gs, _ := s.Graphs()
	var names []string
	for _, g := range gs {
		names = append(names, g.Name)
	}
	if strings.Join(names, ",") != "Design the config,Design the config (2)" {
		t.Fatalf("graphs = %v", names)
	}
}

// Notifications from background tasks aren't the user's prompts.
func TestNotificationsAreNotPrompts(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.send(event.Prompt, event.PromptPayload{Text: "Plan the migration"})
	s.send(event.Prompt, event.PromptPayload{Text: "<task-notification>build done</task-notification>"})
	s.send(event.TurnEnd, event.TurnEndPayload{Summary: long})
	if err := Work(home, s.id, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, path := graph(t, home, ScratchSpace); len(path) != 1 || path[0].Title != "Plan the migration" {
		t.Fatalf("path: %+v", path)
	}
}

// When the user continues the graph from an earlier node, the session is
// behind: it stops saving rather than writing into the new branch.
func TestABehindSessionStopsSaving(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("Design the config", long)
	s.turn("And errors?", long)
	sp, g, path := graph(t, home, ScratchSpace)
	if _, err := sp.Activate(g.ID, path[0].ID); err != nil {
		t.Fatal(err)
	}
	s.turn("And retention?", long)
	s.turn("And logging?", long)
	if nodes, _ := sp.Nodes(g.ID); len(nodes) != 2 {
		t.Fatalf("a behind session saved: %d nodes", len(nodes))
	}
}

// A forgotten graph isn't brought back by the session that made it.
func TestAForgottenGraphStaysForgotten(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("Design the config", long)
	sp, g, _ := graph(t, home, ScratchSpace)
	if err := sp.ForgetGraph(g.ID); err != nil {
		t.Fatal(err)
	}
	s.turn("And errors?", long)
	if gs, _ := sp.Graphs(); len(gs) != 0 {
		t.Fatalf("graphs = %v", gs)
	}
}

// Importing a past session queues its turns like the hooks would have.
func TestImportingASession(t *testing.T) {
	home := t.TempDir()
	id := Session{"claude-code", "import-x"}
	err := Enqueue(home, id, "", []Turn{
		{Prompt: "<system-reminder>x</system-reminder>Design the config", Reply: long},
		{Prompt: "<task-notification>done</task-notification>", Reply: "ok"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := Work(home, id, nil); err != nil {
		t.Fatal(err)
	}
	if _, g, path := graph(t, home, ScratchSpace); g.Name != "Design the config" || len(path) != 1 {
		t.Fatalf("graph %q, %d nodes", g.Name, len(path))
	}
}

func TestSpaceName(t *testing.T) {
	for cwd, want := range map[string]string{
		scratch:                    ScratchSpace,
		"":                         ScratchSpace,
		"/":                        ScratchSpace,
		"/Users/me/code/pgbak":     "pgbak",
		"/Users/me/code/pgbak/cmd": "cmd",
	} {
		if got := SpaceName(cwd); got != want {
			t.Errorf("SpaceName(%q) = %q, want %q", cwd, got, want)
		}
	}
}

// A captured Claude Code session on a graph someone explores from: the
// session goes on saving to its own branch, never to the explored one. When
// another branch is selected it keeps its branch (now live) and the head
// stays put. Parked, it stops saving, like a behind session, and nothing is
// written.
func TestACapturedSessionKeepsItsBranch(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("Design the config", long)
	sp, g, path := graph(t, home, ScratchSpace)
	at := path[len(path)-1]

	x, err := sp.Explore(g.ID, at.ID, "YAML instead", "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sp.AddAs(g.ID, x.Key, brain.Node{Title: "YAML", Summary: "marker-yaml"}); err != nil {
		t.Fatal(err)
	}
	s.turn("And errors?", long)
	_, _, path = graph(t, home, ScratchSpace)
	if last := path[len(path)-1]; last.Title != "And errors?" || last.Parent != at.ID {
		t.Fatalf("the session's turn went to %+v", last)
	}
	info, _ := sp.Branches(g.ID)
	for _, b := range info.Branches {
		if b.ID == x.Branch.ID && b.Tip == at.ID {
			t.Fatal("the explored branch didn't get its own write")
		}
	}

	// The alternative is selected: the session's branch is live and takes its
	// next turn, without moving the head.
	if _, err := sp.SelectBranch(g.ID, x.Branch.ID, ""); err != nil {
		t.Fatal(err)
	}
	head, _ := sp.Graph(g.ID)
	s.turn("And retention?", long)
	now, _ := sp.Graph(g.ID)
	if now.Head != head.Head {
		t.Fatal("a live branch's capture moved the head")
	}
	nodes, _ := sp.Nodes(g.ID)
	count := len(nodes)

	// Parked: the session stops, and saves nothing more.
	main := ""
	info, _ = sp.Branches(g.ID)
	for _, b := range info.Branches {
		if b.Status == brain.Live && b.ID != x.Branch.ID {
			main = b.ID
		}
	}
	if _, err := sp.ParkBranch(g.ID, main, ""); err != nil {
		t.Fatal(err)
	}
	s.turn("And logging?", long)
	if _, err := sp.ResumeBranch(g.ID, main); err != nil {
		t.Fatal(err)
	}
	s.turn("And metrics?", long)
	if nodes, _ := sp.Nodes(g.ID); len(nodes) != count {
		t.Fatalf("a stopped session saved: %d nodes, was %d", len(nodes), count)
	}
}

// "Explore from here" on a captured graph opens a Claude Code session whose
// first message carries the new branch's chat key. The hooks adopt the key:
// the session saves on the explored branch of the same graph, never in a
// graph of its own, and the head stays where it was.
func TestAnExploredSessionSavesOnItsBranch(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("Design the config", long)
	s.turn("And errors?", long)
	sp, g, path := graph(t, home, ScratchSpace)
	fork := path[0]

	x, err := sp.Explore(g.ID, fork.ID, "YAML instead", "web")
	if err != nil {
		t.Fatal(err)
	}
	seed, link, app := ExploreChat(home, sp, g.ID, x)
	if app != "code" || !strings.HasPrefix(link, "claude://code/new?q=") || strings.Contains(link, "folder=") {
		t.Fatalf("app %q, link %q", app, link) // a scratch session's folder is gone: no folder
	}
	if !strings.Contains(seed, x.Key) || !strings.Contains(seed, "don't call alog's checkpoint") {
		t.Fatalf("seed: %s", seed)
	}

	e := newSess(t, home, scratch+"-2")
	e.turn(`<pasted_content id="a1">`+seed+`</pasted_content>`, long)
	e.turn("And comments?", long)

	_, g2, _ := graph(t, home, ScratchSpace) // still one graph
	if g2.Head != g.Head {
		t.Fatalf("the explored session moved the head: %s → %s", g.Head, g2.Head)
	}
	info, _ := sp.Branches(g.ID)
	var tip string
	for _, b := range info.Branches {
		if b.ID == x.Branch.ID {
			tip = b.Tip
		}
	}
	p, err := sp.Path(g.ID, tip)
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, n := range p {
		titles = append(titles, n.Title)
	}
	if got := strings.Join(titles, " > "); got != "Design the config > Continued from alog > And comments?" {
		t.Fatalf("explored branch: %s", got)
	}

	// The original session keeps saving on main.
	s.turn("And retention?", long)
	if _, _, path := graph(t, home, ScratchSpace); path[len(path)-1].Title != "And retention?" || path[len(path)-2].Title != "And errors?" {
		t.Fatalf("main: %+v", path[len(path)-1])
	}
}

// A seed with a key alog doesn't know is ordinary text: the session gets its
// own graph as before.
func TestAnUnknownSeedKeyIsIgnored(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("Its chat key is `ak0000000000000000`. Design the config", long)
	if _, g, path := graph(t, home, ScratchSpace); !strings.HasSuffix(g.Name, "Design the config") || len(path) != 1 {
		t.Fatalf("graph %q, %d nodes", g.Name, len(path))
	}
}

// A turn the agent already saved with alog's own tools isn't saved again by
// the hooks, with or without a key.
func TestATurnSavedWithAlogToolsIsNotSavedTwice(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	saved := false
	read := func(Turn) Reading { return Reading{Saved: saved} }
	run := func(prompt string) {
		t.Helper()
		s.send(event.Prompt, event.PromptPayload{Text: prompt})
		if s.send(event.TurnEnd, event.TurnEndPayload{Summary: long}) {
			if err := Work(home, s.id, read); err != nil {
				t.Fatal(err)
			}
		}
	}
	saved = true
	run("Design the config")
	if sp, err := brain.FindSpace(home, ScratchSpace); err == nil {
		if gs, _ := sp.Graphs(); len(gs) != 0 {
			t.Fatalf("a tool-saved turn made a graph: %v", gs)
		}
	}
	saved = false
	run("And errors?")
	saved = true
	run("And retention?")
	if _, _, path := graph(t, home, ScratchSpace); len(path) != 1 || path[0].Title != "And errors?" {
		t.Fatalf("path: %+v", path)
	}
}

// A graph made in Claude Desktop (no captured session) still explores in a
// Claude Desktop chat.
func TestExploringADesktopGraphOpensDesktop(t *testing.T) {
	home := t.TempDir()
	sp, _ := brain.NewSpace(home, "ideas")
	g, _ := sp.NewGraph("pricing", "")
	a, _ := sp.Add(g.ID, brain.Node{Title: "A"})
	if _, err := sp.IssueKey(g.ID, a.ID, "mcp"); err != nil {
		t.Fatal(err)
	}
	x, err := sp.Explore(g.ID, a.ID, "", "web")
	if err != nil {
		t.Fatal(err)
	}
	if seed, link, app := ExploreChat(home, sp, g.ID, x); app != "desktop" || !strings.HasPrefix(link, "claude://claude.ai/new?q=") || !strings.Contains(seed, x.Key) {
		t.Fatalf("app %q, link %q", app, link)
	}
}

// A captured session in a real folder explores in that folder.
func TestAnExploredSessionOpensInItsFolder(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	s := newSess(t, home, dir)
	s.turn("Design the config", long)
	sp, g, path := graph(t, home, SpaceName(dir))
	x, err := sp.Explore(g.ID, path[0].ID, "", "web")
	if err != nil {
		t.Fatal(err)
	}
	if _, link, app := ExploreChat(home, sp, g.ID, x); app != "code" || !strings.HasSuffix(link, "&folder="+strings.ReplaceAll(url.QueryEscape(dir), "+", "%20")) {
		t.Fatalf("app %q, link %q", app, link)
	}
}
