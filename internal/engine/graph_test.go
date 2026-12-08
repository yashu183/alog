package engine_test

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"alog/internal/brain"
	"alog/internal/engine"
	"alog/internal/event"
	"alog/internal/index"
	"alog/internal/record"
	"alog/internal/shadow"
)

// turn runs one agent turn in session: the prompt, a file write, the end.
func (h *harness) turn(session, prompt, file, content string) {
	h.t.Helper()
	send := func(kind event.Kind, payload any) {
		raw, _ := json.Marshal(payload)
		if err := h.eng.Handle(event.Event{Agent: "claude-code", Session: session, Kind: kind, Payload: raw}); err != nil {
			h.t.Fatalf("%s %s: %v", session, kind, err)
		}
	}
	send(event.Prompt, event.PromptPayload{Text: prompt})
	send(event.ToolCall, event.ToolPayload{Name: "Write"})
	writeFile(h.t, h.dir, file, content)
	send(event.TurnEnd, event.TurnEndPayload{Summary: "did " + prompt})
}

func (h *harness) node(sp *brain.Space, gid, title string) brain.Node {
	h.t.Helper()
	nodes, _ := sp.Nodes(gid)
	for _, n := range nodes {
		if n.Title == title {
			return n
		}
	}
	h.t.Fatalf("no node %q", title)
	return brain.Node{}
}

// The user's example in code: session 1 makes A, B, C. Rewinding to B moves
// the head there, session 1 is behind, and session 2's turn D branches from
// B. Forgetting C deletes it from the shadow repo for good.
func TestCodeAsAGraph(t *testing.T) {
	h := newHarness(t)
	h.turn("s0", "before any graph", "main.go", "package main // 0\n") // starts a graph named after the project
	sp, err := brain.OpenRepoSpace(h.dir)
	if err != nil {
		t.Fatal(err)
	}
	if gs, _ := sp.Graphs(); len(gs) != 1 || gs[0].Name != filepath.Base(h.dir) {
		t.Fatalf("a project with no graph should get one: %+v", gs)
	}
	g, err := sp.NewGraph("login", "")
	if err != nil {
		t.Fatal(err)
	}
	h.turn("s1", "A", "main.go", "package main // A\n")
	h.turn("s1", "B", "main.go", "package main // B\n")
	h.turn("s1", "C", "secret.go", "package main // forgotten-C-content\n")
	a, b, c := h.node(sp, g.ID, "A"), h.node(sp, g.ID, "B"), h.node(sp, g.ID, "C")
	if a.Kind != brain.Code || b.Parent != a.ID || c.Parent != b.ID || a.Parent != "" {
		t.Fatalf("chain: %+v %+v %+v", a, b, c)
	}
	if got, _ := sp.Graph(g.ID); got.Head != c.ID {
		t.Fatalf("head %s, want C", got.Head)
	}
	if ck, _ := h.eng.CheckSession("s1"); ck.Behind {
		t.Fatal("s1 is at the head")
	}

	// Rewind to B: the head moves there and s1 falls behind.
	res, err := h.eng.Rewind(b.Snapshot)
	if err != nil || res.Node == nil || res.Node.ID != b.ID {
		t.Fatalf("rewind: %v %+v", err, res.Node)
	}
	if _, err := os.Stat(filepath.Join(h.dir, "secret.go")); !os.IsNotExist(err) {
		t.Fatal("rewind to B kept C's file")
	}
	ck, err := h.eng.CheckSession("s1")
	if err != nil || !ck.Behind || !strings.Contains(ck.Reason, `"C"`) || ck.Head != b.ID {
		t.Fatalf("s1 should be behind: %+v %v", ck, err)
	}

	// A new session branches from B.
	if ck, _ := h.eng.CheckSession("s2"); ck.Behind {
		t.Fatal("a new session is never behind")
	}
	h.turn("s2", "D", "main.go", "package main // D\n")
	d := h.node(sp, g.ID, "D")
	if d.Parent != b.ID {
		t.Fatalf("D's parent %s, want B", d.Parent)
	}
	pack, _ := sp.Context(g.ID, d.ID)
	if strings.Contains(pack.Markdown, "did C") {
		t.Fatal("D's context has C")
	}

	// s1 had no guard (say, another agent): its turn goes on its own branch.
	h.turn("s1", "E", "main.go", "package main // E\n")
	e := h.node(sp, g.ID, "E")
	if cur, _ := sp.Graph(g.ID); e.Parent != c.ID || cur.Head != d.ID {
		t.Fatalf("E under %s, head %s: want under C, head D", e.Parent, cur.Head)
	}

	// Make C active: its files come back. Then D again.
	if _, err := h.eng.ActivateNode(sp, g.ID, c.ID); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(h.dir, "secret.go")); !strings.Contains(string(data), "forgotten-C") {
		t.Fatal("making C active didn't restore its file")
	}
	if _, err := h.eng.ForgetNodes(sp, g.ID, c.ID); !errors.Is(err, engine.ErrOnDisk) {
		t.Fatalf("forgetting the branch the files are on: %v", err)
	}
	if _, err := sp.Forget(g.ID, c.ID); !errors.Is(err, brain.ErrHasCode) {
		t.Fatalf("plain forget of code: %v", err)
	}
	if _, err := h.eng.ActivateNode(sp, g.ID, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := index.Load(h.eng.Repo, h.eng.Store.Dir()); err != nil { // so there's an index to clear
		t.Fatal(err)
	}

	// Forget C (and E under it).
	fr, err := h.eng.ForgetNodes(sp, g.ID, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(fr.Nodes) != 2 || fr.Turns != 2 || fr.Commits < 2 {
		t.Fatalf("forget: %d nodes, %d turns, %d snapshots", len(fr.Nodes), fr.Turns, fr.Commits)
	}
	// Nothing of C is left: objects, notes, events, sessions, index.
	out, err := h.eng.Repo.LogWith(shadowAll())
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range out {
		if strings.Contains(en.Note, `"prompt":"C"`) || strings.Contains(en.Note, `"prompt":"E"`) {
			t.Fatalf("a forgotten turn's note survived: %s", en.Note)
		}
	}
	gitObjects := objects(t, h.eng)
	for _, gone := range []string{"forgotten-C-content", "did C", "did E", "// E"} {
		if strings.Contains(gitObjects, gone) {
			t.Errorf("%q is still in the shadow repo", gone)
		}
	}
	events, _ := os.ReadFile(filepath.Join(h.eng.Store.EventsDir(), "s1.jsonl"))
	if strings.Contains(string(events), `"text":"C"`) || strings.Contains(string(events), `"text":"E"`) || !strings.Contains(string(events), `"text":"B"`) {
		t.Errorf("events of s1 after forget:\n%s", events)
	}
	s1, _ := h.eng.Store.LoadSession("s1")
	if s1.LastCommit != "" || s1.Last.Prompt != "" {
		t.Errorf("s1 still remembers its forgotten last turn: %+v", s1.Last)
	}
	if _, err := os.Stat(filepath.Join(h.eng.Store.Dir(), index.FileName)); !os.IsNotExist(err) {
		t.Error("the search index wasn't cleared")
	}
	// The rest still lines up: D's node points at its rewritten snapshot.
	d = h.node(sp, g.ID, "D")
	if head, _ := h.eng.Repo.Head(); !h.eng.Repo.IsAncestor(d.Snapshot, head) {
		t.Fatalf("D's snapshot %s isn't in the history (head %s)", d.Snapshot, head)
	}
	if en, err := h.eng.Repo.Entry(d.Snapshot); err != nil || !strings.Contains(en.Note, `"prompt":"D"`) {
		t.Fatalf("D's snapshot: %v %q", err, en.Note)
	}
	// s1 built on what was forgotten: it stays blocked, and stays out of the graph.
	if ck, _ := h.eng.CheckSession("s1"); !ck.Behind || !strings.Contains(ck.Reason, "forgotten") {
		t.Fatalf("s1 after forget: %+v", ck)
	}
	h.turn("s1", "F", "main.go", "package main // F\n")
	if nodes, _ := sp.Nodes(g.ID); len(nodes) != 3 {
		t.Fatalf("s1's turn after forget joined the graph: %d nodes", len(nodes))
	}
	if idx, err := index.Load(h.eng.Repo, h.eng.Store.Dir()); err != nil || len(idx.Items) == 0 {
		t.Fatalf("index rebuild: %v", err)
	}
}

func shadowAll() shadow.LogOptions { return shadow.LogOptions{} }

func objects(t *testing.T, eng *engine.Engine) string {
	t.Helper()
	out, err := exec.Command("git", "--git-dir="+eng.Repo.GitDir, "cat-file", "--batch-all-objects", "--batch").Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// A background extraction that finishes after a forget rewrote the history
// still saves its decisions on the right turn, or nothing if it was forgotten.
func TestExtractionAfterForget(t *testing.T) {
	h := newHarness(t)
	sp, _ := brain.OpenRepoSpace(h.dir)
	g, _ := sp.NewGraph("login", "")
	h.turn("s1", "A", "main.go", "package main // A\n")
	h.turn("s1", "B", "main.go", "package main // B\n")
	a, b := h.node(sp, g.ID, "A"), h.node(sp, g.ID, "B")
	if _, err := h.eng.ActivateNode(sp, g.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	h.turn("s2", "C", "main.go", "package main // C\n")
	c := h.node(sp, g.ID, "C")
	cNote, _ := h.eng.Repo.Entry(c.Snapshot)
	bNote, _ := h.eng.Repo.Entry(b.Snapshot)
	if _, err := h.eng.ForgetNodes(sp, g.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	// C's hash changed: the old one is gone, but its turn is found again.
	d := []event.DecisionPayload{{What: "Use cookies", Source: "model:test"}}
	if err := h.eng.SetExtractedTurn(c.Snapshot, record.Parse(cNote.Note), "model:test", d); err != nil {
		t.Fatal(err)
	}
	c = h.node(sp, g.ID, "C")
	if en, _ := h.eng.Repo.Entry(c.Snapshot); !strings.Contains(en.Note, "Use cookies") {
		t.Fatalf("decision not saved on C: %s", en.Note)
	}
	// B was forgotten: nothing to save, and no error.
	if err := h.eng.SetExtractedTurn(b.Snapshot, record.Parse(bNote.Note), "model:test", d); err != nil {
		t.Fatalf("extraction of a forgotten turn: %v", err)
	}
}

// Graphs exist but none is in use (the user forgot the current one): turns
// stay out of the memory graph rather than starting another.
func TestNoGraphInUseStartsNone(t *testing.T) {
	h := newHarness(t)
	sp, _ := brain.OpenRepoSpace(h.dir)
	keep, _ := sp.NewGraph("keep", "")
	gone, _ := sp.NewGraph("gone", "")
	if err := sp.ForgetGraph(gone.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := sp.Current(); ok {
		t.Skip("forgetting the current graph picks another one")
	}
	h.turn("s1", "A", "main.go", "package main // A\n")
	gs, _ := sp.Graphs()
	if len(gs) != 1 || gs[0].ID != keep.ID {
		t.Fatalf("graphs: %+v", gs)
	}
}

// Code sessions are bound to their branch by id. Several branches can end at
// the node a session is at; its turns go to its own branch only. Once another
// branch is selected the session is behind (the files are the head's), but an
// unguarded session's turns still extend its own branch, even parked, which
// keeps its status.
func TestCodeSessionsKeepTheirBranch(t *testing.T) {
	h := newHarness(t)
	sp, err := brain.OpenRepoSpace(h.dir)
	if err != nil {
		t.Fatal(err)
	}
	g, err := sp.NewGraph("login", "")
	if err != nil {
		t.Fatal(err)
	}
	h.turn("s1", "A", "main.go", "package main // A\n")
	h.turn("s1", "B", "main.go", "package main // B\n")
	a, b := h.node(sp, g.ID, "A"), h.node(sp, g.ID, "B")
	x, err := sp.Explore(g.ID, b.ID, "x", "test") // ends at B, like main
	if err != nil {
		t.Fatal(err)
	}
	h.turn("s1", "C", "main.go", "package main // C\n")
	c := h.node(sp, g.ID, "C")
	info, _ := sp.Branches(g.ID)
	main := ""
	for _, br := range info.Branches {
		switch {
		case br.Status == brain.Selected:
			main = br.ID
			if br.Tip != c.ID {
				t.Fatalf("main's tip %s, want C", br.Tip)
			}
		case br.ID == x.Branch.ID && br.Tip != b.ID:
			t.Fatal("s1's turn went to the explored branch")
		}
	}
	st, err := h.eng.Store.LoadSession("s1")
	if err != nil || st.Branch != main {
		t.Fatalf("s1 bound to %q, want main %q", st.Branch, main)
	}

	// Another branch selected: s1 is behind, but its turns stay on main.
	y, err := sp.Explore(g.ID, a.ID, "y", "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sp.SelectBranch(g.ID, y.Branch.ID, ""); err != nil {
		t.Fatal(err)
	}
	if ck, _ := h.eng.CheckSession("s1"); !ck.Behind {
		t.Fatal("a session off the selected branch must be behind: the files are the head's")
	}
	h.turn("s1", "D", "main.go", "package main // D\n")
	d := h.node(sp, g.ID, "D")
	if cur, _ := sp.Graph(g.ID); d.Parent != c.ID || cur.Head != a.ID {
		t.Fatalf("D under %s, head %s", d.Parent, cur.Head)
	}

	// Parked: the guard says so, and a turn extends it without resuming it.
	if _, err := sp.ParkBranch(g.ID, main, "later"); err != nil {
		t.Fatal(err)
	}
	if ck, _ := h.eng.CheckSession("s1"); !ck.Behind || !strings.Contains(ck.Reason, "parked") {
		t.Fatalf("guard on a parked branch: %+v", ck)
	}
	h.turn("s1", "E", "main.go", "package main // E\n")
	e := h.node(sp, g.ID, "E")
	info, _ = sp.Branches(g.ID)
	for _, br := range info.Branches {
		if br.ID == main && (br.Tip != e.ID || br.Status != brain.Parked || br.Reason != "later") {
			t.Fatalf("main after a code turn while parked: %+v", br)
		}
	}
	if e.Parent != d.ID {
		t.Fatalf("E under %s", e.Parent)
	}
}
