package web

import (
	"encoding/json"
	"net/http"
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

func TestCodeNodesInTheWebView(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "app.go")
	if err := os.WriteFile(file, []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	eng, err := engine.Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	sp, _ := brain.OpenRepoSpace(dir)
	g, _ := sp.NewGraph("login", "")
	turn := func(prompt, content string) brain.Node {
		send := func(kind event.Kind, payload any) {
			raw, _ := json.Marshal(payload)
			if err := eng.Handle(event.Event{Agent: "claude-code", Session: "s1", Kind: kind, Payload: raw}); err != nil {
				t.Fatal(err)
			}
		}
		send(event.Prompt, event.PromptPayload{Text: prompt})
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		send(event.TurnEnd, nil)
		cur, _ := sp.Graph(g.ID)
		n, _ := sp.Node(g.ID, cur.Head)
		return n
	}
	a := turn("A", "A\n")
	b := turn("B", "B-secret\n")

	s := &Server{Eng: eng, Home: t.TempDir()}
	ln, err := s.Listen(0)
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	h, host, ok := s.Handler(), "127.0.0.1:"+s.port, call{token: s.token}
	base := "/api/node/repo/" + g.ID + "/"

	_, body := get(t, h, host, base+a.ID)
	plan, _ := body["restore"].(map[string]any)
	if files, _ := plan["files"].([]any); len(files) != 1 || files[0] != "M app.go" {
		t.Fatalf("restore plan: %v", body["restore"])
	}
	// Files only move once the page confirms.
	if code, _ := send(t, h, host, base+a.ID+"/activate", nil, ok); code != http.StatusConflict {
		t.Fatalf("activate a code node unconfirmed: %d", code)
	}
	if data, _ := os.ReadFile(file); string(data) != "B-secret\n" {
		t.Fatal("files moved without confirmation")
	}
	code, body := send(t, h, host, base+a.ID+"/continue", map[string]any{"restore": true}, ok)
	if code != 200 || body["app"] != "code" || body["head"] != a.ID {
		t.Fatalf("continue from A: %d %v", code, body)
	}
	if data, _ := os.ReadFile(file); string(data) != "A\n" {
		t.Fatalf("files after continue: %q", data)
	}
	link, _ := url.Parse(body["link"].(string))
	if link.Scheme != "claude" || link.Host != "code" || link.Query().Get("folder") != eng.Store.Root || strings.Contains(link.Query().Get("q"), "B-secret") {
		t.Fatalf("code link: %v", body["link"])
	}

	// B is an inactive branch now: forget it, through the engine.
	_, body = get(t, h, host, base+b.ID)
	code, body = send(t, h, host, base+b.ID+"/forget", map[string]any{"ids": []string{b.ID}}, ok)
	if code != 200 || body["snapshots"].(float64) < 1 {
		t.Fatalf("forget B: %d %v", code, body)
	}
	out, _ := exec.Command("git", "--git-dir="+eng.Repo.GitDir, "cat-file", "--batch-all-objects", "--batch").Output()
	if strings.Contains(string(out), "B-secret") {
		t.Fatal("B's file is still in the shadow repo")
	}
	// A is the head and its files are on disk: forgetting it is refused.
	if code, body := send(t, h, host, base+a.ID+"/forget", map[string]any{"ids": []string{a.ID}}, ok); code != http.StatusConflict {
		t.Fatalf("forget the head's branch: %d %v", code, body)
	}
}
