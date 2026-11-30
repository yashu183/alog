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

	"alog/internal/adapter/claudecode"
	"alog/internal/engine"
	"alog/internal/event"
	"alog/internal/store"
	"alog/internal/view"
)

var version = "0.1.0-dev"

const usage = `alog: git history for agent work

Usage:
  alog init [dir]            start tracking a project (records a baseline snapshot)
  alog log [-n N] [--dir D]  show history: prompts, decisions, changed files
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
	_ = fs.Parse(args)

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

func colorEnabled() bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	fi, err := os.Stdout.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
