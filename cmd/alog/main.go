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
	"alog/internal/adapter/cursor"
	"alog/internal/adapter/hookio"
	"alog/internal/brain"
	"alog/internal/config"
	"alog/internal/engine"
	"alog/internal/event"
	"alog/internal/history"
	"alog/internal/index"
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
                             latest session, <session>:<turn>, <turn>.<step> (step
                             snapshots), or empty for the latest turn
  alog why <file>[:line[-end]] [--json]
                             which turn, prompt and decision produced these lines;
                             with no line, every snapshot that touched the file
  alog search <words> [file:F agent:A session:S kind:K is:effect|inferred|logged]
                             find turns by prompt, decision, rejected option, file…
  alog web [--port 7070] [--open]
                             local web page: the history timeline (read-only) and
                             the memory graphs (continue, make active, edit, forget)
  alog extract [ref] [--all] [--force] [--dry-run] [--json]
                             infer the decisions in a turn from what the agent wrote
                             (local model via Ollama; without it, nothing is inferred).
                             Runs in the background after every turn by default;
                             settings are in .alog/config.json
  alog rewind <ref> [--dry-run] [--yes] [--force]
                             put the files back as they were at a snapshot (saves the
                             current state first, warns about pushes/deploys since)
  alog fork <ref> <new-dir> [--no-git]
                             new working copy at a snapshot, to try another path
  alog event [--dir D]       read agent events (JSON, one or more) from stdin

  alog run [--agent NAME] [--quiet 10s] -- <command> [args...]
                             record any agent without hooks: snapshots when its file
                             changes go quiet
  alog mcp [--dir D]         MCP server with a log_decision tool, for any MCP agent

Memory graph (ideation and code; --space S picks a space, --graph G a graph):
  alog mode [auto|manual]    show or set how conversations are saved: auto (as they
                             go) or manual (only when you say checkpoint). Restart
                             Claude Desktop and Claude Code sessions after a change
  alog space new <name> | list | forget <name>
                             a space holds graphs: a topic (~/.alog/spaces) or this repo
  alog graph new <name> [--branch B] | list | use <g> | rename <g> <name> | forget <g>
                             a graph is one line of thinking; a new one starts empty
  alog branch list | new <node> | explore <node> | select|park|abandon <b> [--reason R] | resume <b>
                             named lines of a graph: one selected (its tip is the
                             head), others live, parked or abandoned
  alog branch review | resolve ...
                             what an older alog or an outside change left, and how
                             to resolve it (no node is ever deleted)
  alog tree                  the graph: ◉ head, ● active path, ○ inactive branches
  alog node add <title> [--summary S] [--question Q] [--decide C --rejected R --why W]
                             checkpoint at the head (or a decision you made)
  alog node show|use|edit|forget <node>
                             use = continue from there (other branches go inactive);
                             forget deletes it and everything under it, for good
  alog node copy <node> --to <graph>
                             independent copy into another graph
  alog context [node] [--json]
                             what a new chat from there would know (active path only)
  alog open [node] [--print | --seed] [--code]
                             new Claude Desktop chat from there (default: the head),
                             prefilled with what it remembers and a chat key; from a
                             code node, a new Claude Code session (files put back first)

  alog install <agent> [--shared | --global | --print]
                             hook alog into an agent (claude-code, cursor). With
                             --global, Claude Code sessions outside an alog project
                             are saved to the memory graph (~/.alog/spaces)
  alog install claude-desktop [--config FILE | --print]
                             memory-graph tools in Claude Desktop (restart it after)
  alog install vscode [--cursor] [--vsix FILE]
                             editor extension: who wrote this line, prompt, decisions,
                             restore any checkpoint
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
	case "run":
		err = cmdRun(os.Args[2:])
	case "search":
		err = cmdSearch(os.Args[2:])
	case "web":
		err = cmdWeb(os.Args[2:])
	case "rewind":
		err = cmdRewind(os.Args[2:])
	case "fork":
		err = cmdFork(os.Args[2:])
	case "mcp":
		err = cmdMCP(os.Args[2:])
	case "mode":
		err = cmdMode(os.Args[2:])
	case "space":
		err = cmdSpace(os.Args[2:])
	case "graph":
		err = cmdGraph(os.Args[2:])
	case "node":
		err = cmdNode(os.Args[2:])
	case "branch":
		err = cmdBranch(os.Args[2:])
	case "tree":
		err = cmdTree(os.Args[2:])
	case "context":
		err = cmdContext(os.Args[2:])
	case "open":
		err = cmdOpen(os.Args[2:])
	case "hook":
		err = cmdHook(os.Args[2:])
	case "capture-work":
		err = cmdCaptureWork(os.Args[2:])
	case "capture-import":
		err = cmdCaptureImport(os.Args[2:])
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
	configure(eng)
	if err := eng.Handle(ev); err != nil {
		eng.LogError(err)
		return err
	}
	return nil
}

// guardPrompt is Claude Code's prompt guard. When the session's node is no
// longer on the active path of the project's memory graph, it blocks the
// prompt (or warns, with "guard": "warn") and offers a new session from the
// head. It reports whether the prompt was blocked. Problems in alog never block.
func guardPrompt(ev event.Event) bool {
	dir := ev.Cwd
	if dir == "" {
		dir, _ = os.Getwd()
	}
	eng, err := engine.Open(dir)
	if err != nil {
		return false
	}
	cfg, _ := config.Load(eng.Store.Dir())
	if cfg.Guard == config.GuardOff {
		return false
	}
	c, err := eng.CheckSession(ev.Session)
	if err != nil {
		eng.LogError(err)
		return false
	}
	if !c.Behind {
		return false
	}
	msg := "alog: " + c.Reason + ". Its history holds a branch you moved away from."
	if pack, err := c.Space.Context(c.Graph.ID, c.Head); err == nil {
		msg += "\nStart a new session from the head, with only what the graph remembers up to there:\n  " +
			brain.NewCodeURL(brain.CodeSeed(pack), eng.Store.Root) +
			"\nor run `claude` again in this folder (a new session starts at the head)."
	}
	out := json.NewEncoder(os.Stdout)
	out.SetEscapeHTML(false) // keep the link's "&" readable
	if cfg.Guard == config.GuardWarn {
		_ = out.Encode(map[string]string{"systemMessage": msg})
		return false
	}
	_ = out.Encode(map[string]string{"decision": "block", "reason": msg})
	return true
}

// cmdHook is what an agent's hooks run. It never fails. It writes to stdout
// only what the agent requires: for Claude Code nothing (it adds a
// UserPromptSubmit hook's stdout to the agent's context) except the guard's
// JSON answer, and Cursor's {"continue":true} for beforeSubmitPrompt.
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
			if err == nil && ev != nil && ev.Kind == event.Prompt && guardPrompt(*ev) {
				return nil // blocked: the prompt never runs, so there's no turn to record
			}
			if err == nil && ev != nil {
				err = handleOrCapture(*ev)
			}
		}
	case "cursor":
		var raw []byte
		raw, err = io.ReadAll(os.Stdin)
		// Answer first, so a problem in alog can never hold up the prompt.
		if resp := cursor.Response(cursor.HookEventName(raw)); resp != nil {
			_, _ = os.Stdout.Write(resp)
		}
		if err == nil {
			var evs []event.Event
			evs, err = cursor.Translate(raw)
			for _, ev := range evs {
				if e := handle(ev, ""); e != nil {
					err = errors.Join(err, e)
				}
			}
		}
	default:
		err = fmt.Errorf("unknown agent %q (supported: claude-code, cursor)", args[0])
	}
	if err != nil && !*strict {
		fmt.Fprintln(os.Stderr, "alog:", err)
		return nil
	}
	return err
}

// cmdInstall adds (or removes) alog's hooks in an agent's settings.
//
// Claude Code: by default the project's .claude/settings.local.json, because
// the hook command holds this machine's path to alog and shouldn't be
// committed. --shared writes .claude/settings.json, --global ~/.claude/settings.json.
//
// Cursor: the project's .cursor/hooks.json (Cursor has no local-only file), or
// ~/.cursor/hooks.json with --global.
func cmdInstall(args []string, install bool) error {
	const usageLine = "usage: alog install|uninstall <claude-code | cursor | claude-desktop | vscode> [--shared | --global | --print] [--dir D]"
	if len(args) > 0 && args[0] == "vscode" {
		return cmdInstallEditor(args[1:], install)
	}
	if len(args) > 0 && args[0] == "claude-desktop" {
		return cmdInstallDesktop(args[1:], install)
	}
	if len(args) == 0 || (args[0] != "claude-code" && args[0] != cursor.AgentName) {
		return errors.New(usageLine)
	}
	agent := args[0]
	fs := flag.NewFlagSet("install", flag.ExitOnError)
	shared := fs.Bool("shared", false, "claude-code: use the project's committed .claude/settings.json")
	global := fs.Bool("global", false, "use the agent's user-wide settings (all projects: those with `alog init` get full history, Claude Code sessions elsewhere go to the memory graph)")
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
	command, events := claudecode.Command(exe), claudecode.Events
	if agent == cursor.AgentName {
		command, events = cursor.Command(exe), cursor.Events
	}
	if *printOnly {
		fmt.Printf("Hook command: %s\nEvents: %v\n", command, events)
		return nil
	}

	root, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	var path string
	switch {
	case agent == cursor.AgentName && *global:
		path = filepath.Join(home, ".cursor", "hooks.json")
	case agent == cursor.AgentName:
		path = filepath.Join(root, ".cursor", "hooks.json")
	case *global:
		path = filepath.Join(home, ".claude", "settings.json")
	case *shared:
		path = filepath.Join(root, ".claude", "settings.json")
	default:
		path = filepath.Join(root, ".claude", "settings.local.json")
	}

	// Inside a project, alog's own history keeps the previous file, so a .bak
	// would only be clutter. User-wide files aren't tracked, so back them up.
	backup := *global
	if !install {
		if agent == cursor.AgentName {
			err = cursor.Uninstall(path, backup)
		} else {
			err = claudecode.Uninstall(path, backup)
		}
		if err != nil {
			return err
		}
		fmt.Printf("Removed alog hooks from %s\n", path)
		return nil
	}

	if agent == cursor.AgentName {
		err = cursor.Install(path, command, backup)
	} else {
		err = claudecode.Install(path, command, backup)
	}
	if err != nil {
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
	switch {
	case *global:
		fmt.Println("  Run `alog init` in each project you want recorded.")
	default:
		fmt.Printf("  Recording %s sessions in %s\n", agent, root)
	}
	if agent == cursor.AgentName && !*global {
		fmt.Println("  Note: this file holds this machine's path to alog. Use --global, or keep it out of git, if you share the repo.")
	}
	fmt.Printf("  Optional: let the agent log its own decisions with the MCP server `%s mcp`\n", hookio.QuoteCommand(exe))
	return nil
}

func cmdLog(args []string) error {
	fs := flag.NewFlagSet("log", flag.ExitOnError)
	n := fs.Int("n", 20, "number of entries to show (0 = all)")
	asJSON := fs.Bool("json", false, "print entries as JSON (newest first)")
	dir := fs.String("dir", ".", "project directory")
	parseArgs(fs, args)

	eng, err := engine.Open(*dir)
	if err != nil {
		return err
	}
	if *asJSON {
		idx, err := index.Load(eng.Repo, eng.Store.Dir())
		if err != nil {
			return err
		}
		items := idx.Items
		if *n > 0 && len(items) > *n {
			items = items[:*n]
		}
		if items == nil {
			items = []index.Item{}
		}
		return printJSON(items)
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
	stdin := fs.Bool("stdin", false, "read the file's current text from stdin (an editor's unsaved buffer)")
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

	var contents io.Reader
	if *stdin {
		contents = os.Stdin
	}
	origins, err := history.WhyContents(eng.Repo, rel, start, end, contents)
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
