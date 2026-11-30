// Command alog records agent sessions as git-style history: snapshots of the
// code, the prompts behind them and the decisions made along the way.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"alog/internal/adapter/claudecode"
	"alog/internal/engine"
	"alog/internal/event"
	"alog/internal/history"
	"alog/internal/record"
	"alog/internal/shadow"
	"alog/internal/store"
	"alog/internal/view"
)

var version = "0.1.0-dev"

const usage = `alog: git history for agent work

Usage:
  alog init [dir]            start tracking a project (records a baseline snapshot)
  alog log [-n N] [--dir D]  show history: prompts, decisions, changed files
  alog show [ref] [--stat] [--json]
                             one snapshot in full: prompt, decisions, steps, diff
                             ref: snapshot hash (from alog log), turn number in the
                             latest session, <session>:<turn>, or empty for the latest turn
  alog why <file>[:line[-end]] [--json]
                             which turn, prompt and decision produced these lines;
                             with no line, every snapshot that touched the file
  alog extract [ref] [--all] [--force] [--dry-run] [--json]
                             infer the decisions in a turn from what the agent wrote
                             (local model via Ollama, or a heuristic without one).
                             Runs in the background after every turn by default;
                             settings are in .alog/config.json
  alog event [--dir D]       read agent events (JSON, one or more) from stdin

  alog install <agent> [--shared | --global | --print]
                             hook alog into an agent (supported: claude-code)
  alog uninstall <agent> [--shared | --global]
  alog hook <agent>          called by the agent's hooks; reads its hook JSON on stdin
  alog version

Events are documented in DESIGN.md. Example:
  echo '{"agent":"my-agent","session":"s1","kind":"prompt","payload":{"text":"add tests"}}' | alog event
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "init":
		err = cmdInit(os.Args[2:])
	case "event":
		err = cmdEvent(os.Args[2:])
	case "log":
		err = cmdLog(os.Args[2:])
	case "show":
		err = cmdShow(os.Args[2:])
	case "why":
		err = cmdWhy(os.Args[2:])
	case "extract":
		err = cmdExtract(os.Args[2:])
	case "hook":
		err = cmdHook(os.Args[2:])
	case "install":
		err = cmdInstall(os.Args[2:], true)
	case "uninstall":
		err = cmdInstall(os.Args[2:], false)
	case "version", "--version":
		fmt.Println(version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "alog: unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "alog:", err)
		os.Exit(1)
	}
}

func cmdInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	_ = fs.Parse(args)
	dir := "."
	if fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	eng, err := engine.Init(dir)
	if err != nil {
		return err
	}
	fmt.Printf("alog is tracking %s\n", eng.Store.Root)
	fmt.Printf("  history: %s\n", filepath.Join(store.DirName, "repo"))
	fmt.Println("  next: send events with `alog event`, or install an agent adapter")
	return nil
}

func cmdEvent(args []string) error {
	fs := flag.NewFlagSet("event", flag.ExitOnError)
	dir := fs.String("dir", "", "project directory (default: the event's cwd, then the current directory)")
	strict := fs.Bool("strict", false, "exit non-zero on errors (by default alog never fails, so agent hooks are never blocked)")
	_ = fs.Parse(args)

	err := ingest(os.Stdin, *dir)
	if err != nil && !*strict {
		fmt.Fprintln(os.Stderr, "alog:", err)
		return nil
	}
	return err
}

// ingest reads a stream of JSON events and handles each one. Events for
// directories where alog isn't initialised are skipped silently, so a hook
// installed globally does nothing in untracked projects.
func ingest(r io.Reader, dir string) error {
	dec := json.NewDecoder(r)
	var errs []error
	for {
		var ev event.Event
		if err := dec.Decode(&ev); err == io.EOF {
			break
		} else if err != nil {
			errs = append(errs, fmt.Errorf("reading event: %w", err))
			break
		}
		if err := handle(ev, dir); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// handle routes one event to its project. Projects without alog are skipped.
func handle(ev event.Event, dir string) error {
	target := dir
	if target == "" {
		target = ev.Cwd
	}
	if target == "" {
		target, _ = os.Getwd()
	}
	eng, err := engine.Open(target)
	if errors.Is(err, store.ErrNotInitialized) {
		return nil
	}
	if err != nil {
		return err
	}
	eng.OnTurnEnd = func(hash string, _ record.Note) { startExtract(eng, hash) }
	if err := eng.Handle(ev); err != nil {
		eng.LogError(err)
		return err
	}
	return nil
}

// cmdHook is what an agent's hooks run. It never fails and never writes to
// stdout: Claude Code adds a UserPromptSubmit hook's stdout to the agent's context.
func cmdHook(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: alog hook <agent>")
	}
	fs := flag.NewFlagSet("hook", flag.ExitOnError)
	strict := fs.Bool("strict", false, "exit non-zero on errors")
	_ = fs.Parse(args[1:])

	var err error
	switch args[0] {
	case "claude-code":
		var raw []byte
		raw, err = io.ReadAll(os.Stdin)
		if err == nil {
			var ev *event.Event
			ev, err = claudecode.Translate(raw)
			if err == nil && ev != nil {
				err = handle(*ev, "")
			}
		}
	default:
		err = fmt.Errorf("unknown agent %q (supported: claude-code)", args[0])
	}
	if err != nil && !*strict {
		fmt.Fprintln(os.Stderr, "alog:", err)
		return nil
	}
	return err
}

// cmdInstall adds (or removes) alog's hooks in an agent's settings.
//
// By default it writes the project's .claude/settings.local.json: the hook
// command holds this machine's path to alog, so it shouldn't be committed.
// --shared writes .claude/settings.json, --global writes ~/.claude/settings.json.
func cmdInstall(args []string, install bool) error {
	if len(args) == 0 || args[0] != "claude-code" {
		return errors.New("usage: alog install|uninstall claude-code [--shared | --global | --print] [--dir D]")
	}
	fs := flag.NewFlagSet("install", flag.ExitOnError)
	shared := fs.Bool("shared", false, "use the project's committed .claude/settings.json")
	global := fs.Bool("global", false, "use ~/.claude/settings.json (all projects; only those with `alog init` are recorded)")
	printOnly := fs.Bool("print", false, "print the hook command instead of writing settings")
	dir := fs.String("dir", ".", "project directory")
	_ = fs.Parse(args[1:])

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	command := claudecode.Command(exe)
	if *printOnly {
		fmt.Printf("Hook command: %s\nEvents: %v\n", command, claudecode.Events)
		return nil
	}

	root, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	var path string
	switch {
	case *global:
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		path = filepath.Join(home, ".claude", "settings.json")
	case *shared:
		path = filepath.Join(root, ".claude", "settings.json")
	default:
		path = filepath.Join(root, ".claude", "settings.local.json")
	}

	// Inside a project, alog's own history keeps the previous settings file, so a
	// .bak would only be clutter. The global file isn't tracked, so back it up.
	backup := *global
	if !install {
		if err := claudecode.Uninstall(path, backup); err != nil {
			return err
		}
		fmt.Printf("Removed alog hooks from %s\n", path)
		return nil
	}

	if err := claudecode.Install(path, command, backup); err != nil {
		return err
	}
	// Init after writing settings, so the baseline already includes them and
	// alog's own edit isn't reported as a change outside agent turns.
	if !*global {
		if _, err := engine.Init(root); err != nil {
			return err
		}
	}
	fmt.Printf("Installed alog hooks in %s\n", path)
	fmt.Printf("  command: %s\n", command)
	if *global {
		fmt.Println("  Run `alog init` in each project you want recorded.")
	} else {
		fmt.Printf("  Recording Claude Code sessions in %s\n", root)
	}
	return nil
}

func cmdLog(args []string) error {
	fs := flag.NewFlagSet("log", flag.ExitOnError)
	n := fs.Int("n", 20, "number of entries to show (0 = all)")
	dir := fs.String("dir", ".", "project directory")
	parseArgs(fs, args)

	eng, err := engine.Open(*dir)
	if err != nil {
		return err
	}
	entries, err := eng.Repo.Log(*n)
	if err != nil {
		return err
	}
	view.RenderLog(os.Stdout, entries, view.Options{Color: colorEnabled()})
	return nil
}

func cmdShow(args []string) error {
	fs := flag.NewFlagSet("show", flag.ExitOnError)
	stat := fs.Bool("stat", false, "list changed files without the diff")
	asJSON := fs.Bool("json", false, "print the snapshot as JSON")
	dir := fs.String("dir", ".", "project directory")
	pos := parseArgs(fs, args)
	if len(pos) > 1 {
		return errors.New("usage: alog show [ref] [--stat] [--json]")
	}
	ref := ""
	if len(pos) == 1 {
		ref = pos[0]
	}

	eng, err := engine.Open(*dir)
	if err != nil {
		return err
	}
	e, n, err := history.Resolve(eng.Repo, ref)
	if err != nil {
		return err
	}
	t, err := history.Load(eng.Store, e, n)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(t)
	}

	color := colorEnabled()
	patch := ""
	// The baseline's diff is the whole project, so it only gets the file list.
	if !*stat && n.Kind != record.Baseline {
		if patch, err = eng.Repo.Patch(e.Hash, color); err != nil {
			return err
		}
	}
	view.RenderShow(os.Stdout, t, patch, view.Options{Color: color})
	return nil
}

func cmdWhy(args []string) error {
	fs := flag.NewFlagSet("why", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "print the result as JSON")
	dir := fs.String("dir", ".", "project directory")
	pos := parseArgs(fs, args)
	if len(pos) != 1 {
		return errors.New("usage: alog why <file>[:line[-end]] [--json]")
	}

	file, start, end, err := history.ParseFileSpec(pos[0])
	if err != nil {
		return err
	}
	eng, err := engine.Open(*dir)
	if err != nil {
		return err
	}
	rel, err := history.ProjectPath(eng.Store.Root, file)
	if err != nil {
		return err
	}
	color := colorEnabled()

	if start == 0 {
		// No line given: every snapshot that touched the file, newest first.
		entries, err := eng.Repo.LogWith(shadow.LogOptions{Paths: []string{rel}})
		if err != nil {
			return err
		}
		if *asJSON {
			turns := make([]history.Turn, len(entries))
			for i, e := range entries {
				turns[i] = history.Turn{Entry: e, Note: record.Parse(e.Note)}
			}
			return printJSON(turns)
		}
		if len(entries) == 0 {
			return fmt.Errorf("no snapshot has touched %s", rel)
		}
		fmt.Printf("History of %s\n\n", rel)
		view.RenderLog(os.Stdout, entries, view.Options{Color: color})
		return nil
	}

	origins, err := history.Why(eng.Repo, rel, start, end)
	if err != nil {
		if strings.Contains(err.Error(), "no such path") {
			return fmt.Errorf("%s isn't in alog's history yet (new since the last snapshot, or ignored)", rel)
		}
		return err
	}
	if *asJSON {
		return printJSON(origins)
	}
	view.RenderWhy(os.Stdout, rel, origins, view.Options{Color: color})
	return nil
}

// parseArgs parses flags that may appear before or after positional arguments
// (`alog show 3f2a --stat`); the standard flag package stops at the first
// positional one. It returns the positional arguments.
func parseArgs(fs *flag.FlagSet, args []string) []string {
	var pos []string
	for {
		_ = fs.Parse(args)
		args = fs.Args()
		if len(args) == 0 {
			return pos
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func colorEnabled() bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	fi, err := os.Stdout.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
