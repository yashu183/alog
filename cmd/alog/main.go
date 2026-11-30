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

	"alog/internal/engine"
	"alog/internal/event"
	"alog/internal/store"
	"alog/internal/view"
)

var version = "0.1.0-dev"

const usage = `alog: git history for agent work

Usage:
  alog init [dir]            start tracking a project (records a baseline snapshot)
  alog event [--dir D]       read agent events (JSON, one or more) from stdin
  alog log [-n N] [--dir D]  show history: prompts, decisions, changed files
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
		target := dir
		if target == "" {
			target = ev.Cwd
		}
		if target == "" {
			target, _ = os.Getwd()
		}
		eng, err := engine.Open(target)
		if errors.Is(err, store.ErrNotInitialized) {
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if err := eng.Handle(ev); err != nil {
			eng.LogError(err)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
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
