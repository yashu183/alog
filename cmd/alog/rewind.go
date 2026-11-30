package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"alog/internal/engine"
	"alog/internal/history"
	"alog/internal/record"
	"alog/internal/shadow"
	"alog/internal/view"
)

func cmdRewind(args []string) error {
	fs := flag.NewFlagSet("rewind", flag.ExitOnError)
	dryRun := fs.Bool("dry-run", false, "show what would change without changing anything")
	yes := fs.Bool("yes", false, "don't ask for confirmation")
	force := fs.Bool("force", false, "rewind even while an agent turn is in progress")
	dir := fs.String("dir", ".", "project directory")
	pos := parseArgs(fs, args)
	if len(pos) != 1 {
		return errors.New("usage: alog rewind <ref> [--dry-run] [--yes] [--force]\n  ref: as for alog show (hash, turn, session:turn, turn.step)")
	}

	eng, err := engine.Open(*dir)
	if err != nil {
		return err
	}
	target, n, err := history.Resolve(eng.Repo, pos[0])
	if err != nil {
		return err
	}
	head, err := eng.Repo.Head()
	if err != nil {
		return err
	}
	color := colorEnabled()
	p := view.Painter(color)

	fmt.Printf("Rewind %s to %s\n", eng.Store.Root, describeSnapshot(target, n))

	changes, err := eng.Repo.Diff(head, target.Hash)
	if err != nil {
		return err
	}
	dirty, err := eng.Repo.Dirty()
	if err != nil {
		return err
	}
	if len(changes) == 0 && !dirty {
		fmt.Println("The files already match that snapshot. Nothing to do.")
		return nil
	}
	fmt.Printf("\nFiles that will change (%d):\n", len(changes))
	verbs := map[string]string{"A": p.Green("restore"), "M": p.Yellow("revert "), "D": p.Red("delete ")}
	for i, c := range changes {
		if i == 30 {
			fmt.Printf("  … and %d more\n", len(changes)-30)
			break
		}
		fmt.Printf("  %s %s\n", verbs[c[0]], c[1])
	}
	if dirty {
		fmt.Println(p.Dim("  Changes since the last snapshot are saved first, so this rewind can be undone."))
	}

	entries, err := eng.Repo.Log(0)
	if err != nil {
		return err
	}
	if fx := engine.EffectsSince(entries, target.Hash, n); len(fx) > 0 {
		fmt.Println("\n" + p.Red("These happened after that snapshot and can't be undone by restoring files:"))
		for _, t := range fx {
			for _, e := range t.Note.Effects {
				fmt.Printf("  ⚠ turn %d step %d · %s: %s\n", t.Note.Turn, e.Step, e.Label, e.Detail)
			}
		}
	}
	if g := n.GitAfter; g != nil && g.Head != "" {
		if _, cur := shadow.ProjectHead(eng.Store.Root); cur != "" && cur != g.Head {
			fmt.Printf("\n%s\n", p.Dim(fmt.Sprintf("Your git is at %s, but was at %s then. alog doesn't touch .git: run `git checkout %s` yourself if you want that too.",
				short(cur), short(g.Head), short(g.Head))))
		}
	}

	open, err := eng.OpenTurns()
	if err != nil {
		return err
	}
	if len(open) > 0 && !*force {
		var names []string
		for _, s := range open {
			names = append(names, fmt.Sprintf("%s turn %d (%s)", s.Agent, s.Turn, short12(s.Session)))
		}
		msg := fmt.Sprintf("an agent turn is in progress: %s.\nRewinding under a working agent mixes up its files. Let it finish, or pass --force", strings.Join(names, ", "))
		if *dryRun {
			fmt.Println("\n" + p.Yellow("Note: "+msg+"."))
		} else {
			return errors.New(msg)
		}
	}
	if *dryRun {
		fmt.Println("\n(dry run: nothing changed)")
		return nil
	}
	if !*yes && !confirm("\nRewind now?") {
		return errors.New("cancelled")
	}

	res, err := eng.Rewind(target.Hash)
	if err != nil {
		return err
	}
	undo := head
	if res.Saved != "" {
		undo = res.Saved
	}
	fmt.Printf("\nRewound: %d %s restored or reverted, %d deleted.\n", len(res.Written), plural(len(res.Written), "file", "files"), len(res.Deleted))
	fmt.Printf("Undo with: alog rewind %s\n", short(undo))
	return nil
}

func cmdFork(args []string) error {
	fs := flag.NewFlagSet("fork", flag.ExitOnError)
	noGit := fs.Bool("no-git", false, "plain copy, even in a git project")
	dir := fs.String("dir", ".", "project directory")
	pos := parseArgs(fs, args)
	if len(pos) != 2 {
		return errors.New("usage: alog fork <ref> <new-dir> [--no-git]")
	}
	eng, err := engine.Open(*dir)
	if err != nil {
		return err
	}
	target, n, err := history.Resolve(eng.Repo, pos[0])
	if err != nil {
		return err
	}
	dest, err := filepath.Abs(pos[1])
	if err != nil {
		return err
	}
	if entries, err := os.ReadDir(dest); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s already exists and isn't empty", dest)
	}
	root := eng.Store.Root
	if rel, err := filepath.Rel(root, dest); err == nil && !strings.HasPrefix(rel, "..") {
		return fmt.Errorf("the fork can't go inside the project (%s): pick a directory outside it", root)
	}

	// In a git project, start from a git worktree at the commit the snapshot
	// was based on, so the fork has the project's history and can branch.
	base := ""
	if g := n.GitAfter; g != nil && g.Head != "" && !*noGit {
		if _, err := shadow.ProjectGit(root, "cat-file", "-e", g.Head+"^{commit}"); err == nil {
			base = g.Head
		}
	}
	if base != "" {
		if _, err := shadow.ProjectGit(root, "worktree", "add", "--detach", dest, base); err != nil {
			return err
		}
	} else if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}

	// Put the snapshot's files on top, and remove files it didn't have.
	if err := eng.Repo.Export(target.Hash, dest); err != nil {
		return err
	}
	if base != "" {
		want, err := eng.Repo.Files(target.Hash)
		if err != nil {
			return err
		}
		keep := map[string]bool{}
		for _, f := range want {
			keep[f] = true
		}
		out, err := shadow.ProjectGit(dest, "ls-files", "-z")
		if err != nil {
			return err
		}
		for _, f := range strings.Split(out, "\x00") {
			if f != "" && !keep[f] {
				if err := os.Remove(filepath.Join(dest, filepath.FromSlash(f))); err != nil && !os.IsNotExist(err) {
					return err
				}
			}
		}
	}

	if _, err := engine.InitFork(dest, root+"@"+short(target.Hash)); err != nil {
		return err
	}
	fmt.Printf("Forked %s into %s\n", describeSnapshot(target, n), dest)
	if base != "" {
		fmt.Printf("  git: a worktree of your repo at %s (detached), with the snapshot's changes uncommitted on top\n", short(base))
		fmt.Println("  keep it as a branch with: git switch -c <name>    remove it with: git worktree remove <dir>")
	}
	fmt.Println("  alog is tracking it, starting from that snapshot. Open your agent there to try another path.")
	return nil
}

// describeSnapshot names a snapshot for a sentence: "turn 7 (3f2a1b9) “add rate limiting”".
func describeSnapshot(e shadow.Entry, n record.Note) string {
	switch n.Kind {
	case record.Turn:
		return fmt.Sprintf("turn %d (%s) “%s”", n.Turn, short(e.Hash), engine.Truncate(engine.FirstLine(n.Prompt), 60))
	case record.Step:
		return fmt.Sprintf("turn %d step %d (%s, after %s)", n.Turn, n.Step, short(e.Hash), n.Tool)
	case record.Baseline:
		return fmt.Sprintf("the baseline (%s)", short(e.Hash))
	default:
		return fmt.Sprintf("snapshot %s (%s)", short(e.Hash), n.Kind)
	}
}

// confirm asks a yes/no question on the terminal. Without a terminal it says no.
func confirm(question string) bool {
	if fi, err := os.Stdin.Stat(); err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		fmt.Println(question + " (no terminal to ask: pass --yes)")
		return false
	}
	fmt.Print(question + " [y/N] ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	}
	return false
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
