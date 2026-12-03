package brain

import (
	"errors"
	"net/url"
	"strings"
	"testing"
)

func addAs(t *testing.T, s *Space, gid, key, title string) Node {
	t.Helper()
	n, err := s.AddAs(gid, key, Node{Title: title, Summary: "marker-" + title})
	if err != nil {
		t.Fatalf("add %s: %v", title, err)
	}
	return n
}

// The user's example through chat keys: chat 1 writes A, B, C, then asks to go
// back to B. Chat 2 starts at B and writes D. Chat 1 can no longer read or
// write, and chat 2 never sees C.
func TestChatKeysIsolateBranches(t *testing.T) {
	home := t.TempDir()
	s, _ := NewSpace(home, "ideas")
	g, _ := s.NewGraph("pricing", "")
	k1, err := s.IssueKey(g.ID, "", "test")
	if err != nil {
		t.Fatal(err)
	}
	addAs(t, s, g.ID, k1, "A")
	b := addAs(t, s, g.ID, k1, "B")
	addAs(t, s, g.ID, k1, "C")

	k2, target, err := s.BranchFrom(g.ID, k1, b.ID[:5], "test")
	if err != nil || target.ID != b.ID {
		t.Fatalf("branch from B: %v %v", target, err)
	}
	if _, err := s.AddAs(g.ID, k1, Node{Title: "old chat"}); !errors.Is(err, ErrBehind) {
		t.Fatalf("old chat write: %v", err)
	}
	if _, err := s.ContextFor(g.ID, k1); !errors.Is(err, ErrBehind) {
		t.Fatalf("old chat read: %v", err)
	}

	d := addAs(t, s, g.ID, k2, "D")
	pack, err := s.ContextFor(g.ID, k2)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(pack.Markdown, "marker-C") || !strings.Contains(pack.Markdown, "marker-D") || d.Parent != b.ID {
		t.Fatalf("chat 2 context:\n%s", pack.Markdown)
	}
	if d.Fingerprint == "" {
		t.Fatal("node should record the fingerprint it was built on")
	}

	// A chat can only go back to points it has seen: chat 1 never saw D.
	if _, _, err := s.BranchFrom(g.ID, k1, d.ID, "test"); err == nil {
		t.Fatal("chat 1 branched to D, which it never saw")
	}

	// Keys are found across spaces; made-up ones aren't.
	if sp, gg, c, err := FindKey(home, k2); err != nil || sp.Info.Name != "ideas" || gg.ID != g.ID || c.Tip != d.ID {
		t.Fatalf("find key: %v", err)
	}
	for _, bad := range []string{"", "ak", "akzzzz", "../x", k2 + "0"} {
		if _, _, _, err := FindKey(home, bad); !errors.Is(err, ErrNoKey) {
			t.Fatalf("FindKey(%q) = %v", bad, err)
		}
	}
}

// Two chats started from the same node: the first to write wins, the other
// falls behind.
func TestTwoChatsSameNode(t *testing.T) {
	s := newSpace(t)
	g, _ := s.NewGraph("g", "")
	a := add(t, s, g.ID, "", "A")
	k1, _ := s.IssueKey(g.ID, a.ID, "")
	k2, _ := s.IssueKey(g.ID, a.ID, "")
	addAs(t, s, g.ID, k1, "B")
	if _, err := s.AddAs(g.ID, k2, Node{Title: "late"}); !errors.Is(err, ErrBehind) {
		t.Fatalf("second chat: %v", err)
	}
	// Making the chat's node active again lets it continue.
	if _, err := s.Activate(g.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	addAs(t, s, g.ID, k2, "B2")
}

// Forgetting a node revokes the keys of chats that were at it or under it.
func TestForgetRevokesKeys(t *testing.T) {
	home := t.TempDir()
	s, _ := NewSpace(home, "ideas")
	g, _ := s.NewGraph("g", "")
	a := add(t, s, g.ID, "", "A")
	b := add(t, s, g.ID, a.ID, "B")
	kb, _ := s.IssueKey(g.ID, b.ID, "")
	ka, _ := s.IssueKey(g.ID, a.ID, "")
	if _, err := s.Forget(g.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := FindKey(home, kb); !errors.Is(err, ErrNoKey) {
		t.Fatalf("key at a forgotten node survived: %v", err)
	}
	if _, _, _, err := FindKey(home, ka); err != nil {
		t.Fatalf("key at A should survive: %v", err)
	}
	if grepDir(t, s.Dir, "marker-B") {
		t.Fatal("forgotten text on disk")
	}
}

func TestIssueKeyRules(t *testing.T) {
	s := newSpace(t)
	g, _ := s.NewGraph("g", "")
	add(t, s, g.ID, "", "A")
	if _, err := s.IssueKey(g.ID, "", ""); err == nil {
		t.Fatal("a key with no node on a non-empty graph")
	}
	if _, err := s.IssueKey(g.ID, "nmissing1", ""); err == nil {
		t.Fatal("a key at a missing node")
	}
}

func TestSeed(t *testing.T) {
	s := newSpace(t)
	g, _ := s.NewGraph("pricing", "")
	a := add(t, s, g.ID, "", "A")
	key, _ := s.IssueKey(g.ID, a.ID, "")
	pack, _ := s.Context(g.ID, "")
	seed := Seed(pack, key)
	if !strings.Contains(seed, "marker-A") || !strings.Contains(seed, key) {
		t.Fatalf("seed:\n%s", seed)
	}
	u := NewChatURL(seed)
	if !strings.HasPrefix(u, "claude://claude.ai/new?q=") || strings.Contains(u, "+") || strings.Contains(u, " ") {
		t.Fatalf("url: %s", u)
	}
	parsed, err := url.Parse(u)
	if err != nil || parsed.Query().Get("q") != seed {
		t.Fatalf("url doesn't round-trip: %v", err)
	}

	// Too long for a link: the seed asks Claude to load the context instead.
	_, _ = s.Edit(g.ID, a.ID, func(n *Node) { n.Summary = strings.Repeat("long text ", 2000) })
	pack, _ = s.Context(g.ID, "")
	short := Seed(pack, key)
	if len(short) > 1000 || strings.Contains(short, "long text") || !strings.Contains(short, key) || !strings.Contains(short, "`context`") {
		t.Fatalf("short seed:\n%s", short)
	}
}
