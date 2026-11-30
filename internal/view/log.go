// Package view renders alog history for the terminal.
package view

import (
	"fmt"
	"io"

	"alog/internal/engine"
	"alog/internal/event"
	"alog/internal/record"
	"alog/internal/shadow"
)

// Options control rendering.
type Options struct {
	Color    bool
	MaxFiles int // files listed per entry before "… and N more" (log view)
}

type painter struct{ on bool }

func (p painter) wrap(code, s string) string {
	if !p.on || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}
func (p painter) bold(s string) string   { return p.wrap("1", s) }
func (p painter) dim(s string) string    { return p.wrap("2", s) }
func (p painter) cyan(s string) string   { return p.wrap("36", s) }
func (p painter) yellow(s string) string { return p.wrap("33", s) }
func (p painter) green(s string) string  { return p.wrap("32", s) }
func (p painter) red(s string) string    { return p.wrap("31", s) }

// RenderLog prints history newest first, like `git log --graph`.
func RenderLog(w io.Writer, entries []shadow.Entry, opts Options) {
	p := painter{on: opts.Color}
	if opts.MaxFiles <= 0 {
		opts.MaxFiles = 8
	}
	for i, e := range entries {
		n := record.Parse(e.Note)
		fmt.Fprintln(w, header(p, e, n))
		switch n.Kind {
		case record.Turn:
			turnLines(w, p, "│ ", n, n.Decisions)
			fileLines(w, p, "│   ", e.Files, opts.MaxFiles, true)
		case record.Baseline:
		default:
			fileLines(w, p, "│   ", e.Files, opts.MaxFiles, false)
		}
		if i < len(entries)-1 {
			fmt.Fprintln(w, "│")
		}
	}
}

// header is the one-line title of a snapshot, e.g.
// "◆ 3f2a1b9 · turn 7 · 2026-11-25 14:02 · claude-code · a1b2c3 · main@e4f5a6b".
func header(p painter, e shadow.Entry, n record.Note) string {
	ts := e.Date.Local().Format("2006-01-02 15:04")
	hash := p.yellow(short(e.Hash, 7))
	switch n.Kind {
	case record.Turn:
		return p.bold("◆ ") + hash +
			p.bold(fmt.Sprintf(" · turn %d · %s · %s · %s", n.Turn, ts, n.Agent, short(n.Session, 12))) +
			p.dim(gitLabel(n))
	case record.Gap:
		return p.bold("◇ ") + hash + p.bold(" · outside agent turns · "+ts)
	case record.Baseline:
		title := " · baseline · "
		if n.ForkOf != "" {
			title = " · baseline (forked from " + n.ForkOf + ") · "
		}
		return p.bold("○ ") + hash + p.bold(title+ts) +
			p.dim(fmt.Sprintf(" · %d %s", len(e.Files), plural(len(e.Files), "file", "files")))
	case record.Rewind:
		return p.bold("↺ ") + hash + p.bold(" · rewound to "+short(n.Target, 7)+" · "+ts)
	case record.Step:
		return p.bold("▸ ") + hash + p.bold(fmt.Sprintf(" · turn %d step %d · %s · %s · %s", n.Turn, n.Step, n.Tool, ts, n.Agent))
	default:
		return p.bold("· ") + hash + p.bold(" · "+ts)
	}
}

// turnLines prints a turn's prompt, the given decisions (or the agent's
// summary when there are none) and any HEAD move, one line each.
func turnLines(w io.Writer, p painter, prefix string, n record.Note, decisions []event.DecisionPayload) {
	prompt := engine.FirstLine(n.Prompt)
	if prompt == "" {
		prompt = p.dim("(no prompt captured)")
	} else {
		prompt = engine.Truncate(prompt, 100)
	}
	fmt.Fprintf(w, "%s%s %s\n", prefix, p.cyan("❯"), prompt)
	for _, d := range decisions {
		line := bullet(d) + " " + engine.FirstLine(d.What)
		if d.Why != "" {
			line += " — " + engine.FirstLine(d.Why)
		}
		fmt.Fprintf(w, "%s  %s\n", prefix, engine.Truncate(line, 110))
		if d.Revisit != "" {
			fmt.Fprintf(w, "%s    %s\n", prefix, p.yellow("⚠ revisit: "+engine.Truncate(engine.FirstLine(d.Revisit), 90)))
		}
	}
	if len(n.Decisions) == 0 && n.Summary != "" {
		fmt.Fprintf(w, "%s  %s\n", prefix, p.dim("↳ "+engine.Truncate(engine.FirstLine(n.Summary), 100)))
	}
	for _, fx := range n.Effects {
		fmt.Fprintf(w, "%s  %s\n", prefix, p.red(engine.Truncate(fmt.Sprintf("⚠ %s (step %d): %s", fx.Label, fx.Step, fx.Detail), 110)))
	}
	if moved := headMove(n); moved != "" {
		fmt.Fprintf(w, "%s  %s\n", prefix, p.yellow(moved))
	}
}

// fileLines lists changed files with line counts, up to max (0 = no limit).
func fileLines(w io.Writer, p painter, prefix string, files []shadow.FileStat, max int, sayNone bool) {
	if len(files) == 0 {
		if sayNone {
			fmt.Fprintf(w, "%s%s\n", prefix, p.dim("(no file changes)"))
		}
		return
	}
	for i, f := range files {
		if max > 0 && i == max {
			fmt.Fprintf(w, "%s%s\n", prefix, p.dim(fmt.Sprintf("… and %d more", len(files)-max)))
			return
		}
		fmt.Fprintf(w, "%s%s %s\n", prefix, f.Path, fileStat(p, f))
	}
}

func fileStat(p painter, f shadow.FileStat) string {
	if f.Binary {
		return p.dim("binary")
	}
	return p.green(fmt.Sprintf("+%d", f.Added)) + " " + p.red(fmt.Sprintf("−%d", f.Deleted))
}

// gitLabel shows where the project's own git stood, e.g. " · main@a1b2c3d".
func gitLabel(n record.Note) string {
	g := n.GitAfter
	if g == nil {
		g = n.GitBefore
	}
	if g == nil {
		return ""
	}
	return " · " + gitRef(g)
}

func gitRef(g *record.GitRef) string {
	if g == nil {
		return "(not a git repo)"
	}
	label := g.Branch
	if label == "" {
		label = "detached"
	}
	if g.Head != "" {
		label += "@" + short(g.Head, 7)
	}
	return label
}

// headMove describes the project's HEAD changing during the turn (the agent
// committed, switched branch, etc.).
func headMove(n record.Note) string {
	if n.GitBefore == nil || n.GitAfter == nil || n.GitAfter.Head == "" || n.GitBefore.Head == n.GitAfter.Head {
		return ""
	}
	before := short(n.GitBefore.Head, 7)
	if before == "" {
		before = "(no commits)"
	}
	return fmt.Sprintf("⎇ HEAD moved %s → %s", before, short(n.GitAfter.Head, 7))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func short(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// Colors colours text for commands that print their own output.
type Colors struct{ p painter }

// Painter returns Colors, or plain text when color is false.
func Painter(color bool) Colors { return Colors{p: painter{on: color}} }

func (c Colors) Green(s string) string  { return c.p.green(s) }
func (c Colors) Yellow(s string) string { return c.p.yellow(s) }
func (c Colors) Red(s string) string    { return c.p.red(s) }
func (c Colors) Dim(s string) string    { return c.p.dim(s) }
