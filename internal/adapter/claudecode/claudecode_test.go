package claudecode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	if len(ev.Payload) > maxRaw+500 {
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
	settings, err := readSettings(path)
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
	settings, _ = readSettings(path)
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
	for _, g := range asList(v) {
		for _, h := range asList(g.(map[string]any)["hooks"]) {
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
