package brain

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// suggestions.json is left over from the removed suggested-decisions
// feature. It may quote any node, so a forget deletes it instead of leaving
// forgotten text on disk.
func TestForgetRemovesLeftoverSuggestions(t *testing.T) {
	s, _ := NewSpace(t.TempDir(), "ideas")
	g, _ := s.NewGraph("pricing", "")
	a := add(t, s, g.ID, "", "A")
	b := add(t, s, g.ID, a.ID, "B")
	old := filepath.Join(s.graphDir(g.ID), "suggestions.json")
	if err := os.WriteFile(old, []byte(`[{"id":"s1","from":"`+b.ID+`","choice":{"choice":"secret-plan-B"}}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Forget(g.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("suggestions.json kept after forget: %v", err)
	}
	// A graph without one forgets as before.
	if _, err := s.Forget(g.ID, a.ID); err != nil {
		t.Fatal(err)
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
