package history_test

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"alog/internal/engine"
	"alog/internal/event"
	"alog/internal/history"
	"alog/internal/record"
)

type project struct {
	t   *testing.T
	dir string
	eng *engine.Engine
}

func newProject(t *testing.T) *project {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	p := &project{t: t, dir: dir}
	p.write("app.go", "line 1\nline 2\nline 3\n")
	p.write("README", "readme\n")
	eng, err := engine.Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	eng.Now = func() time.Time { clock = clock.Add(time.Minute); return clock }
	p.eng = eng
	return p
}

func (p *project) write(name, content string) {
	p.t.Helper()
	if err := os.WriteFile(filepath.Join(p.dir, name), []byte(content), 0o644); err != nil {
		p.t.Fatal(err)
	}
}

func (p *project) send(session string, kind event.Kind, payload any) {
	p.t.Helper()
	var raw json.RawMessage
	if payload != nil {
		raw, _ = json.Marshal(payload)
	}
	if err := p.eng.Handle(event.Event{Agent: "test-agent", Session: session, Kind: kind, Payload: raw}); err != nil {
		p.t.Fatalf("Handle(%s): %v", kind, err)
	}
}

// turn runs a whole turn: prompt, optional edit via a tool call, decisions, end.
func (p *project) turn(session, prompt string, edit func(), decisions ...event.DecisionPayload) {
	p.t.Helper()
	p.send(session, event.Prompt, event.PromptPayload{Text: prompt})
	if edit != nil {
		p.send(session, event.ToolCall, event.ToolPayload{Name: "Edit",
			Input: json.RawMessage(`{"file_path":"` + filepath.Join(p.dir, "app.go") + `","old_string":"x"}`)})
		edit()
		p.send(session, event.ToolResult, event.ToolPayload{Name: "Edit"})
	}
	for _, d := range decisions {
		p.send(session, event.Decision, d)
	}
	p.send(session, event.TurnEnd, event.TurnEndPayload{Summary: "done: " + prompt})
}

func TestResolve(t *testing.T) {
	p := newProject(t)
	p.turn("sess-aaa", "first in A", nil)
	p.turn("sess-aaa", "second in A", nil)
	p.turn("sess-bbb", "first in B", nil)

	cases := []struct {
		ref, wantPrompt string
	}{
		{"", "first in B"},            // latest turn
		{"1", "first in B"},           // turn 1 of the latest session
		{"sess-aaa:2", "second in A"}, // session prefix + turn
		{"sess-a:1", "first in A"},
	}
	for _, c := range cases {
		_, n, err := history.Resolve(p.eng.Repo, c.ref)
		if err != nil {
			t.Errorf("Resolve(%q): %v", c.ref, err)
			continue
		}
		if n.Prompt != c.wantPrompt {
			t.Errorf("Resolve(%q) = %q, want %q", c.ref, n.Prompt, c.wantPrompt)
		}
	}

	// By hash prefix, including non-turn snapshots.
	entries, _ := p.eng.Repo.Log(0)
	base := entries[len(entries)-1]
	e, n, err := history.Resolve(p.eng.Repo, base.Hash[:8])
	if err != nil || e.Hash != base.Hash || n.Kind != record.Baseline {
		t.Errorf("Resolve(hash) = %v %v %v", e.Hash, n.Kind, err)
	}

	for _, bad := range []string{"9", "sess-aaa:9", "sess:1", "--all", "nothex", "x:y"} {
		if _, _, err := history.Resolve(p.eng.Repo, bad); err == nil {
			t.Errorf("Resolve(%q) should fail", bad)
		}
	}
	// "sess:1" is ambiguous between two sessions and says so.
	if _, _, err := history.Resolve(p.eng.Repo, "sess:1"); err == nil || !strings.Contains(err.Error(), "several sessions") {
		t.Errorf("ambiguous ref error = %v", err)
	}
}

func TestResolveWithNoTurns(t *testing.T) {
	p := newProject(t)
	if _, _, err := history.Resolve(p.eng.Repo, ""); !errors.Is(err, history.ErrNoTurns) {
		t.Errorf("got %v, want ErrNoTurns", err)
	}
}

func TestLoadStepsWithDetailsAndErrors(t *testing.T) {
	p := newProject(t)
	p.send("s", event.Prompt, event.PromptPayload{Text: "run tests"})
	p.send("s", event.ToolCall, event.ToolPayload{Name: "Read", Input: json.RawMessage(`{"file_path":"` + filepath.Join(p.dir, "app.go") + `"}`)})
	p.send("s", event.ToolResult, event.ToolPayload{Name: "Read"})
	p.send("s", event.ToolCall, event.ToolPayload{Name: "Bash", Input: json.RawMessage(`{"command":"go test ./...\necho done","timeout":5}`)})
	p.send("s", event.ToolResult, event.ToolPayload{Name: "Bash", Error: "exit status 1\nFAIL"})
	p.send("s", event.ToolCall, event.ToolPayload{Name: "Mystery", Input: json.RawMessage(`{"zeta":"z","alpha":"a"}`)})
	p.send("s", event.TurnEnd, nil)

	e, n, err := history.Resolve(p.eng.Repo, "")
	if err != nil {
		t.Fatal(err)
	}
	turn, err := history.Load(p.eng.Store, e, n)
	if err != nil {
		t.Fatal(err)
	}
	if len(turn.Steps) != 3 {
		t.Fatalf("steps = %+v", turn.Steps)
	}
	want := []history.Step{
		{N: 1, Tool: "Read", Detail: "app.go"}, // absolute path shown relative to the project
		{N: 2, Tool: "Bash", Detail: "go test ./...", Error: "exit status 1"},
		{N: 3, Tool: "Mystery", Detail: "a"}, // no known key: first string field alphabetically
	}
	for i, w := range want {
		got := turn.Steps[i]
		if got.N != w.N || got.Tool != w.Tool || got.Detail != w.Detail || got.Error != w.Error {
			t.Errorf("step %d = %+v, want %+v", i, got, w)
		}
	}
}

func TestWhyAttributesLines(t *testing.T) {
	p := newProject(t) // baseline: line 1..3

	p.turn("s", "change line 2", func() { p.write("app.go", "line 1\nline TWO\nline 3\n") },
		event.DecisionPayload{What: "Uppercase TWO", Why: "clearer", Files: []string{"app.go"}},
		event.DecisionPayload{What: "Unrelated", Files: []string{"other.go"}})
	p.write("app.go", "line 1\nline TWO\nline 3\nhuman line\n") // edit outside a turn
	p.turn("s", "noop", nil)                                    // its prompt snapshots the gap
	p.write("app.go", "line 1\nline TWO\nline 3\nhuman line\npending\n")

	origins, err := history.Why(p.eng.Repo, "app.go", 1, 5)
	if err != nil {
		t.Fatal(err)
	}
	type got struct {
		kind  record.Kind
		lines []int
		unc   bool
	}
	var gots []got
	for _, o := range origins {
		g := got{kind: o.Note.Kind, unc: o.Uncommitted}
		for _, l := range o.Lines {
			g.lines = append(g.lines, l.Line)
		}
		gots = append(gots, g)
	}
	want := []got{
		{record.Baseline, []int{1, 3}, false},
		{record.Turn, []int{2}, false},
		{record.Gap, []int{4}, false},
		{"", []int{5}, true},
	}
	if len(gots) != len(want) {
		t.Fatalf("origins = %+v", gots)
	}
	for i := range want {
		if gots[i].kind != want[i].kind || gots[i].unc != want[i].unc || !equal(gots[i].lines, want[i].lines) {
			t.Errorf("origin %d = %+v, want %+v", i, gots[i], want[i])
		}
	}

	turn := origins[1]
	if turn.Note.Prompt != "change line 2" || turn.Lines[0].Text != "line TWO" {
		t.Errorf("turn origin = %+v", turn)
	}
	rel := history.RelevantDecisions(turn.Note, "app.go")
	if len(rel) != 1 || rel[0].What != "Uppercase TWO" {
		t.Errorf("relevant decisions = %+v", rel)
	}
	if base := origins[0]; len(base.Entry.Files) != 2 {
		t.Errorf("baseline origin should describe the whole snapshot: %+v", base.Entry.Files)
	}

	if _, err := history.Why(p.eng.Repo, "missing.go", 1, 1); err == nil {
		t.Error("blaming a missing file should fail")
	}
}

func TestRelevantDecisionsFallsBackToAll(t *testing.T) {
	n := record.Note{Decisions: []event.DecisionPayload{{What: "a"}, {What: "b", Files: []string{"x.go"}}}}
	if got := history.RelevantDecisions(n, "app.go"); len(got) != 2 {
		t.Errorf("got %+v, want all decisions", got)
	}
	n.Decisions[1].Files = []string{"/abs/path/src/app.go"}
	if got := history.RelevantDecisions(n, "src/app.go"); len(got) != 1 || got[0].What != "b" {
		t.Errorf("absolute path match failed: %+v", got)
	}
}

func TestParseFileSpec(t *testing.T) {
	cases := []struct {
		in         string
		path       string
		start, end int
		err        bool
	}{
		{"a.go", "a.go", 0, 0, false},
		{"a.go:12", "a.go", 12, 12, false},
		{"src/a.go:10-20", "src/a.go", 10, 20, false},
		{"weird:name.go", "weird:name.go", 0, 0, false},
		{"a.go:0", "", 0, 0, true},
		{"a.go:9-3", "", 0, 0, true},
	}
	for _, c := range cases {
		path, s, e, err := history.ParseFileSpec(c.in)
		if (err != nil) != c.err || path != c.path || s != c.start || e != c.end {
			t.Errorf("ParseFileSpec(%q) = %q %d %d %v", c.in, path, s, e, err)
		}
	}
}

func TestProjectPath(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := history.ProjectPath(root, filepath.Join(root, "src", "a.go"))
	if err != nil || got != "src/a.go" {
		t.Errorf("absolute: %q %v", got, err)
	}
	t.Chdir(filepath.Join(root, "src"))
	got, err = history.ProjectPath(root, "a.go")
	if err != nil || got != "src/a.go" {
		t.Errorf("relative to cwd: %q %v", got, err)
	}
	if _, err := history.ProjectPath(root, "../../elsewhere.go"); err == nil {
		t.Error("path outside the project accepted")
	}
}

func equal(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestResolveSteps(t *testing.T) {
	p := newProject(t)
	p.eng.StepSnapshots = true
	p.send("s", event.Prompt, event.PromptPayload{Text: "edit"})
	p.send("s", event.ToolCall, event.ToolPayload{Name: "Edit"})
	p.write("app.go", "changed\n")
	p.send("s", event.ToolResult, event.ToolPayload{Name: "Edit"})
	p.send("s", event.ToolCall, event.ToolPayload{Name: "Bash"})
	p.send("s", event.ToolResult, event.ToolPayload{Name: "Bash"})
	p.send("s", event.TurnEnd, nil)

	for _, ref := range []string{"1.1", "s:1.1"} {
		e, n, err := history.Resolve(p.eng.Repo, ref)
		if err != nil || n.Kind != record.Step || n.Step != 1 || len(e.Files) != 1 {
			t.Errorf("Resolve(%q) = %+v %v", ref, n, err)
		}
	}
	if _, _, err := history.Resolve(p.eng.Repo, "1.2"); err == nil || !strings.Contains(err.Error(), "steps with one: 1") {
		t.Errorf("step without changes: %v", err)
	}

	_, n, _ := history.Resolve(p.eng.Repo, "1")
	e, _, _ := history.Resolve(p.eng.Repo, "1")
	turn, _ := history.Load(p.eng.Store, e, n)
	if turn.Steps[0].Snapshot == "" || turn.Steps[1].Snapshot != "" {
		t.Errorf("steps = %+v", turn.Steps)
	}
}
