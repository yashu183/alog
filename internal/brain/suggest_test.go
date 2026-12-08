package brain

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A suggestion read from C can't be confirmed once C is inactive: that would
// carry C's content into the active branch.
func TestSuggestionsFollowTheActivePath(t *testing.T) {
	s, _ := NewSpace(t.TempDir(), "ideas")
	g, _ := s.NewGraph("pricing", "")
	a := add(t, s, g.ID, "", "A")
	b := add(t, s, g.ID, a.ID, "B")
	c := add(t, s, g.ID, b.ID, "C")

	got, err := s.Suggest(g.ID, c.ID, []Suggestion{
		{Choice: Choice{Choice: "Charge per seat", Rejected: []string{"per project", " "}, Why: "teams grow"}, Evidence: "We settled on seats.", Source: "model:test"},
		{Choice: Choice{Choice: "   "}}, // dropped: empty
		{Choice: Choice{Choice: "Key is ghp_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}},
	})
	if err != nil || len(got) != 2 || len(got[0].Choice.Rejected) != 1 {
		t.Fatalf("suggest: %v %+v", err, got)
	}
	if strings.Contains(got[1].Choice.Choice, "ghp_") {
		t.Fatalf("secret kept: %q", got[1].Choice.Choice)
	}
	// Suggestions are never part of a context.
	if p, _ := s.Context(g.ID, ""); strings.Contains(p.Markdown, "Charge per seat") {
		t.Fatal("an unconfirmed suggestion reached the context")
	}

	// Back to B: C, and what was read from it, are off the active path.
	if _, err := s.Activate(g.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfirmSuggestion(g.ID, got[0].ID, nil); !errors.Is(err, ErrSourceInactive) {
		t.Fatalf("confirm from inactive C: %v", err)
	}
	// Make C active again, then confirming works and adds a decision at the head.
	if _, err := s.Activate(g.ID, c.ID); err != nil {
		t.Fatal(err)
	}
	n, err := s.ConfirmSuggestion(g.ID, got[0].ID, &Choice{Choice: "Charge per seat, with bundles", Why: "teams grow"})
	if err != nil || n.Parent != c.ID || n.Kind != Decision || n.Decision.Choice != "Charge per seat, with bundles" || n.Source != "suggested by model:test" {
		t.Fatalf("confirm: %v %+v", err, n)
	}
	left, _ := s.Suggestions(g.ID)
	if len(left) != 1 || left[0].ID != got[1].ID {
		t.Fatalf("confirmed suggestion should be gone: %+v", left)
	}
	if err := s.DismissSuggestion(g.ID, got[1].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.graphDir(g.ID), "suggestions.json")); !os.IsNotExist(err) {
		t.Fatalf("empty suggestions file should be removed: %v", err)
	}
	if err := s.DismissSuggestion(g.ID, got[1].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("dismiss twice: %v", err)
	}
}

func TestForgetDropsSuggestions(t *testing.T) {
	s, _ := NewSpace(t.TempDir(), "ideas")
	g, _ := s.NewGraph("pricing", "")
	a := add(t, s, g.ID, "", "A")
	b := add(t, s, g.ID, a.ID, "B")
	if _, err := s.Suggest(g.ID, a.ID, []Suggestion{{Choice: Choice{Choice: "keep me"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Suggest(g.ID, b.ID, []Suggestion{{Choice: Choice{Choice: "secret-plan-B"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Forget(g.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	left, _ := s.Suggestions(g.ID)
	if len(left) != 1 || left[0].From != a.ID {
		t.Fatalf("suggestions after forget: %+v", left)
	}
	data, _ := os.ReadFile(filepath.Join(s.graphDir(g.ID), "suggestions.json"))
	if strings.Contains(string(data), "secret-plan-B") {
		t.Fatal("forgotten node's suggestion kept on disk")
	}
	// Suggesting again for a node replaces what was read from it before.
	if _, err := s.Suggest(g.ID, a.ID, []Suggestion{{Choice: Choice{Choice: "new"}}}); err != nil {
		t.Fatal(err)
	}
	if left, _ := s.Suggestions(g.ID); len(left) != 1 || left[0].Choice.Choice != "new" {
		t.Fatalf("re-suggest: %+v", left)
	}
	if _, err := s.Suggest(g.ID, "n-missing", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("suggest for a missing node: %v", err)
	}
}

// Preview shows the user an inactive node's path, which Context refuses.
func TestPreviewInactive(t *testing.T) {
	s, _ := NewSpace(t.TempDir(), "ideas")
	g, _ := s.NewGraph("pricing", "")
	a := add(t, s, g.ID, "", "A")
	b := add(t, s, g.ID, a.ID, "B")
	c := add(t, s, g.ID, b.ID, "C")
	if _, err := s.Activate(g.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	d := add(t, s, g.ID, b.ID, "D")
	if _, err := s.Context(g.ID, c.ID); !errors.Is(err, ErrInactive) {
		t.Fatalf("context of inactive C: %v", err)
	}
	p, err := s.Preview(g.ID, c.ID)
	if err != nil || len(p.Path) != 3 || !strings.Contains(p.Markdown, "marker-C") || strings.Contains(p.Markdown, "marker-D") {
		t.Fatalf("preview C: %v\n%s", err, p.Markdown)
	}
	active, _ := s.Context(g.ID, d.ID)
	if pd, _ := s.Preview(g.ID, d.ID); pd.Fingerprint != active.Fingerprint || pd.Markdown != active.Markdown {
		t.Fatal("preview of an active node should equal its context")
	}
}

// Confirming a decision read from a chat's checkpoint extends that chat: it
// stays at the head and keeps saving, instead of falling behind.
func TestConfirmingKeepsTheChatGoing(t *testing.T) {
	s, _ := NewSpace(t.TempDir(), "ideas")
	g, _ := s.NewGraph("pgbak", "")
	key, err := s.IssueKey(g.ID, "", "claude-code")
	if err != nil {
		t.Fatal(err)
	}
	cp, err := s.AddAs(g.ID, key, Node{Title: "Config", Summary: "TOML, no secrets"})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := s.Suggest(g.ID, cp.ID, []Suggestion{{Choice: Choice{Choice: "Use TOML for config"}}})
	d, err := s.ConfirmSuggestion(g.ID, got[0].ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	next, err := s.AddAs(g.ID, key, Node{Title: "Errors", Summary: "tag by stage"})
	if err != nil {
		t.Fatalf("the chat fell behind after a confirm: %v", err)
	}
	if next.Parent != d.ID {
		t.Fatalf("next checkpoint should follow the decision: %+v", next)
	}
}
