package vscode

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"alog/internal/config"
	"alog/internal/engine"
	"alog/internal/event"
)

// TestJavaScript runs the extension's Node tests: the formatting, and the
// extension against a mock VS Code API with a real alog binary and project.
func TestJavaScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "alog")
	if out, err := exec.Command("go", "build", "-o", bin, "alog/cmd/alog").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	// A project with one turn that changed line 2 and logged a decision.
	proj := filepath.Join(tmp, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(s string) {
		if err := os.WriteFile(filepath.Join(proj, "app.go"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a\nb\nc\n")
	eng, err := engine.Init(proj)
	if err != nil {
		t.Fatal(err)
	}
	cfg := `{"extract":{"provider":"` + config.ProviderOff + `"}}`
	if err := os.WriteFile(filepath.Join(eng.Store.Dir(), config.FileName), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	send := func(kind event.Kind, payload any) {
		raw, _ := json.Marshal(payload)
		if err := eng.Handle(event.Event{Agent: "claude-code", Session: "sess-1", Kind: kind, Payload: raw}); err != nil {
			t.Fatal(err)
		}
	}
	send(event.Prompt, event.PromptPayload{Text: "make b bold"})
	write("a\nB!\nc\n")
	send(event.Decision, event.DecisionPayload{What: "Uppercase b", Why: "emphasis", Files: []string{"app.go"}})
	send(event.TurnEnd, event.TurnEndPayload{Summary: "done"})

	cmd := exec.Command(node, "--test", "format.test.js", "extension.test.js")
	cmd.Env = append(os.Environ(), "ALOG_BIN="+bin, "ALOG_PROJECT="+proj)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node tests failed: %v\n%s", err, out)
	}
}
