package index_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"alog/internal/engine"
	"alog/internal/event"
	"alog/internal/index"
)

type proj struct {
	t   *testing.T
	dir string
	eng *engine.Engine
}

func newProj(t *testing.T) *proj {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	eng, err := engine.Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	eng.Now = func() time.Time { clock = clock.Add(time.Minute); return clock }
	return &proj{t, dir, eng}
}

func (p *proj) send(session, agent string, kind event.Kind, payload any) {
	p.t.Helper()
	raw, _ := json.Marshal(payload)
	if err := p.eng.Handle(event.Event{Agent: agent, Session: session, Kind: kind, Payload: raw}); err != nil {
		p.t.Fatal(err)
	}
}

func (p *proj) turn(session, agent, prompt, file string, ds ...event.DecisionPayload) {
	p.t.Helper()
	p.send(session, agent, event.Prompt, event.PromptPayload{Text: prompt})
	if file != "" {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(p.dir, file)), 0o755)
		if err := os.WriteFile(filepath.Join(p.dir, file), []byte(prompt+"\n"), 0o644); err != nil {
			p.t.Fatal(err)
		}
	}
	for _, d := range ds {
		p.send(session, agent, event.Decision, d)
	}
	p.send(session, agent, event.TurnEnd, event.TurnEndPayload{Summary: "done with " + prompt})
}

func (p *proj) load() *index.Index {
	p.t.Helper()
	idx, err := index.Load(p.eng.Repo, p.eng.Store.Dir())
	if err != nil {
		p.t.Fatal(err)
	}
	return idx
}

func prompts(hits []index.Hit) string {
	var out []string
	for _, h := range hits {
		out = append(out, h.Item.Note.Prompt)
	}
	return strings.Join(out, "|")
}

func TestIndexStaysCurrent(t *testing.T) {
	p := newProj(t)
	p.turn("s1", "claude-code", "add rate limiting", "limit.go",
		event.DecisionPayload{What: "Token bucket in middleware", Why: "reusable"})
	idx := p.load()
	if len(idx.Items) != 2 {
		t.Fatalf("items = %d", len(idx.Items))
	}
	if _, err := os.Stat(filepath.Join(p.eng.Store.Dir(), index.FileName)); err != nil {
		t.Fatal("cache file not written")
	}

	// New turns are added incrementally.
	p.turn("s2", "cursor", "write the docs", "README.md")
	idx = p.load()
	if len(idx.Items) != 3 || idx.Items[0].Note.Prompt != "write the docs" {
		t.Fatalf("after a new turn: %+v", idx.Items[0].Note)
	}

	// A note changed later (as extraction does) is picked up.
	first := idx.Items[1].Hash
	err := p.eng.SetExtracted(first, "model:test", []event.DecisionPayload{{What: "In-memory counters", Source: "model:test"}})
	if err != nil {
		t.Fatal(err)
	}
	idx = p.load()
	if got := idx.Items[1].Note.Decisions; len(got) != 2 || got[1].What != "In-memory counters" {
		t.Errorf("changed note not refreshed: %+v", got)
	}

	// A broken cache is rebuilt.
	if err := os.WriteFile(filepath.Join(p.eng.Store.Dir(), index.FileName), []byte("{oops"), 0o644); err != nil {
		t.Fatal(err)
	}
	if idx = p.load(); len(idx.Items) != 3 {
		t.Errorf("rebuild after a broken cache: %d items", len(idx.Items))
	}

	// After a rewind HEAD moves on; history is still linear, still incremental.
	if _, err := p.eng.Rewind(idx.Items[2].Hash); err != nil {
		t.Fatal(err)
	}
	if idx = p.load(); idx.Items[0].Note.Kind != "rewind" {
		t.Errorf("rewind not indexed: %+v", idx.Items[0].Note)
	}
}

func TestSearch(t *testing.T) {
	p := newProj(t)
	p.turn("sess-a", "claude-code", "add rate limiting to login", "auth/limit.go",
		event.DecisionPayload{What: "Token bucket in shared middleware", Why: "other endpoints can reuse it",
			Alternatives: []event.Alternative{{Option: "Redis", RejectedBecause: "new infra"}}})
	p.turn("sess-a", "claude-code", "deploy it", "",
		event.DecisionPayload{What: "Ship today", Source: "model:x"})
	p.send("sess-a", "claude-code", event.Prompt, event.PromptPayload{Text: "push"})
	p.send("sess-a", "claude-code", event.ToolCall, event.ToolPayload{Name: "Bash", Input: json.RawMessage(`{"command":"git push origin main"}`)})
	p.send("sess-a", "claude-code", event.TurnEnd, nil)
	p.turn("sess-b", "cursor", "write docs about the token bucket", "README.md")
	idx := p.load()

	cases := []struct{ q, want string }{
		{"token bucket", "write docs about the token bucket|add rate limiting to login"},
		{`"shared middleware"`, "add rate limiting to login"},
		{"redis", "add rate limiting to login"},                     // rejected alternative
		{"token agent:cursor", "write docs about the token bucket"}, // filter
		{"file:auth/", "add rate limiting to login"},
		{"is:effect", "push"},
		{"git push", "push"}, // the flagged command
		{"is:inferred", "deploy it"},
		{"is:logged kind:turn token", "add rate limiting to login"},
		{"session:sess-b", "write docs about the token bucket"},
		{"nothing-like-this", ""},
	}
	for _, c := range cases {
		if got := prompts(idx.Search(index.ParseQuery(c.q), 0)); got != c.want {
			t.Errorf("search %q = %q, want %q", c.q, got, c.want)
		}
	}

	hits := idx.Search(index.ParseQuery("redis"), 0)
	if len(hits[0].Matches) != 1 || hits[0].Matches[0].Field != "decision" || !strings.Contains(hits[0].Matches[0].Snippet, "rejected Redis") {
		t.Errorf("matches = %+v", hits[0].Matches)
	}
}

func TestParseQuery(t *testing.T) {
	q := index.ParseQuery(`  "Token Bucket" file:SRC/a agent:Cursor is:effect has:inferred kind:turn url:http://x  `)
	if len(q.Words) != 2 || q.Words[0] != "token bucket" || q.Words[1] != "url:http://x" ||
		q.File != "src/a" || q.Agent != "cursor" || !q.Effect || !q.Inferred || q.Kind != "turn" {
		t.Errorf("query = %+v", q)
	}
	if !index.ParseQuery("   ").Empty() {
		t.Error("blank query should be empty")
	}
}
