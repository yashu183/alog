package main

import (
	"encoding/json"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"alog/internal/brain"
	"alog/internal/engine"
	"alog/internal/event"
)

// captureStdout runs f and returns what it printed.
func captureStdout(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	f()
	os.Stdout = old
	w.Close()
	out, _ := io.ReadAll(r)
	return string(out)
}

func TestPromptGuard(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	eng, err := engine.Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	sp, _ := brain.OpenRepoSpace(dir)
	g, _ := sp.NewGraph("login", "")
	turn := func(session, prompt, content string) {
		for _, ev := range []event.Event{
			{Kind: event.Prompt, Payload: json.RawMessage(`{"text":"` + prompt + `"}`)},
			{Kind: event.TurnEnd},
		} {
			if ev.Kind == event.TurnEnd {
				if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			ev.Agent, ev.Session, ev.Cwd = "claude-code", session, dir
			if err := handle(ev, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	turn("s1", "A", "A\n")
	turn("s1", "B", "B\n")
	prompt := event.Event{Agent: "claude-code", Session: "s1", Kind: event.Prompt, Cwd: dir}
	if out := captureStdout(t, func() {
		if guardPrompt(prompt) {
			t.Error("s1 at the head was blocked")
		}
	}); out != "" {
		t.Errorf("nothing should be printed for a session at the head: %q", out)
	}

	nodes, _ := sp.Nodes(g.ID)
	if _, err := eng.Rewind(nodes[0].Snapshot); err != nil { // back to A
		t.Fatal(err)
	}
	var blocked bool
	out := captureStdout(t, func() { blocked = guardPrompt(prompt) })
	var resp map[string]string
	if err := json.Unmarshal([]byte(out), &resp); err != nil || !blocked || resp["decision"] != "block" ||
		!strings.Contains(resp["reason"], `"B"`) || !strings.Contains(resp["reason"], "claude://code/new?q=") {
		t.Fatalf("blocked=%v resp=%q", blocked, out)
	}
	// The link's seed holds A's path, not B's.
	raw := resp["reason"][strings.Index(resp["reason"], "claude://"):]
	link, err := url.Parse(strings.Fields(raw)[0])
	if err != nil || !strings.Contains(link.Query().Get("q"), "## 1. A") || strings.Contains(link.Query().Get("q"), "## 2. B") || link.Query().Get("folder") != eng.Store.Root {
		t.Fatalf("new-session link: %v %q", err, raw)
	}

	// A new session is fine, and "guard": "warn" lets s1 through with a message.
	if guardPrompt(event.Event{Agent: "claude-code", Session: "s2", Kind: event.Prompt, Cwd: dir}) {
		t.Fatal("a new session was blocked")
	}
	cfg := filepath.Join(eng.Store.Dir(), "config.json")
	data, _ := os.ReadFile(cfg)
	if err := os.WriteFile(cfg, []byte(strings.Replace(string(data), `"guard": "block"`, `"guard": "warn"`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	out = captureStdout(t, func() { blocked = guardPrompt(prompt) })
	if blocked || !strings.Contains(out, `"systemMessage"`) {
		t.Fatalf("warn: blocked=%v %q", blocked, out)
	}
}
