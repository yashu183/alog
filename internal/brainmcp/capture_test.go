package brainmcp

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"alog/internal/brain"
	"alog/internal/mcp"
)

// captured is a Desktop chat with a graph and a chat key. alog never adds
// decisions by itself: only the chat's decide calls record them.
type captured struct {
	*session
	home, key string
}

func newCaptured(t *testing.T) *captured {
	c := &captured{session: &session{t: t}, home: t.TempDir()}
	c.srv = mcp.Server{Version: "test", Instructions: Instructions, Tools: Tools(c.home, func(string) error { return nil })}
	text := c.ok("new_graph", map[string]any{"space": "Startup ideas", "name": "Scheduling SaaS"})
	c.key = keyRe.FindStringSubmatch(text)[1]
	return c
}

func (c *captured) decide(decision string, more ...string) string {
	c.t.Helper()
	args := map[string]any{"key": c.key, "decision": decision}
	for i := 0; i+1 < len(more); i += 2 {
		args[more[i]] = more[i+1]
	}
	return c.ok("decide", args)
}

func (c *captured) checkpoint(title, summary string, questions ...string) string {
	c.t.Helper()
	return c.ok("checkpoint", map[string]any{"key": c.key, "title": title, "summary": summary, "open_questions": questions})
}

func (c *captured) graph() (*brain.Space, brain.Graph, []brain.Node) {
	c.t.Helper()
	s, err := brain.FindSpace(c.home, "Startup ideas")
	if err != nil {
		c.t.Fatal(err)
	}
	g, err := s.Graph("Scheduling SaaS")
	if err != nil {
		c.t.Fatal(err)
	}
	nodes, _ := s.Nodes(g.ID)
	return s, g, nodes
}

func (c *captured) count(kind brain.Kind) int {
	_, _, nodes := c.graph()
	n := 0
	for _, x := range nodes {
		if x.Kind == kind {
			n++
		}
	}
	return n
}

func TestRepeatingADecisionSavesNothing(t *testing.T) {
	c := newCaptured(t)
	first := c.decide("Charge $49 per practitioner per month, minimum 2", "title", "Pricing: per practitioner")
	id := nodeRe.FindStringSubmatch(first)[1]

	again := c.decide("Charge $49 per practitioner per month, minimum 2")
	if !strings.Contains(again, "Already recorded as decision "+id) || !strings.Contains(again, "revises") {
		t.Fatalf("a repeat: %s", again)
	}
	if n := c.count(brain.Decision); n != 1 {
		t.Fatalf("%d decisions, want 1", n)
	}
}

// The conversation goes back over a decision without changing it. If the
// agent records it again in other words, or summarises it, nothing new is
// decided.
func TestDiscussingADecisionDoesntRecordItAgain(t *testing.T) {
	c := newCaptured(t)
	c.decide("Target small physiotherapy clinics with 2-10 practitioners", "title", "Audience: physio clinics")

	out := c.decide("Keep targeting small physiotherapy clinics with 2-10 practitioners")
	if !strings.Contains(out, "Already recorded") {
		t.Fatalf("a restated decision was recorded again: %s", out)
	}
	c.checkpoint("Audience check", "We went over the audience again: small physiotherapy clinics with 2-10 practitioners still fit best.")
	if n := c.count(brain.Decision); n != 1 {
		t.Fatalf("%d decisions, want 1", n)
	}
}

func TestANewDecisionIsRecorded(t *testing.T) {
	c := newCaptured(t)
	c.decide("Charge $49 per practitioner per month", "title", "Pricing")
	out := c.decide("Host on AWS RDS with a signed BAA", "title", "Hosting", "why", "health data")
	if !strings.HasPrefix(out, "Recorded decision ") {
		t.Fatalf("a new decision: %s", out)
	}
	// Same words, a different number: a new decision, not a repeat.
	out = c.decide("Charge $59 per practitioner per month")
	if !strings.HasPrefix(out, "Recorded decision ") {
		t.Fatalf("a changed price was taken for a repeat: %s", out)
	}
	if n := c.count(brain.Decision); n != 3 {
		t.Fatalf("%d decisions, want 3", n)
	}
}

func TestRevisingADecisionKeepsTheOldOneAsHistory(t *testing.T) {
	c := newCaptured(t)
	v1 := nodeRe.FindStringSubmatch(c.decide("Two flat tiers: $19 and $39 per month", "title", "Pricing v1"))[1]
	note := nodeRe.FindStringSubmatch(c.checkpoint("Pivot", "The audience moves to clinics."))[1]

	out := c.decide("$49 per practitioner per month, minimum 2", "title", "Pricing v2", "revises", v1)
	if !strings.Contains(out, "revises "+v1) {
		t.Fatalf("revision: %s", out)
	}
	v2 := nodeRe.FindStringSubmatch(out)[1]
	s, g, nodes := c.graph()
	if len(nodes) != 3 {
		t.Fatalf("%d nodes, want v1, the checkpoint and v2", len(nodes))
	}
	n, _ := s.Node(g.ID, v2)
	if n.Revises != v1 {
		t.Fatalf("v2 revises %q", n.Revises)
	}
	pack, _ := s.Context(g.ID, "")
	for _, want := range []string{"## 1. Pricing v1", "**Replaced by #3.** History, no longer current.", "**Revises #1** (Pricing v1)."} {
		if !strings.Contains(pack.Markdown, want) {
			t.Errorf("context lacks %q:\n%s", want, pack.Markdown)
		}
	}
	// v1 is history now: going back to it is a revision of v2, not a repeat of v1.
	if out := c.decide("Two flat tiers: $19 and $39 per month"); strings.Contains(out, "Already recorded") {
		t.Fatalf("a replaced decision blocked going back to it: %s", out)
	}
	// Only a current decision on this chat's path can be revised.
	for _, bad := range []string{v1, note, "nffffffff"} {
		if text, failed := c.call("decide", map[string]any{"key": c.key, "decision": "Usage-based pricing", "revises": bad}); !failed {
			t.Errorf("revising %s was accepted: %s", bad, text)
		}
	}
}

// Options and questions are a checkpoint, and a checkpoint is only a
// checkpoint: alog doesn't read decisions out of it (the suggested-decisions
// feature is gone), so no decision node appears by itself.
func TestACheckpointAddsNoDecisions(t *testing.T) {
	c := newCaptured(t)
	c.checkpoint("Audience options", "Options so far: solo trainers, dentists, physiotherapy clinics. Dentists might pay more.",
		"Which segment has the most pain?", "What would clinics pay?")
	c.decide("Target small physiotherapy clinics with 2-10 practitioners", "title", "Audience")
	c.checkpoint("Plan after pivot", "Booking SaaS for small physio clinics (2-10 practitioners). We decided on $49 per practitioner per month.")
	time.Sleep(100 * time.Millisecond) // nothing runs in the background any more
	if c.count(brain.Decision) != 1 || c.count(brain.Idea) != 2 {
		t.Fatalf("%d decisions and %d checkpoints, want 1 and 2", c.count(brain.Decision), c.count(brain.Idea))
	}
	s, g, _ := c.graph()
	if _, err := os.Stat(filepath.Join(s.Dir, "graphs", g.ID, "suggestions.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("suggestions.json: %v", err)
	}
}
