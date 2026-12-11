package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"alog/internal/adapter/claudecode"
	"alog/internal/brain"
	"alog/internal/capture"
	"alog/internal/config"
	"alog/internal/event"
	"alog/internal/extract"
	"alog/internal/store"
)

// handleOrCapture records a Claude Code event in its alog project, or, when
// the session's folder isn't one, queues the turn for the memory graph.
//
// In manual mode no turn is captured or distilled: a session start gets its
// key on the folder's decision graph instead, and a project still records
// its code snapshots.
func handleOrCapture(ev event.Event) error {
	target := ev.Cwd
	if target == "" {
		target, _ = os.Getwd()
	}
	home, err := brain.Home()
	if err != nil {
		return err
	}
	if homeMode(home) == config.ModeManual {
		var errs []error
		switch ev.Kind {
		case event.SessionStart:
			errs = append(errs, manualSessionStart(home, ev, os.Stdout))
		case event.Prompt:
			errs = append(errs, hookContext(os.Stdout, "UserPromptSubmit", capture.ManualReminder))
		}
		if _, err := store.Find(target); !errors.Is(err, store.ErrNotInitialized) {
			errs = append(errs, handle(ev, ""))
		}
		return errors.Join(errs...)
	}
	if _, err := store.Find(target); !errors.Is(err, store.ErrNotInitialized) {
		return handle(ev, "")
	}
	queued, err := capture.Handle(home, ev)
	if err != nil {
		logCaptureError(home, err)
		return err
	}
	if queued {
		startCaptureWork(home, ev.Agent, ev.Session)
	}
	return nil
}

// homeMode is the mode in alog's home config: auto unless it says manual.
func homeMode(home string) string {
	cfg, err := config.Load(home)
	if err != nil {
		return config.ModeAuto
	}
	return cfg.Mode
}

// manualSessionStart hands a Claude Code session its key on its folder's
// decision graph, as SessionStart context Claude reads.
func manualSessionStart(home string, ev event.Event, w io.Writer) error {
	start, err := capture.StartManual(home, ev)
	if err != nil {
		logCaptureError(home, err)
		return err
	}
	return hookContext(w, "SessionStart", start.Context)
}

// hookContext writes text as context Claude Code adds for a hook event.
func hookContext(w io.Writer, hookEvent, text string) error {
	out := json.NewEncoder(w)
	out.SetEscapeHTML(false)
	return out.Encode(map[string]any{"hookSpecificOutput": map[string]string{
		"hookEventName":     hookEvent,
		"additionalContext": text,
	}})
}

// startCaptureWork turns the session's queued turns into memory in a
// detached process, so the agent's hook returns at once.
func startCaptureWork(home, agent, session string) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(exe, "capture-work", agent, session)
	cmd.Dir = home
	detach(cmd)
	if err := cmd.Start(); err != nil {
		logCaptureError(home, fmt.Errorf("starting capture: %w", err))
		return
	}
	_ = cmd.Process.Release()
}

// cmdCaptureWork is the background run started after a captured turn.
func cmdCaptureWork(args []string) error {
	if len(args) != 2 {
		return errors.New("usage: alog capture-work <agent> <session>")
	}
	home, err := brain.Home()
	if err != nil {
		return err
	}
	return runCaptureWork(home, capture.Session{Agent: args[0], ID: args[1]})
}

func runCaptureWork(home string, sess capture.Session) error {
	cfg, err := config.Load(home)
	if err != nil {
		return err
	}
	distill := func(ctx context.Context, in extract.TurnInput) (extract.Distilled, string, error) {
		return extract.RunDistill(ctx, cfg.Extract, in)
	}
	err = capture.Work(context.Background(), home, sess, distill, transcriptReading, func(err error) { logCaptureError(home, err) })
	if err != nil {
		logCaptureError(home, err)
	}
	return err
}

// transcriptReading reads a turn's Claude Code transcript: the agent's
// readable reasoning for it (Claude Code often keeps only a signature, so
// usually empty), the person's earlier messages in the session, and whether
// the agent saved the turn itself with alog's tools. The transcript is only
// read.
func transcriptReading(t capture.Turn) capture.Reading {
	if t.Transcript == "" {
		return capture.Reading{}
	}
	var earlier []string
	for _, x := range claudecode.Turns(t.Transcript) {
		if !x.Start.Before(t.Start.Add(-5*time.Second)) && (t.End.IsZero() || !x.Start.After(t.End)) {
			return capture.Reading{Reasoning: x.Reasoning, Earlier: earlier, Saved: savedWithAlog(x.Tools)}
		}
		if p := capture.CleanPrompt(x.Prompt); p != "" {
			earlier = append(earlier, p)
		}
	}
	return capture.Reading{}
}

// savedWithAlog is true when tools include one of alog's MCP tools that save
// nodes: the turn is already in the graph.
func savedWithAlog(tools []string) bool {
	for _, t := range tools {
		switch t {
		case "mcp__alog__checkpoint", "mcp__alog__decide", "mcp__alog__new_graph":
			return true
		}
	}
	return false
}

// cmdCaptureImport turns a past Claude Code session into memory, from its
// transcript: what the hooks would have saved had they been installed.
func cmdCaptureImport(args []string) error {
	fs := flag.NewFlagSet("capture-import", flag.ExitOnError)
	cwd := fs.String("cwd", "", "the session's folder (decides the space; default: the Claude Code space)")
	_ = fs.Parse(args)
	if fs.NArg() != 1 {
		return errors.New("usage: alog capture-import [--cwd DIR] <transcript.jsonl>")
	}
	path := fs.Arg(0)
	home, err := brain.Home()
	if err != nil {
		return err
	}
	var turns []capture.Turn
	for _, t := range claudecode.Turns(path) {
		turns = append(turns, capture.Turn{Prompt: t.Prompt, Reply: t.Reply, Transcript: path, Start: t.Start})
	}
	if len(turns) == 0 {
		return fmt.Errorf("no turns in %s", path)
	}
	sess := capture.Session{Agent: claudecode.AgentName, ID: "import-" + strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)) + "-" + time.Now().Format("150405")}
	if err := capture.Enqueue(home, sess, *cwd, turns); err != nil {
		return err
	}
	fmt.Printf("importing %d turns (the local model takes a while per turn)…\n", len(turns))
	return runCaptureWork(home, sess)
}

func logCaptureError(home string, err error) {
	f, ferr := os.OpenFile(filepath.Join(home, "errors.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if ferr != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s capture: %v\n", time.Now().Format(time.RFC3339), err)
}
