package brain

import (
	"errors"
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newSpace(t *testing.T) *Space {
	t.Helper()
	s, err := NewSpace(t.TempDir(), "Startup ideas")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func add(t *testing.T, s *Space, gid, parent, title string) Node {
	t.Helper()
	n, err := s.Add(gid, Node{Parent: parent, Title: title, Summary: "marker-" + title})
	if err != nil {
		t.Fatalf("add %s: %v", title, err)
	}
	return n
}

func head(t *testing.T, s *Space, gid string) string {
	t.Helper()
	g, err := s.loadGraph(gid)
	if err != nil {
		t.Fatal(err)
	}
	return g.Head
}

// grepDir reports whether any file under dir contains text.
func grepDir(t *testing.T, dir, text string) bool {
	t.Helper()
	found := false
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if data, _ := os.ReadFile(p); strings.Contains(string(data), text) {
				found = true
			}
		}
		return nil
	})
	return found
}

// The user's example: A → B → C, go back to B, ideate D. A → B → D is active,
// C is inactive, and D's context holds nothing from C.
func TestBranchFromEarlierNode(t *testing.T) {
	s := newSpace(t)
	g, err := s.NewGraph("pricing", "")
	if err != nil {
		t.Fatal(err)
	}
	a := add(t, s, g.ID, "", "A")
	b := add(t, s, g.ID, a.ID, "B")
	c := add(t, s, g.ID, b.ID, "C")

	if prev, err := s.Activate(g.ID, b.ID); err != nil || prev != c.ID {
		t.Fatalf("activate B: prev %q err %v", prev, err)
	}
	if ok, _ := s.IsActive(g.ID, c.ID); ok {
		t.Fatal("C should be inactive once B is the head")
	}
	d := add(t, s, g.ID, b.ID, "D")

	path, _ := s.ActivePath(g.ID)
	if got := titles(path); got != "A B D" {
		t.Fatalf("active path = %s, want A B D", got)
	}
	pack, err := s.Context(g.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(pack.Markdown, "marker-C") {
		t.Fatal("D's context contains C")
	}
	for _, want := range []string{"marker-A", "marker-B", "marker-D"} {
		if !strings.Contains(pack.Markdown, want) {
			t.Fatalf("context is missing %s", want)
		}
	}
	if _, err := s.Context(g.ID, c.ID); !errors.Is(err, ErrInactive) {
		t.Fatalf("context of inactive C: err %v, want ErrInactive", err)
	}

	// C can be made active again, and then D is the inactive one.
	if _, err := s.Activate(g.ID, c.ID); err != nil {
		t.Fatal(err)
	}
	path, _ = s.ActivePath(g.ID)
	if got := titles(path); got != "A B C" {
		t.Fatalf("after reactivating C, path = %s", got)
	}
	if ok, _ := s.IsActive(g.ID, d.ID); ok {
		t.Fatal("D should now be inactive")
	}
}

// Writes must name the head: a chat still continuing C can't add to the graph
// once B is the head.
func TestStaleWriteRejected(t *testing.T) {
	s := newSpace(t)
	g, _ := s.NewGraph("g", "")
	a := add(t, s, g.ID, "", "A")
	b := add(t, s, g.ID, a.ID, "B")
	c := add(t, s, g.ID, b.ID, "C")
	_, _ = s.Activate(g.ID, b.ID)

	_, err := s.Add(g.ID, Node{Parent: c.ID, Title: "from the old chat"})
	var se *StaleError
	if !errors.As(err, &se) || !errors.Is(err, ErrStale) || se.ParentActive {
		t.Fatalf("write under inactive C: %v", err)
	}
	if !strings.Contains(err.Error(), "new chat") {
		t.Fatalf("message should point to a new chat: %v", err)
	}
	// An ancestor of the head isn't the head either.
	_, err = s.Add(g.ID, Node{Parent: a.ID, Title: "behind"})
	if !errors.As(err, &se) || !se.ParentActive {
		t.Fatalf("write under ancestor A: %v", err)
	}
	// A graph's first node takes no parent, later ones must name one.
	if _, err := s.Add(g.ID, Node{Title: "no parent"}); !errors.Is(err, ErrStale) {
		t.Fatalf("missing parent: %v", err)
	}
	if head(t, s, g.ID) != b.ID {
		t.Fatal("rejected writes moved the head")
	}
}

// Context for any node contains exactly its own path, on random trees.
func TestContextIsExactlyThePath(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for trial := 0; trial < 20; trial++ {
		s := newSpace(t)
		g, _ := s.NewGraph("g", "")
		var nodes []Node
		for i := 0; i < 15; i++ {
			parent := ""
			if len(nodes) > 0 {
				parent = nodes[rng.Intn(len(nodes))].ID
				if _, err := s.Activate(g.ID, parent); err != nil {
					t.Fatal(err)
				}
			}
			nodes = append(nodes, add(t, s, g.ID, parent, fmt.Sprintf("T%dN%02d", trial, i)))
		}
		for _, target := range nodes {
			_, _ = s.Activate(g.ID, target.ID)
			pack, err := s.Context(g.ID, target.ID)
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]bool{}
			for id := target.ID; id != ""; {
				n, _ := s.loadNode(g.ID, id)
				want[n.Title] = true
				id = n.Parent
			}
			for _, n := range nodes {
				if got := strings.Contains(pack.Markdown, "marker-"+n.Title+"\n"); got != want[n.Title] {
					t.Fatalf("trial %d: context of %s includes %s = %v, want %v", trial, target.Title, n.Title, got, want[n.Title])
				}
			}
			if len(pack.Path) != len(want) {
				t.Fatalf("path length %d, want %d", len(pack.Path), len(want))
			}
		}
	}
}

// Context never crosses graphs.
func TestGraphsAreIsolated(t *testing.T) {
	s := newSpace(t)
	g1, _ := s.NewGraph("feature one", "")
	add(t, s, g1.ID, "", "one")
	g2, err := s.NewGraph("feature two", "")
	if err != nil {
		t.Fatal(err)
	}
	pack, err := s.Context(g2.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(pack.Path) != 0 || strings.Contains(pack.Markdown, "marker-one") || !strings.Contains(pack.Markdown, "nothing is remembered yet") {
		t.Fatalf("a new graph should start empty:\n%s", pack.Markdown)
	}
	// A node id from another graph means nothing here.
	n1, _ := s.ActivePath(g1.ID)
	if _, err := s.Context(g2.ID, n1[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign node: %v", err)
	}
	if cur, _ := s.Current(); cur.ID != g2.ID {
		t.Fatal("the new graph should be the one in use")
	}
	if _, err := s.NewGraph("Feature One", ""); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate name: %v", err)
	}
}

// Forgetting deletes the node and its whole subtree from disk; nothing of
// their text survives anywhere in the space.
func TestForgetDeletesSubtree(t *testing.T) {
	s := newSpace(t)
	g, _ := s.NewGraph("g", "")
	a := add(t, s, g.ID, "", "A")
	b := add(t, s, g.ID, a.ID, "B")
	add(t, s, g.ID, b.ID, "C")
	_, _ = s.Activate(g.ID, b.ID)
	add(t, s, g.ID, b.ID, "D")

	plan, _ := s.Subtree(g.ID, b.ID)
	if got := titles(plan); got != "B C D" {
		t.Fatalf("subtree = %s", got)
	}
	gone, err := s.Forget(g.ID, b.ID)
	if err != nil || len(gone) != 3 {
		t.Fatalf("forget: %d nodes, %v", len(gone), err)
	}
	if head(t, s, g.ID) != a.ID {
		t.Fatal("head should move to A, the forgotten node's parent")
	}
	for _, m := range []string{"marker-B", "marker-C", "marker-D"} {
		if grepDir(t, s.Dir, m) {
			t.Fatalf("%s is still on disk after forget", m)
		}
	}
	if _, err := s.Activate(g.ID, b.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("a forgotten node can't come back")
	}
	nodes, _ := s.Nodes(g.ID)
	if titles(nodes) != "A" {
		t.Fatalf("left: %s", titles(nodes))
	}

	// Forgetting the root empties the graph; forgetting the graph removes it.
	_, _ = s.Forget(g.ID, a.ID)
	if head(t, s, g.ID) != "" || grepDir(t, s.Dir, "marker-A") {
		t.Fatal("forgetting the root should empty the graph")
	}
	if err := s.ForgetGraph(g.ID); err != nil {
		t.Fatal(err)
	}
	if gs, _ := s.Graphs(); len(gs) != 0 {
		t.Fatal("graph still listed")
	}
	if _, ok := s.Current(); ok {
		t.Fatal("forgotten graph still in use")
	}
}

// Forgetting an inactive branch leaves the head alone.
func TestForgetInactiveBranchKeepsHead(t *testing.T) {
	s := newSpace(t)
	g, _ := s.NewGraph("g", "")
	a := add(t, s, g.ID, "", "A")
	c := add(t, s, g.ID, a.ID, "C")
	_, _ = s.Activate(g.ID, a.ID)
	d := add(t, s, g.ID, a.ID, "D")
	if _, err := s.Forget(g.ID, c.ID); err != nil {
		t.Fatal(err)
	}
	if head(t, s, g.ID) != d.ID {
		t.Fatal("head moved")
	}
}

// A copy is independent: forgetting the original leaves it.
func TestCopyIntoAnotherGraph(t *testing.T) {
	s := newSpace(t)
	g1, _ := s.NewGraph("one", "")
	dec, err := s.Add(g1.ID, Node{Kind: Decision, Decision: &Choice{Choice: "Use Postgres", Rejected: []string{"Mongo"}, Why: "joins"}})
	if err != nil {
		t.Fatal(err)
	}
	if dec.Title != "Use Postgres" {
		t.Fatalf("a decision's title defaults to its choice: %q", dec.Title)
	}
	g2, _ := s.NewGraph("two", "")
	x := add(t, s, g2.ID, "", "X")
	cp, err := s.Copy(g1.ID, dec.ID, g2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cp.Parent != x.ID || cp.CopiedFrom != "one" || cp.ID == dec.ID {
		t.Fatalf("copy = %+v", cp)
	}
	if _, err := s.Forget(g1.ID, dec.ID); err != nil {
		t.Fatal(err)
	}
	pack, _ := s.Context(g2.ID, "")
	if !strings.Contains(pack.Markdown, "**Decided:** Use Postgres") || !strings.Contains(pack.Markdown, "Mongo") {
		t.Fatalf("copy lost:\n%s", pack.Markdown)
	}
}

func TestFingerprintFollowsContent(t *testing.T) {
	s := newSpace(t)
	g, _ := s.NewGraph("g", "")
	a := add(t, s, g.ID, "", "A")
	p1, _ := s.Context(g.ID, "")
	p2, _ := s.Context(g.ID, "")
	if p1.Fingerprint != p2.Fingerprint {
		t.Fatal("fingerprint isn't stable")
	}
	if _, err := s.Edit(g.ID, a.ID, func(n *Node) { n.Summary = "changed" }); err != nil {
		t.Fatal(err)
	}
	p3, _ := s.Context(g.ID, "")
	if p3.Fingerprint == p1.Fingerprint {
		t.Fatal("editing a node must change the fingerprint")
	}
	if grepDir(t, s.Dir, "marker-A") {
		t.Fatal("edit kept the old text")
	}
}

func TestEditKeepsIdentity(t *testing.T) {
	s := newSpace(t)
	g, _ := s.NewGraph("g", "")
	a := add(t, s, g.ID, "", "A")
	b := add(t, s, g.ID, a.ID, "B")
	e, err := s.Edit(g.ID, b.ID, func(n *Node) { n.Parent = ""; n.ID = "nhack"; n.Title = "B2" })
	if err != nil {
		t.Fatal(err)
	}
	if e.ID != b.ID || e.Parent != a.ID || e.Title != "B2" || e.Updated.IsZero() {
		t.Fatalf("edit = %+v", e)
	}
	if _, err := s.Edit(g.ID, b.ID, func(n *Node) { n.Title = " " }); err == nil {
		t.Fatal("empty title accepted")
	}
}

func TestSecretsRedacted(t *testing.T) {
	s := newSpace(t)
	g, _ := s.NewGraph("g", "")
	key := "sk-ant-" + strings.Repeat("a1", 15)
	if _, err := s.Add(g.ID, Node{Title: "keys", Summary: "use " + key}); err != nil {
		t.Fatal(err)
	}
	if grepDir(t, s.Dir, key) {
		t.Fatal("secret stored")
	}
}

func TestRefsCantEscape(t *testing.T) {
	s := newSpace(t)
	g, _ := s.NewGraph("g", "")
	for _, ref := range []string{"../../space", "../g", "/etc/passwd", ""} {
		if _, err := s.Activate(g.ID, ref); err == nil {
			t.Fatalf("activate %q accepted", ref)
		}
		if _, err := s.Graph(ref); err == nil && ref != "" {
			t.Fatalf("graph %q accepted", ref)
		}
	}
	if _, err := s.Context("../x", ""); err == nil {
		t.Fatal("bad graph id accepted")
	}
}

func TestSpaces(t *testing.T) {
	home := t.TempDir()
	if _, err := NewSpace(home, "Startup Ideas!"); err != nil {
		t.Fatal(err)
	}
	if _, err := NewSpace(home, "startup ideas"); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate space: %v", err)
	}
	s, err := FindSpace(home, "STARTUP ideas")
	if err != nil || s.Info.Name != "Startup Ideas!" || filepath.Base(s.Dir) != "startup-ideas" {
		t.Fatalf("find: %+v %v", s, err)
	}
	list, _ := ListSpaces(home)
	if len(list) != 1 {
		t.Fatal("list")
	}
	if err := s.Remove(); err != nil {
		t.Fatal(err)
	}
	if list, _ := ListSpaces(home); len(list) != 0 {
		t.Fatal("space not removed")
	}

	repo := t.TempDir()
	r, err := OpenRepoSpace(repo)
	if err != nil || r.Info.Kind != KindRepo {
		t.Fatal(err)
	}
	g, _ := r.NewGraph("login", "feature/login")
	if got, ok := r.GraphForBranch("feature/login"); !ok || got.ID != g.ID {
		t.Fatal("branch lookup")
	}
	if _, err := r.NewGraph("other", "feature/login"); err == nil {
		t.Fatal("two graphs on one branch")
	}
}

func titles(ns []Node) string {
	var out []string
	for _, n := range ns {
		out = append(out, n.Title)
	}
	return strings.Join(out, " ")
}
