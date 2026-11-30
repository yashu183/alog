package engine_test

import (
	"bufio"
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
	"alog/internal/record"
	"alog/internal/shadow"
	"alog/internal/store"
)

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

type harness struct {
	t   *testing.T
	dir string
	eng *engine.Engine
}

func newHarness(t *testing.T) *harness {
	requireGit(t)
	dir := t.TempDir()
	writeFile(t, dir, "main.go", "package main\n")
	eng, err := engine.Init(dir)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	clock := time.Date(2026, 11, 25, 14, 0, 0, 0, time.UTC)
	eng.Now = func() time.Time { clock = clock.Add(time.Minute); return clock }
	return &harness{t: t, dir: dir, eng: eng}
}

func (h *harness) send(kind event.Kind, payload any) {
	h.t.Helper()
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			h.t.Fatal(err)
		}
		raw = b
	}
	ev := event.Event{Agent: "test-agent", Session: "s1", Kind: kind, Payload: raw}
	if err := h.eng.Handle(ev); err != nil {
		h.t.Fatalf("Handle(%s): %v", kind, err)
	}
}

func (h *harness) log() ([]shadow.Entry, []record.Note) {
	h.t.Helper()
	entries, err := h.eng.Repo.Log(0)
	if err != nil {
		h.t.Fatalf("Log: %v", err)
	}
	notes := make([]record.Note, len(entries))
	for i, e := range entries {
		if err := json.Unmarshal([]byte(e.Note), &notes[i]); err != nil {
			h.t.Fatalf("entry %d note %q: %v", i, e.Note, err)
		}
	}
	return entries, notes
}

func hasFile(files []shadow.FileStat, path string) bool {
	for _, f := range files {
		if f.Path == path {
			return true
		}
	}
	return false
}

func TestTurnLifecycle(t *testing.T) {
	h := newHarness(t)

	// An edit made before the agent's turn should be recorded as a gap, not blamed on the agent.
	writeFile(t, h.dir, "notes.txt", "todo\n")

	h.send(event.Prompt, event.PromptPayload{Text: "add a greeting\n# keep it short"})
	writeFile(t, h.dir, "main.go", "package main\n\nfunc greet() string { return \"hi\" }\n")
	h.send(event.ToolCall, event.ToolPayload{Name: "Edit"})
	h.send(event.ToolResult, event.ToolPayload{Name: "Edit"})
	h.send(event.Decision, event.DecisionPayload{What: "Put greet in main.go", Why: "project is a single file"})
	h.send(event.TurnEnd, event.TurnEndPayload{Summary: "Added greet()."})

	entries, notes := h.log()
	if len(entries) != 3 {
		t.Fatalf("want 3 commits (turn, gap, baseline), got %d", len(entries))
	}
	if notes[0].Kind != record.Turn || notes[1].Kind != record.Gap || notes[2].Kind != record.Baseline {
		t.Fatalf("kinds = %s, %s, %s", notes[0].Kind, notes[1].Kind, notes[2].Kind)
	}

	turn := notes[0]
	if turn.Turn != 1 || turn.Agent != "test-agent" || turn.Session != "s1" {
		t.Errorf("turn identity = %+v", turn)
	}
	if turn.Prompt != "add a greeting\n# keep it short" {
		t.Errorf("prompt = %q", turn.Prompt)
	}
	if turn.Tools["Edit"] != 1 {
		t.Errorf("tools = %v", turn.Tools)
	}
	if len(turn.Decisions) != 1 || turn.Decisions[0].What != "Put greet in main.go" {
		t.Errorf("decisions = %+v", turn.Decisions)
	}
	if !hasFile(entries[0].Files, "main.go") || hasFile(entries[0].Files, "notes.txt") {
		t.Errorf("turn files = %+v", entries[0].Files)
	}
	if !hasFile(entries[1].Files, "notes.txt") {
		t.Errorf("gap files = %+v", entries[1].Files)
	}

	// The commit message itself should read well in plain git log, including "#" lines.
	out, err := exec.Command("git", "--git-dir="+h.eng.Repo.GitDir, "log", "-1", "--format=%B").Output()
	if err != nil {
		t.Fatal(err)
	}
	msg := string(out)
	for _, want := range []string{"add a greeting\n", "  # keep it short", "- Put greet in main.go", "Tools: Edit×1", "Alog-Turn: 1"} {
		if !strings.Contains(msg, want) {
			t.Errorf("commit message missing %q:\n%s", want, msg)
		}
	}

	// Every event lands in the session log, numbered by turn.
	f, err := os.Open(filepath.Join(h.eng.Store.EventsDir(), "s1.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var lines int
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var ev event.Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatalf("bad event line %q: %v", sc.Text(), err)
		}
		if ev.Turn != 1 || ev.ID == "" || ev.TS.IsZero() {
			t.Errorf("event not normalised: %+v", ev)
		}
		lines++
	}
	if lines != 5 {
		t.Errorf("want 5 events logged, got %d", lines)
	}
}

func TestTurnWithoutChangesIsStillRecorded(t *testing.T) {
	h := newHarness(t)
	h.send(event.Prompt, event.PromptPayload{Text: "what does main.go do?"})
	h.send(event.TurnEnd, event.TurnEndPayload{Summary: "It is an empty package."})

	entries, notes := h.log()
	if len(entries) != 2 || notes[0].Kind != record.Turn {
		t.Fatalf("want turn + baseline, got %d entries", len(entries))
	}
	if len(entries[0].Files) != 0 || notes[0].Summary != "It is an empty package." {
		t.Errorf("turn = %+v files=%v", notes[0], entries[0].Files)
	}
}

func TestDecisionAfterTurnEndAmendsLastTurn(t *testing.T) {
	h := newHarness(t)
	h.send(event.Prompt, event.PromptPayload{Text: "rename main"})
	writeFile(t, h.dir, "main.go", "package app\n")
	h.send(event.TurnEnd, nil)
	h.send(event.Decision, event.DecisionPayload{What: "Renamed package to app", Revisit: "if a binary is needed"})

	_, notes := h.log()
	if len(notes[0].Decisions) != 1 || notes[0].Decisions[0].Revisit != "if a binary is needed" {
		t.Errorf("late decision not attached: %+v", notes[0].Decisions)
	}
}

func TestNewPromptClosesUnfinishedTurn(t *testing.T) {
	h := newHarness(t)
	h.send(event.Prompt, event.PromptPayload{Text: "first"})
	writeFile(t, h.dir, "a.txt", "a\n")
	h.send(event.Prompt, event.PromptPayload{Text: "second"})
	writeFile(t, h.dir, "b.txt", "b\n")
	h.send(event.TurnEnd, nil)

	entries, notes := h.log()
	if len(entries) != 3 {
		t.Fatalf("want 2 turns + baseline, got %d", len(entries))
	}
	if notes[0].Turn != 2 || !hasFile(entries[0].Files, "b.txt") {
		t.Errorf("turn 2 = %+v %v", notes[0], entries[0].Files)
	}
	if notes[1].Turn != 1 || !hasFile(entries[1].Files, "a.txt") {
		t.Errorf("turn 1 = %+v %v", notes[1], entries[1].Files)
	}
}

func TestShadowRepoIgnoresAlogDirAndRespectsGitignore(t *testing.T) {
	h := newHarness(t)
	writeFile(t, h.dir, ".gitignore", "build/\n")
	writeFile(t, h.dir, "build/out.bin", "x")
	h.send(event.Prompt, event.PromptPayload{Text: "build it"})
	h.send(event.TurnEnd, nil)

	entries, _ := h.log()
	for _, e := range entries {
		for _, f := range e.Files {
			if strings.HasPrefix(f.Path, ".alog/") || strings.HasPrefix(f.Path, "build/") {
				t.Errorf("shadow repo tracked %s", f.Path)
			}
		}
	}
}

func TestTurnRecordsProjectGit(t *testing.T) {
	requireGit(t)
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	writeFile(t, dir, "a.txt", "a\n")
	git("add", "a.txt")
	git("commit", "-q", "-m", "first")
	before := git("rev-parse", "HEAD")

	eng, err := engine.Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, dir: dir, eng: eng}
	h.send(event.Prompt, event.PromptPayload{Text: "commit the change"})
	writeFile(t, dir, "a.txt", "b\n")
	git("commit", "-q", "-am", "agent commit")
	after := git("rev-parse", "HEAD")
	h.send(event.TurnEnd, nil)

	_, notes := h.log()
	n := notes[0]
	if n.GitBefore == nil || n.GitBefore.Branch != "main" || n.GitBefore.Head != before {
		t.Errorf("git_before = %+v, want main@%s", n.GitBefore, before)
	}
	if n.GitAfter == nil || n.GitAfter.Head != after {
		t.Errorf("git_after = %+v, want %s", n.GitAfter, after)
	}
	if notes[len(notes)-1].GitAfter == nil {
		t.Error("baseline has no git ref")
	}
}

func TestNoGitRefOutsideGit(t *testing.T) {
	h := newHarness(t) // temp dir, not a git repo
	h.send(event.Prompt, event.PromptPayload{Text: "x"})
	h.send(event.TurnEnd, nil)
	_, notes := h.log()
	if notes[0].GitBefore != nil || notes[0].GitAfter != nil {
		t.Errorf("unexpected git refs: %+v %+v", notes[0].GitBefore, notes[0].GitAfter)
	}
}

func TestOpenOutsideProject(t *testing.T) {
	_, err := engine.Open(t.TempDir())
	if !errors.Is(err, store.ErrNotInitialized) {
		t.Fatalf("want ErrNotInitialized, got %v", err)
	}
}

func TestInvalidEventsRejected(t *testing.T) {
	h := newHarness(t)
	if err := h.eng.Handle(event.Event{Session: "s1", Kind: event.Prompt}); err == nil {
		t.Error("event without agent accepted")
	}
	if err := h.eng.Handle(event.Event{Agent: "a", Session: "s1", Kind: "bogus"}); err == nil {
		t.Error("unknown kind accepted")
	}
	if err := h.eng.Handle(event.Event{Agent: "a", Session: "s1", Kind: event.Decision}); err == nil {
		t.Error("decision without payload accepted")
	}
}

func TestSecretsAreRedactedBeforeStorage(t *testing.T) {
	h := newHarness(t)
	key := "sk-ant-api03-" + strings.Repeat("x", 30)
	h.send(event.Prompt, event.PromptPayload{Text: "use this key " + key})
	h.send(event.ToolCall, event.ToolPayload{Name: "Bash", Input: json.RawMessage(`{"command":"curl -H 'Authorization: Bearer ` + strings.Repeat("y", 24) + `' api"}`)})
	h.send(event.TurnEnd, event.TurnEndPayload{Summary: "done"})

	entries, notes := h.log()
	if strings.Contains(notes[0].Prompt, key) || !strings.Contains(notes[0].Prompt, "[REDACTED:api-key]") {
		t.Errorf("note prompt = %q", notes[0].Prompt)
	}
	msg, _ := os.ReadFile(filepath.Join(h.dir, ".alog", "events", "s1.jsonl"))
	if strings.Contains(string(msg), key) || strings.Contains(string(msg), strings.Repeat("y", 24)) {
		t.Errorf("event log leaks a secret:\n%s", msg)
	}
	if strings.Contains(entries[0].Note, key) {
		t.Error("note leaks the key")
	}
}

func TestOnTurnEndAndSetExtracted(t *testing.T) {
	h := newHarness(t)
	var ended []string
	h.eng.OnTurnEnd = func(hash string, n record.Note) { ended = append(ended, hash) }

	h.send(event.Prompt, event.PromptPayload{Text: "first"})
	h.send(event.Decision, event.DecisionPayload{What: "logged by the agent"})
	h.send(event.TurnEnd, nil)
	h.send(event.Prompt, event.PromptPayload{Text: "second"}) // a newer turn is open while we extract
	if len(ended) != 1 {
		t.Fatalf("OnTurnEnd calls = %v", ended)
	}
	first := ended[0]

	inferred := []event.DecisionPayload{{What: "inferred one", Source: "model:test", Evidence: "because"}}
	if err := h.eng.SetExtracted(first, "model:test", inferred); err != nil {
		t.Fatal(err)
	}
	// Running again replaces the inferred decisions and keeps the agent's.
	inferred = []event.DecisionPayload{{What: "inferred again", Source: "model:test"}}
	if err := h.eng.SetExtracted(first, "model:test", inferred); err != nil {
		t.Fatal(err)
	}
	e, err := h.eng.Repo.Entry(first)
	if err != nil {
		t.Fatal(err)
	}
	n := record.Parse(e.Note)
	if n.Extracted != "model:test" || len(n.Decisions) != 2 || n.Decisions[0].What != "logged by the agent" || n.Decisions[1].What != "inferred again" {
		t.Errorf("note = %+v", n)
	}

	// The open turn is untouched, and ending it doesn't overwrite the first.
	h.send(event.TurnEnd, nil)
	_, notes := h.log()
	if len(notes[0].Decisions) != 0 || notes[0].Prompt != "second" {
		t.Errorf("second turn = %+v", notes[0])
	}

	// Extracted decisions are in the event log, tagged with their turn.
	events, _ := h.eng.Store.ReadEvents("s1")
	count := 0
	for _, ev := range events {
		if ev.Kind == event.Decision && ev.Turn == 1 {
			count++
		}
	}
	if count != 3 { // the agent's own + one per SetExtracted run
		t.Errorf("decision events for turn 1 = %d", count)
	}

	entries, _ := h.eng.Repo.Log(0)
	if err := h.eng.SetExtracted(entries[len(entries)-1].Hash, "x", nil); err == nil { // the baseline
		t.Error("extracting into a non-turn snapshot should fail")
	}
}

func TestAgentMessageBecomesSummary(t *testing.T) {
	h := newHarness(t)
	h.send(event.Prompt, event.PromptPayload{Text: "x"})
	h.send(event.AgentMessage, event.AgentMessagePayload{Text: "thinking about it", Thinking: true})
	h.send(event.AgentMessage, event.AgentMessagePayload{Text: "first reply"})
	h.send(event.AgentMessage, event.AgentMessagePayload{Text: "final reply"})
	h.send(event.TurnEnd, nil)
	_, notes := h.log()
	if notes[0].Summary != "final reply" {
		t.Errorf("summary = %q", notes[0].Summary)
	}
}

func TestSkipIfUnchanged(t *testing.T) {
	h := newHarness(t)
	skip := event.TurnEndPayload{SkipIfUnchanged: true}

	h.send(event.TurnStart, nil)
	h.send(event.TurnEnd, skip) // nothing happened: no turn
	h.send(event.TurnStart, nil)
	writeFile(t, h.dir, "main.go", "package main // edited\n")
	h.send(event.TurnEnd, skip) // a change: recorded as turn 1
	h.send(event.TurnStart, nil)
	h.send(event.Decision, event.DecisionPayload{What: "keep it"})
	h.send(event.TurnEnd, skip) // a decision but no change: still recorded

	_, notes := h.log()
	if len(notes) != 3 || notes[1].Turn != 1 || notes[0].Turn != 2 || notes[0].Decisions[0].What != "keep it" {
		t.Errorf("notes = %+v", notes)
	}
	s, _ := h.eng.Store.LoadSession("s1")
	if s.Open || s.Turn != 2 || s.UpdatedAt.IsZero() {
		t.Errorf("session = %+v", s)
	}
}

func TestSessionsMostRecentFirst(t *testing.T) {
	h := newHarness(t)
	for _, id := range []string{"a", "b", "c"} {
		ev := event.Event{Agent: "x", Session: id, Kind: event.Prompt}
		if err := h.eng.Handle(ev); err != nil {
			t.Fatal(err)
		}
	}
	ss, err := h.eng.Store.Sessions()
	if err != nil || len(ss) != 3 || ss[0].Session != "c" || ss[2].Session != "a" {
		t.Errorf("sessions = %+v %v", ss, err)
	}
}

func TestEffectsAreFlagged(t *testing.T) {
	h := newHarness(t)
	h.send(event.Prompt, event.PromptPayload{Text: "ship it"})
	h.send(event.ToolCall, event.ToolPayload{Name: "Bash", Input: json.RawMessage(`{"command":"go test ./..."}`)})
	h.send(event.ToolCall, event.ToolPayload{Name: "Bash", Input: json.RawMessage(`{"command":"git push origin main"}`)})
	h.send(event.ToolCall, event.ToolPayload{Name: "mcp__slack__post", Input: json.RawMessage(`{}`)})
	h.send(event.TurnEnd, nil)
	_, notes := h.log()
	fx := notes[0].Effects
	if len(fx) != 2 || fx[0].Label != "git push" || fx[0].Step != 2 || fx[1].Label != "external tool" || fx[1].Step != 3 {
		t.Errorf("effects = %+v", fx)
	}
}

func TestStepSnapshots(t *testing.T) {
	h := newHarness(t)
	h.eng.StepSnapshots = true
	step := func(tool, file, content string) {
		h.send(event.ToolCall, event.ToolPayload{Name: tool})
		if file != "" {
			writeFile(t, h.dir, file, content)
		}
		h.send(event.ToolResult, event.ToolPayload{Name: tool})
	}
	h.send(event.Prompt, event.PromptPayload{Text: "two edits"})
	step("Edit", "a.go", "a\n")  // 1: snapshot
	step("Read", "", "")         // 2: read-only, skipped
	step("Bash", "", "")         // 3: changed nothing, no snapshot
	step("Write", "b.go", "b\n") // 4: snapshot
	h.send(event.TurnEnd, nil)

	entries, notes := h.log()
	snaps := notes[0].StepSnapshots
	if len(snaps) != 2 || snaps[1] == "" || snaps[4] == "" {
		t.Fatalf("step snapshots = %v", snaps)
	}
	// The main history is unchanged: the turn commit holds both files.
	if !hasFile(entries[0].Files, "a.go") || !hasFile(entries[0].Files, "b.go") {
		t.Errorf("turn files = %+v", entries[0].Files)
	}
	if len(entries) != 2 {
		t.Errorf("step snapshots must not be on the main history: %d entries", len(entries))
	}
	// Step 4 is chained after step 1 and only adds b.go.
	s4, err := h.eng.Repo.Entry(snaps[4])
	if err != nil {
		t.Fatal(err)
	}
	n4 := record.Parse(s4.Note)
	if n4.Kind != record.Step || n4.Step != 4 || n4.Tool != "Write" || len(s4.Files) != 1 || s4.Files[0].Path != "b.go" {
		t.Errorf("step 4 = %+v %+v", n4, s4.Files)
	}
}

func TestRewindAndUndo(t *testing.T) {
	h := newHarness(t) // baseline: main.go
	h.send(event.Prompt, event.PromptPayload{Text: "add files"})
	writeFile(t, h.dir, "main.go", "package main // v2\n")
	writeFile(t, h.dir, "pkg/new/file.go", "package new\n")
	h.send(event.TurnEnd, nil)
	writeFile(t, h.dir, "main.go", "package main // v3 unsaved\n")
	writeFile(t, h.dir, "ignored.log", "keep me\n")
	writeFile(t, h.dir, ".gitignore", "*.log\n")

	entries, _ := h.log()
	baseline := entries[len(entries)-1].Hash
	res, err := h.eng.Rewind(baseline)
	if err != nil {
		t.Fatal(err)
	}
	if res.Saved == "" || res.Commit == "" {
		t.Fatalf("result = %+v", res)
	}
	read := func(name string) string { b, _ := os.ReadFile(filepath.Join(h.dir, name)); return string(b) }
	if read("main.go") != "package main\n" {
		t.Errorf("main.go = %q", read("main.go"))
	}
	if _, err := os.Stat(filepath.Join(h.dir, "pkg")); !os.IsNotExist(err) {
		t.Error("pkg/new/file.go and its empty folders should be gone")
	}
	if read("ignored.log") != "keep me\n" {
		t.Error("ignored files must not be touched")
	}
	_, notes := h.log()
	if notes[0].Kind != record.Rewind || notes[0].Target != baseline || notes[1].Kind != record.Gap {
		t.Errorf("history = %+v / %+v", notes[0], notes[1])
	}

	// Undo: rewind to the state saved before the rewind.
	if _, err := h.eng.Rewind(res.Saved); err != nil {
		t.Fatal(err)
	}
	if read("main.go") != "package main // v3 unsaved\n" || read("pkg/new/file.go") != "package new\n" {
		t.Errorf("undo didn't restore: main.go=%q", read("main.go"))
	}
}

func TestInitForkRecordsOrigin(t *testing.T) {
	requireGit(t)
	dir := t.TempDir()
	writeFile(t, dir, "a.txt", "a\n")
	eng, err := engine.InitFork(dir, "/src/proj@abc1234")
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := eng.Repo.Log(0)
	if n := record.Parse(entries[0].Note); n.Kind != record.Baseline || n.ForkOf != "/src/proj@abc1234" {
		t.Errorf("baseline = %+v", n)
	}
}

func TestEffectsSince(t *testing.T) {
	h := newHarness(t)
	h.eng.StepSnapshots = true
	push := json.RawMessage(`{"command":"git push"}`)
	h.send(event.Prompt, event.PromptPayload{Text: "one"})
	h.send(event.ToolCall, event.ToolPayload{Name: "Bash", Input: push}) // step 1: effect
	h.send(event.ToolCall, event.ToolPayload{Name: "Edit"})              // step 2
	writeFile(t, h.dir, "x.go", "x\n")
	h.send(event.ToolResult, event.ToolPayload{Name: "Edit"})
	h.send(event.ToolCall, event.ToolPayload{Name: "Bash", Input: push}) // step 3: effect
	h.send(event.TurnEnd, nil)
	h.send(event.Prompt, event.PromptPayload{Text: "two"})
	h.send(event.ToolCall, event.ToolPayload{Name: "Bash", Input: push})
	h.send(event.TurnEnd, nil)

	entries, notes := h.log()
	count := func(fx []engine.TurnEffects) int {
		c := 0
		for _, t := range fx {
			c += len(t.Note.Effects)
		}
		return c
	}
	baseline := entries[len(entries)-1].Hash
	if c := count(engine.EffectsSince(entries, baseline, notes[len(notes)-1])); c != 3 {
		t.Errorf("since baseline = %d, want 3", c)
	}
	if c := count(engine.EffectsSince(entries, entries[1].Hash, notes[1])); c != 1 {
		t.Errorf("since turn 1 = %d, want 1", c)
	}
	step2, _ := h.eng.Repo.Entry(notes[1].StepSnapshots[2])
	if c := count(engine.EffectsSince(entries, step2.Hash, record.Parse(step2.Note))); c != 2 {
		t.Errorf("since turn 1 step 2 = %d, want 2 (step 3 and turn 2)", c)
	}
}
