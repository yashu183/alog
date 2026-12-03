package shadow

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// allObjects returns the content of every object in the repo, packed or loose.
func allObjects(t *testing.T, r Repo) string {
	t.Helper()
	out, _, err := r.run(nil, "cat-file", "--batch-all-objects", "--batch")
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDropRemovesCommitsForGood(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	work := t.TempDir()
	r, err := Init(filepath.Join(t.TempDir(), "repo"), work, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := Author{Name: "t", Email: "t@t"}
	snap := func(msg string) string {
		h, _, err := r.Snapshot(msg, a, true)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	write(t, work, "app.txt", "A\n")
	base := snap("A")
	write(t, work, "app.txt", "B\n")
	b := snap("B")
	// C's line of work, with a step snapshot on a side ref.
	write(t, work, "secret.txt", "forgotten-C-content\n")
	step, err := r.SnapshotSide("step", a, b, "refs/alog/steps/s/3")
	if err != nil || step == "" {
		t.Fatalf("step: %q %v", step, err)
	}
	c := snap("C")
	if err := r.SetNote(c, []byte(`{"kind":"turn","prompt":"forgotten-C-prompt"}`)); err != nil {
		t.Fatal(err)
	}
	// Rewind to B, then D, whose note names B's hash.
	if _, _, err := r.Restore(b); err != nil {
		t.Fatal(err)
	}
	rw := snap("Rewind\n\nAlog-Target: " + b + "\n")
	if err := r.SetNote(rw, []byte(`{"kind":"rewind","target":"`+b+`"}`)); err != nil {
		t.Fatal(err)
	}
	write(t, work, "app.txt", "D\n")
	d := snap("D")
	if err := r.SetNote(d, []byte(`{"kind":"turn","prompt":"D"}`)); err != nil {
		t.Fatal(err)
	}
	dTree, _, _ := r.run(nil, "rev-parse", d+"^{tree}")
	// A kept step chain based on C's commit is rebased.
	write(t, work, "app.txt", "D2\n")
	keptStep, err := r.SnapshotSide("step", a, c, "refs/alog/steps/s/9")
	if err != nil {
		t.Fatal(err)
	}

	keep, err := r.Drop(map[string]bool{c: true}, []string{"refs/alog/steps/s/3"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Purge(); err != nil {
		t.Fatal(err)
	}
	if keep[base] != base || keep[b] != b {
		t.Errorf("commits before the dropped one should keep their hashes: %v", keep)
	}
	if _, ok := keep[c]; ok {
		t.Error("dropped commit is in the kept map")
	}
	newD := keep[d]
	if head, _ := r.Head(); head != newD || newD == d {
		t.Fatalf("head %s, want rewritten D %s", head, newD)
	}
	if tree, _, _ := r.run(nil, "rev-parse", newD+"^{tree}"); tree != dTree {
		t.Error("D's files changed")
	}
	entries, err := r.Log(0)
	if err != nil || len(entries) != 4 {
		t.Fatalf("history: %d entries, %v", len(entries), err)
	}
	if !strings.Contains(entries[1].Note, `"target":"`+b+`"`) || !strings.Contains(entries[0].Note, `"prompt":"D"`) {
		t.Errorf("notes didn't follow their commits: %q / %q", entries[1].Note, entries[0].Note)
	}
	if r.RefHash("refs/alog/steps/s/3") != "" {
		t.Error("the dropped turn's step ref is still there")
	}
	if got := r.RefHash("refs/alog/steps/s/9"); got == "" || got == keptStep || !r.IsAncestor(b, got) {
		t.Errorf("kept step chain not rebased onto B: %s", got)
	}
	objects := allObjects(t, r)
	for _, gone := range []string{"forgotten-C-content", "forgotten-C-prompt"} {
		if strings.Contains(objects, gone) {
			t.Errorf("%q is still in the repo's objects", gone)
		}
	}
	if !strings.Contains(objects, "D2") {
		t.Error("the kept step snapshot's content was lost")
	}
}
