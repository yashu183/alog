package brainmcp

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"alog/internal/brain"
	"alog/internal/mcp"
)

// captured is a session with a graph, a chat key, and a fake local model that
// proposes what the test sets and records each checkpoint it reads.
type captured struct {
	*session
	home, key string
	propose   []string

	mu   sync.Mutex
	read chan string // checkpoint ids the model read
}

func newCaptured(t *testing.T) *captured {
	c := &captured{session: &session{t: t}, home: t.TempDir(), read: make(chan string, 10)}
	suggest := func(ctx context.Context, s *brain.Space, gid, nid string) ([]brain.Suggestion, error) {
		c.mu.Lock()
		var list []brain.Suggestion
		for _, p := range c.propose {
			list = append(list, brain.Suggestion{Choice: brain.Choice{Choice: p}, Source: "model:test"})
		}
		c.mu.Unlock()
		got, err := s.Suggest(gid, nid, list)
		c.read <- nid
		return got, err
	}
	c.srv = mcp.Server{Version: "test", Instructions: Instructions, Tools: Tools(c.home, func(string) error { return nil }, suggest)}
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

// modelRead waits for the model to read a checkpoint, or reports it didn't.
func (c *captured) modelRead() bool {
	select {
	case <-c.read:
		return true
	case <-time.After(500 * time.Millisecond):
		return false
	}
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
// decided and the model isn't asked.
func TestDiscussingADecisionDoesntRecordItAgain(t *testing.T) {
	c := newCaptured(t)
	c.decide("Target small physiotherapy clinics with 2-10 practitioners", "title", "Audience: physio clinics")
	c.propose = []string{"Target small physiotherapy clinics with 2-10 practitioners"}

	out := c.decide("Keep targeting small physiotherapy clinics with 2-10 practitioners")
	if !strings.Contains(out, "Already recorded") {
		t.Fatalf("a restated decision was recorded again: %s", out)
	}
	c.checkpoint("Audience check", "We went over the audience again: small physiotherapy clinics with 2-10 practitioners still fit best.")
	if c.modelRead() {
		t.Error("the agent records its decisions itself: the model shouldn't be asked to find them again")
	}
	s, g, _ := c.graph()
	if n := c.count(brain.Decision); n != 1 {
		t.Fatalf("%d decisions, want 1", n)
	}
	if sugg, _ := s.Suggestions(g.ID); len(sugg) != 0 {
		t.Fatalf("suggestions: %+v", sugg)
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

// Options and questions are a checkpoint. The model reads it, but what it
// proposes stays a suggestion: no decision node appears by itself.
func TestBrainstormingRecordsNoDecision(t *testing.T) {
	c := newCaptured(t)
	c.propose = []string{"Maybe target dentists or physiotherapists"}
	c.checkpoint("Audience options", "Options so far: solo trainers, dentists, physiotherapy clinics. Dentists might pay more.",
		"Which segment has the most pain?", "What would clinics pay?")
	if !c.modelRead() {
		t.Fatal("the model should read a checkpoint when the agent recorded no decisions")
	}
	if n := c.count(brain.Decision); n != 0 {
		t.Fatalf("brainstorming made %d decisions", n)
	}
	if n := c.count(brain.Idea); n != 1 {
		t.Fatalf("%d checkpoints, want 1", n)
	}
}

// A checkpoint summing up decisions stays one checkpoint: no decision node,
// and no suggestion repeating what's recorded.
func TestACheckpointDoesntDuplicateDecisions(t *testing.T) {
	c := newCaptured(t)
	c.decide("Target small physiotherapy clinics with 2-10 practitioners", "title", "Audience")
	c.decide("$49 per practitioner per month, minimum 2", "title", "Pricing")
	c.propose = []string{
		"Target small physiotherapy clinics with 2-10 practitioners",
		"$49 per practitioner per month, minimum 2",
		"Building a booking SaaS from scratch",
	}
	c.checkpoint("Plan after pivot", "Booking SaaS for small physio clinics (2-10 practitioners). $49 per practitioner per month, minimum 2.")
	if c.modelRead() {
		t.Error("the model was asked about a checkpoint that only sums up recorded decisions")
	}
	// A later checkpoint with nothing decided in between is read, and its
	// repeats of recorded decisions are dropped.
	c.checkpoint("Next steps", "Interview 10 clinics. Clinics at $49 per practitioner per month, minimum 2.")
	if !c.modelRead() {
		t.Fatal("the model should read a checkpoint after which nothing was decided")
	}
	s, g, _ := c.graph()
	sugg, _ := s.Suggestions(g.ID)
	if len(sugg) != 1 || sugg[0].Choice.Choice != "Building a booking SaaS from scratch" {
		t.Fatalf("suggestions: %+v", sugg)
	}
	if c.count(brain.Decision) != 2 || c.count(brain.Idea) != 2 {
		t.Fatalf("%d decisions and %d checkpoints, want 2 and 2", c.count(brain.Decision), c.count(brain.Idea))
	}
}

// Decisions found after a checkpoint join the graph without the user, and the
// chat goes on saving after them. With confirm set, they wait instead.
func TestFoundDecisionsAreAddedAtOnce(t *testing.T) {
	for _, wait := range []bool{false, true} {
		home := t.TempDir()
		find := func(ctx context.Context, s *brain.Space, gid, nid string) ([]brain.Suggestion, error) {
			return s.Suggest(gid, nid, []brain.Suggestion{{Choice: brain.Choice{Choice: "Use TOML for config"}, Source: "model:test"}})
		}
		accept := Accept(find, func(*brain.Space) bool { return wait })
		s, _ := brain.NewSpace(home, "Claude Code")
		g, _ := s.NewGraph("pgbak", "")
		key, _ := s.IssueKey(g.ID, "", "claude-code")
		cp, _ := s.AddAs(g.ID, key, brain.Node{Title: "Config", Summary: "TOML, no secrets"})

		left, err := accept(context.Background(), s, g.ID, cp.ID)
		if err != nil {
			t.Fatal(err)
		}
		pending, _ := s.Suggestions(g.ID)
		nodes, _ := s.Nodes(g.ID)
		if wait {
			if len(left) != 1 || len(pending) != 1 || len(nodes) != 1 {
				t.Fatalf("confirm on: left %d, pending %d, nodes %d", len(left), len(pending), len(nodes))
			}
			continue
		}
		if len(left) != 0 || len(pending) != 0 || len(nodes) != 2 {
			t.Fatalf("auto: left %d, pending %d, nodes %d", len(left), len(pending), len(nodes))
		}
		if _, err := s.AddAs(g.ID, key, brain.Node{Title: "Errors", Summary: "tag by stage"}); err != nil {
			t.Fatalf("the chat stopped saving after the auto decision: %v", err)
		}
	}
}
