package claudecode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"alog/internal/adapter/hookio"
	"alog/internal/event"
)

func translate(t *testing.T, in map[string]any) *event.Event {
	t.Helper()
	in["session_id"] = "sess-1"
	in["cwd"] = "/proj"
	raw, _ := json.Marshal(in)
	ev, err := Translate(raw)
	if err != nil {
		t.Fatalf("Translate: %v", err)
	}
	return ev
}

func TestTranslate(t *testing.T) {
	ev := translate(t, map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "fix the bug"})
	if ev.Kind != event.Prompt || ev.Agent != AgentName || ev.Session != "sess-1" || ev.Cwd != "/proj" {
		t.Fatalf("prompt event = %+v", ev)
	}
	var p event.PromptPayload
	_ = json.Unmarshal(ev.Payload, &p)
	if p.Text != "fix the bug" {
		t.Errorf("prompt text = %q", p.Text)
	}

	ev = translate(t, map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Edit",
		"tool_use_id": "toolu_1", "tool_input": map[string]any{"file_path": "a.go"}})
	var tp event.ToolPayload
	_ = json.Unmarshal(ev.Payload, &tp)
	if ev.Kind != event.ToolCall || tp.Name != "Edit" || tp.ID != "toolu_1" || !strings.Contains(string(tp.Input), "a.go") {
		t.Errorf("tool call = %+v %+v", ev, tp)
	}

	ev = translate(t, map[string]any{"hook_event_name": "PostToolUseFailure", "tool_name": "Bash", "error": "exit 1"})
	tp = event.ToolPayload{}
	_ = json.Unmarshal(ev.Payload, &tp)
	if ev.Kind != event.ToolResult || tp.Error != "exit 1" {
		t.Errorf("tool failure = %+v %+v", ev, tp)
	}

	ev = translate(t, map[string]any{"hook_event_name": "Stop", "last_assistant_message": "Done: fixed it."})
	var te event.TurnEndPayload
	_ = json.Unmarshal(ev.Payload, &te)
	if ev.Kind != event.TurnEnd || te.Summary != "Done: fixed it." {
		t.Errorf("stop = %+v %+v", ev, te)
	}

	if ev := translate(t, map[string]any{"hook_event_name": "Notification"}); ev != nil {
		t.Errorf("unused hook should be ignored, got %+v", ev)
	}
	if _, err := Translate([]byte(`{"hook_event_name":"Stop"}`)); err == nil {
		t.Error("missing session_id accepted")
	}
}

func TestLargeToolOutputIsClipped(t *testing.T) {
	big := strings.Repeat("x", 100_000)
	ev := translate(t, map[string]any{"hook_event_name": "PostToolUse", "tool_name": "Read", "tool_response": big})
	if len(ev.Payload) > hookio.MaxRaw+500 {
		t.Fatalf("payload not clipped: %d bytes", len(ev.Payload))
	}
	if !strings.Contains(string(ev.Payload), `"truncated":true`) {
		t.Errorf("payload = %s", ev.Payload)
	}
}

func TestStopFallsBackToTranscript(t *testing.T) {
	dir := t.TempDir()
	transcript := filepath.Join(dir, "t.jsonl")
	lines := []string{
		`{"type":"user","message":{"role":"user","content":"hi"}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"first answer"}]}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"thinking","thinking":"hmm"},{"type":"tool_use","name":"Edit"}]}}`,
		`not json`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"final answer"}]}}`,
		`{"type":"system","message":{}}`,
	}
	if err := os.WriteFile(transcript, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	ev := translate(t, map[string]any{"hook_event_name": "Stop", "transcript_path": transcript})
	var te event.TurnEndPayload
	_ = json.Unmarshal(ev.Payload, &te)
	if te.Summary != "final answer" {
		t.Errorf("summary = %q", te.Summary)
	}
}

func TestInstallKeepsOtherSettingsAndIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".claude", "settings.local.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	existing := `{
  "permissions": {"allow": ["Bash(go test:*)"]},
  "hooks": {"PostToolUse": [{"matcher": "Edit", "hooks": [{"type": "command", "command": "gofmt -w"}]}]}
}`
	if err := os.WriteFile(path, []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 2; i++ {
		if err := Install(path, Command("/usr/local/bin/alog"), true); err != nil {
			t.Fatal(err)
		}
	}
	settings, err := hookio.ReadJSON(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := settings["permissions"]; !ok {
		t.Error("permissions lost")
	}
	hooks := settings["hooks"].(map[string]any)
	for _, ev := range Events {
		if n := countAlog(hooks[ev]); n != 1 {
			t.Errorf("%s: %d alog hooks, want 1", ev, n)
		}
	}
	if !strings.Contains(mustJSON(hooks["PostToolUse"]), "gofmt -w") {
		t.Error("user's own PostToolUse hook lost")
	}
	if _, err := os.Stat(path + ".bak"); err != nil {
		t.Error("no backup written")
	}

	if err := Uninstall(path, true); err != nil {
		t.Fatal(err)
	}
	settings, _ = hookio.ReadJSON(path)
	hooks = settings["hooks"].(map[string]any)
	if len(hooks) != 1 || !strings.Contains(mustJSON(hooks["PostToolUse"]), "gofmt -w") {
		t.Errorf("after uninstall hooks = %s", mustJSON(hooks))
	}
}

func TestInstallRefusesInvalidJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	_ = os.WriteFile(path, []byte("{ not json"), 0o644)
	if err := Install(path, "alog hook claude-code", false); err == nil {
		t.Fatal("overwrote an invalid settings file")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "{ not json" {
		t.Error("invalid settings file was modified")
	}
}

func TestCommandQuotesPaths(t *testing.T) {
	if got := Command("/opt/alog"); got != "/opt/alog hook claude-code" {
		t.Errorf("got %q", got)
	}
	if got := Command("/Users/me/my tools/alog"); got != "'/Users/me/my tools/alog' hook claude-code" {
		t.Errorf("got %q", got)
	}
}

func countAlog(v any) int {
	n := 0
	for _, g := range hookio.AsList(v) {
		for _, h := range hookio.AsList(g.(map[string]any)["hooks"]) {
			if cmd, _ := h.(map[string]any)["command"].(string); strings.Contains(cmd, HookMarker) {
				n++
			}
		}
	}
	return n
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestTurnTextReadsOneTurn(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "t.jsonl")
	line := func(ts, typ string, side bool, content string) string {
		return mustJSON(map[string]any{"type": typ, "isSidechain": side, "timestamp": ts,
			"message": map[string]any{"role": typ, "content": json.RawMessage(content)}})
	}
	lines := []string{
		line("2026-11-30T10:00:00Z", "assistant", false, `[{"type":"text","text":"previous turn"}]`),
		line("2026-11-30T10:05:01Z", "user", false, `"the prompt"`),
		line("2026-11-30T10:05:02Z", "assistant", false, `[{"type":"thinking","thinking":"","signature":"x"},{"type":"text","text":"I'll use A because B."}]`),
		line("2026-11-30T10:05:03Z", "assistant", true, `[{"type":"text","text":"subagent chatter"}]`),
		line("2026-11-30T10:05:04Z", "assistant", false, `[{"type":"tool_use","name":"Edit"}]`),
		line("2026-11-30T10:05:09Z", "assistant", false, `[{"type":"text","text":"Done."}]`),
		`not json`,
		line("2026-11-30T10:09:00Z", "assistant", false, `[{"type":"text","text":"next turn"}]`),
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	start, _ := time.Parse(time.RFC3339, "2026-11-30T10:05:00Z")
	end, _ := time.Parse(time.RFC3339, "2026-11-30T10:05:08Z") // Done. was written just after Stop's clock
	got := TurnText(path, start, end)
	if got != "I'll use A because B.\n\nDone." {
		t.Errorf("TurnText = %q", got)
	}
	if TurnText(filepath.Join(dir, "missing"), start, end) != "" {
		t.Error("missing transcript should give empty text")
	}
}

func TestTurnEndCarriesTranscript(t *testing.T) {
	for _, hook := range []string{"Stop", "SessionEnd"} {
		ev := translate(t, map[string]any{"hook_event_name": hook, "transcript_path": "/tmp/t.jsonl", "last_assistant_message": "x"})
		var p event.TurnEndPayload
		_ = json.Unmarshal(ev.Payload, &p)
		if p.Transcript != "/tmp/t.jsonl" {
			t.Errorf("%s payload = %s", hook, ev.Payload)
		}
	}
}

// Each turn lists the tools its agent called, so capture can tell a turn the
// agent saved with alog's tools.
func TestTurnsListTheirTools(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	lines := []string{
		`{"type":"user","timestamp":"2026-12-08T10:00:00Z","message":{"content":"Explore $29"}}`,
		`{"type":"assistant","timestamp":"2026-12-08T10:00:01Z","message":{"content":[{"type":"tool_use","name":"mcp__alog__checkpoint","input":{}}]}}`,
		`{"type":"user","timestamp":"2026-12-08T10:00:02Z","message":{"content":[{"type":"tool_result","content":"Saved"}]}}`,
		`{"type":"assistant","timestamp":"2026-12-08T10:00:03Z","message":{"content":[{"type":"text","text":"Saved it."}]}}`,
		`{"type":"user","timestamp":"2026-12-08T10:01:00Z","message":{"content":"And annual?"}}`,
		`{"type":"assistant","timestamp":"2026-12-08T10:01:01Z","message":{"content":[{"type":"text","text":"$290."}]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	turns := Turns(path)
	if len(turns) != 2 || strings.Join(turns[0].Tools, ",") != "mcp__alog__checkpoint" || len(turns[1].Tools) != 0 || turns[0].Reply != "Saved it." {
		t.Fatalf("turns: %+v", turns)
	}
}
