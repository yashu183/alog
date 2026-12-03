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

// rewindPlan is what a rewind would do, worked out before anything changes.
type rewindPlan struct {
	Target      string        `json:"target"`
	Description string        `json:"description"`
	Kind        string        `json:"kind"`
	Turn        int           `json:"turn,omitempty"`
	Prompt      string        `json:"prompt,omitempty"`
	Changes     []fileChange  `json:"changes"`
	Unsaved     bool          `json:"unsaved"` // changes since the last snapshot, saved first
	Effects     []planEffect  `json:"effects"` // flagged actions since then: not undone
	OpenTurns   []planSession `json:"open_turns"`
	GitNow      string        `json:"git_now,omitempty"`
	GitThen     string        `json:"git_then,omitempty"`
	NothingToDo bool          `json:"nothing_to_do"`
}

type fileChange struct {
	Action string `json:"action"` // restore, revert or delete
	Path   string `json:"path"`
}

type planEffect struct {
	Turn   int    `json:"turn"`
	Step   int    `json:"step"`
	Label  string `json:"label"`
	Detail string `json:"detail"`
}

type planSession struct {
	Agent   string `json:"agent"`
	Session string `json:"session"`
	Turn    int    `json:"turn"`
}

func planRewind(eng *engine.Engine, ref string) (rewindPlan, string, error) {
	target, n, err := history.Resolve(eng.Repo, ref)
	if err != nil {
		return rewindPlan{}, "", err
	}
	head, err := eng.Repo.Head()
	if err != nil {
		return rewindPlan{}, "", err
	}
	plan := rewindPlan{Target: target.Hash, Description: describeSnapshot(target, n), Kind: string(n.Kind), Turn: n.Turn,
		Prompt: engine.FirstLine(n.Prompt), Changes: []fileChange{}, Effects: []planEffect{}, OpenTurns: []planSession{}}

	changes, err := eng.Repo.Diff(head, target.Hash)
	if err != nil {
		return plan, head, err
	}
	actions := map[string]string{"A": "restore", "M": "revert", "D": "delete"}
	for _, c := range changes {
		plan.Changes = append(plan.Changes, fileChange{Action: actions[c[0]], Path: c[1]})
	}
	if plan.Unsaved, err = eng.Repo.Dirty(); err != nil {
		return plan, head, err
	}
	plan.NothingToDo = len(changes) == 0 && !plan.Unsaved

	entries, err := eng.Repo.Log(0)
	if err != nil {
		return plan, head, err
	}
	for _, t := range engine.EffectsSince(entries, target.Hash, n) {
		for _, e := range t.Note.Effects {
			plan.Effects = append(plan.Effects, planEffect{Turn: t.Note.Turn, Step: e.Step, Label: e.Label, Detail: e.Detail})
		}
	}
	if g := n.GitAfter; g != nil && g.Head != "" {
		if _, cur := shadow.ProjectHead(eng.Store.Root); cur != "" && cur != g.Head {
			plan.GitNow, plan.GitThen = cur, g.Head
		}
	}
	open, err := eng.OpenTurns()
	for _, s := range open {
		plan.OpenTurns = append(plan.OpenTurns, planSession{Agent: s.Agent, Session: s.Session, Turn: s.Turn})
	}
	return plan, head, err
}

func cmdRewind(args []string) error {
	fs := flag.NewFlagSet("rewind", flag.ExitOnError)
	dryRun := fs.Bool("dry-run", false, "show what would change without changing anything")
	yes := fs.Bool("yes", false, "don't ask for confirmation")
	force := fs.Bool("force", false, "rewind even while an agent turn is in progress")
	asJSON := fs.Bool("json", false, "print the plan (with --dry-run) or the result as JSON; needs --yes to rewind")
	dir := fs.String("dir", ".", "project directory")
	pos := parseArgs(fs, args)
	if len(pos) != 1 {
		return errors.New("usage: alog rewind <ref> [--dry-run] [--yes] [--force] [--json]\n  ref: as for alog show (hash, turn, session:turn, turn.step)")
	}

	eng, err := engine.Open(*dir)
	if err != nil {
		return err
	}
	plan, head, err := planRewind(eng, pos[0])
	if err != nil {
		return err
	}
	if *asJSON && *dryRun {
		return printJSON(plan)
	}
	if !*asJSON {
		printPlan(eng, plan, *dryRun || !*force)
	}
	if plan.NothingToDo {
		if *asJSON {
			return printJSON(map[string]any{"done": false, "nothing_to_do": true})
		}
		return nil
	}
	if len(plan.OpenTurns) > 0 && !*force && !*dryRun {
		var names []string
		for _, s := range plan.OpenTurns {
			names = append(names, fmt.Sprintf("%s turn %d (%s)", s.Agent, s.Turn, short12(s.Session)))
		}
		return fmt.Errorf("an agent turn is in progress: %s.\nRewinding under a working agent mixes up its files. Let it finish, or pass --force", strings.Join(names, ", "))
	}
	if *dryRun {
		fmt.Println("\n(dry run: nothing changed)")
		return nil
	}
	if *asJSON && !*yes {
		return errors.New("--json needs --yes to rewind (or --dry-run for the plan)")
	}
	if !*yes && !confirm("\nRewind now?") {
		return errors.New("cancelled")
	}

	res, err := eng.Rewind(plan.Target)
	if err != nil {
		return err
	}
	undo := head
	if res.Saved != "" {
		undo = res.Saved
	}
	if *asJSON {
		out := map[string]any{"done": true, "written": orEmpty(res.Written), "deleted": orEmpty(res.Deleted),
			"undo": undo, "snapshot": res.Commit}
		if res.Node != nil {
			out["head"] = res.Node.ID
		}
		return printJSON(out)
	}
	fmt.Printf("\nRewound: %d %s restored or reverted, %d deleted.\n", len(res.Written), plural(len(res.Written), "file", "files"), len(res.Deleted))
	fmt.Printf("Undo with: alog rewind %s\n", short(undo))
	if res.Node != nil {
		fmt.Printf("The memory graph continues from %q now: the next turn branches from it.\n", res.Node.Title)
		fmt.Println("  Sessions still on the old branch are asked to start a new one (alog open, or run claude again).")
	}
	return nil
}

func printPlan(eng *engine.Engine, plan rewindPlan, noteOpen bool) {
	p := view.Painter(colorEnabled())
	fmt.Printf("Rewind %s to %s\n", eng.Store.Root, plan.Description)
	if plan.NothingToDo {
		fmt.Println("The files already match that snapshot. Nothing to do.")
		return
	}
	fmt.Printf("\nFiles that will change (%d):\n", len(plan.Changes))
	verbs := map[string]string{"restore": p.Green("restore"), "revert": p.Yellow("revert "), "delete": p.Red("delete ")}
	for i, c := range plan.Changes {
		if i == 30 {
			fmt.Printf("  … and %d more\n", len(plan.Changes)-30)
			break
		}
		fmt.Printf("  %s %s\n", verbs[c.Action], c.Path)
	}
	if plan.Unsaved {
		fmt.Println(p.Dim("  Changes since the last snapshot are saved first, so this rewind can be undone."))
	}
	if len(plan.Effects) > 0 {
		fmt.Println("\n" + p.Red("These happened after that snapshot and can't be undone by restoring files:"))
		for _, e := range plan.Effects {
			fmt.Printf("  ⚠ turn %d step %d · %s: %s\n", e.Turn, e.Step, e.Label, e.Detail)
		}
	}
	if plan.GitThen != "" {
		fmt.Printf("\n%s\n", p.Dim(fmt.Sprintf("Your git is at %s, but was at %s then. alog doesn't touch .git: run `git checkout %s` yourself if you want that too.",
			short(plan.GitNow), short(plan.GitThen), short(plan.GitThen))))
	}
	if len(plan.OpenTurns) > 0 && noteOpen {
		fmt.Println("\n" + p.Yellow(fmt.Sprintf("Note: %d agent turn(s) in progress. Rewinding under a working agent mixes up its files.", len(plan.OpenTurns))))
	}
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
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
