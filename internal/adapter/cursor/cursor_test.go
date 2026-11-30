package cursor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"alog/internal/adapter/hookio"
	"alog/internal/event"
)

func translate(t *testing.T, in map[string]any) []event.Event {
	t.Helper()
	in["conversation_id"] = "conv-1"
	in["workspace_roots"] = []string{"/proj"}
	raw, _ := json.Marshal(in)
	evs, err := Translate(raw)
	if err != nil {
		t.Fatalf("Translate: %v", err)
	}
	return evs
}

func TestTranslate(t *testing.T) {
	evs := translate(t, map[string]any{"hook_event_name": "beforeSubmitPrompt", "prompt": "add tests"})
	if len(evs) != 1 || evs[0].Kind != event.Prompt || evs[0].Session != "conv-1" || evs[0].Cwd != "/proj" || evs[0].Agent != AgentName {
		t.Fatalf("prompt = %+v", evs)
	}

	evs = translate(t, map[string]any{"hook_event_name": "postToolUse", "tool_name": "Shell", "tool_use_id": "t1",
		"tool_input": map[string]any{"command": "go test"}, "tool_output": `{"exit":0}`, "cwd": "/proj/sub"})
	if len(evs) != 2 || evs[0].Kind != event.ToolCall || evs[1].Kind != event.ToolResult || evs[0].Cwd != "/proj/sub" {
		t.Fatalf("postToolUse = %+v", evs)
	}
	var out event.ToolPayload
	_ = json.Unmarshal(evs[1].Payload, &out)
	if string(out.Output) != `{"exit":0}` {
		t.Errorf("tool_output should be unwrapped from its string: %s", out.Output)
	}

	evs = translate(t, map[string]any{"hook_event_name": "postToolUseFailure", "tool_name": "Shell", "failure_type": "timeout"})
	_ = json.Unmarshal(evs[1].Payload, &out)
	if out.Error != "timeout" {
		t.Errorf("failure = %s", evs[1].Payload)
	}

	evs = translate(t, map[string]any{"hook_event_name": "afterAgentThought", "text": "maybe Redis?"})
	var msg event.AgentMessagePayload
	_ = json.Unmarshal(evs[0].Payload, &msg)
	if evs[0].Kind != event.AgentMessage || !msg.Thinking || msg.Text != "maybe Redis?" {
		t.Errorf("thought = %+v", evs[0])
	}

	evs = translate(t, map[string]any{"hook_event_name": "stop", "status": "completed", "transcript_path": "/t.jsonl"})
	if len(evs) != 1 || evs[0].Kind != event.TurnEnd {
		t.Errorf("stop = %+v", evs)
	}

	if evs := translate(t, map[string]any{"hook_event_name": "beforeShellExecution", "command": "ls"}); evs != nil {
		t.Errorf("permission hooks must be ignored: %+v", evs)
	}
	if _, err := Translate([]byte(`{"hook_event_name":"stop"}`)); err == nil {
		t.Error("missing conversation_id should fail")
	}
}

func TestResponse(t *testing.T) {
	if string(Response(HookEventName([]byte(`{"hook_event_name":"beforeSubmitPrompt"}`)))) != "{\"continue\":true}\n" {
		t.Error("beforeSubmitPrompt must be answered with continue:true")
	}
	if Response("stop") != nil || Response("afterAgentResponse") != nil {
		t.Error("observing hooks print nothing")
	}
}

func TestInstall(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".cursor", "hooks.json")
	mine := `{"version":1,"hooks":{"afterFileEdit":[{"command":".cursor/hooks/format.sh"}],"stop":[{"command":"say done"}]}}`
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}
	for range 2 { // idempotent
		if err := Install(path, Command("/usr/local/bin/alog"), false); err != nil {
			t.Fatal(err)
		}
	}
	cfg, _ := hookio.ReadJSON(path)
	hooks := cfg["hooks"].(map[string]any)
	if n := len(hookio.AsList(hooks["stop"])); n != 2 {
		t.Errorf("stop hooks = %v (want the user's plus one alog)", hooks["stop"])
	}
	for _, ev := range Events {
		if count(hooks[ev]) != 1 {
			t.Errorf("%s: alog hooks = %d", ev, count(hooks[ev]))
		}
	}
	if _, ok := hooks["preToolUse"]; ok {
		t.Error("permission hooks must not be installed")
	}

	if err := Uninstall(path, false); err != nil {
		t.Fatal(err)
	}
	cfg, _ = hookio.ReadJSON(path)
	hooks = cfg["hooks"].(map[string]any)
	if len(hooks) != 2 || cfg["version"].(float64) != 1 {
		t.Errorf("after uninstall = %v", cfg)
	}
}

func count(v any) int {
	n := 0
	for _, d := range hookio.AsList(v) {
		if cmd, _ := d.(map[string]any)["command"].(string); strings.Contains(cmd, HookMarker) {
			n++
		}
	}
	return n
}
