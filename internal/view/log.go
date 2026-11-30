// Package view renders alog history for the terminal.
package view

import (
	"encoding/json"
	"fmt"
	"io"

	"alog/internal/engine"
	"alog/internal/record"
	"alog/internal/shadow"
)

// Options control rendering.
type Options struct {
	Color    bool
	MaxFiles int // files listed per entry before "… and N more"
}

type painter struct{ on bool }

func (p painter) wrap(code, s string) string {
	if !p.on {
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
		var n record.Note
		if e.Note != "" {
			_ = json.Unmarshal([]byte(e.Note), &n)
		}
		ts := e.Date.Local().Format("2006-01-02 15:04")

		switch n.Kind {
		case record.Turn:
			fmt.Fprintln(w, p.bold(fmt.Sprintf("◆ turn %d · %s · %s · %s", n.Turn, ts, n.Agent, short(n.Session, 12)))+p.dim(gitLabel(n)))
			prompt := engine.FirstLine(n.Prompt)
			if prompt == "" {
				prompt = p.dim("(no prompt captured)")
			} else {
				prompt = engine.Truncate(prompt, 100)
			}
			fmt.Fprintf(w, "│ %s %s\n", p.cyan("❯"), prompt)
			for _, d := range n.Decisions {
				line := "• " + engine.FirstLine(d.What)
				if d.Why != "" {
					line += " — " + engine.FirstLine(d.Why)
				}
				fmt.Fprintf(w, "│   %s\n", engine.Truncate(line, 110))
				if d.Revisit != "" {
					fmt.Fprintf(w, "│     %s\n", p.yellow("⚠ revisit: "+engine.Truncate(engine.FirstLine(d.Revisit), 90)))
				}
			}
			if len(n.Decisions) == 0 && n.Summary != "" {
				fmt.Fprintf(w, "│   %s\n", p.dim("↳ "+engine.Truncate(engine.FirstLine(n.Summary), 100)))
			}
			if moved := headMove(n); moved != "" {
				fmt.Fprintf(w, "│   %s\n", p.yellow(moved))
			}
			renderFiles(w, p, e.Files, opts.MaxFiles, true)
		case record.Gap:
			fmt.Fprintln(w, p.bold(fmt.Sprintf("◇ outside agent turns · %s", ts)))
			renderFiles(w, p, e.Files, opts.MaxFiles, false)
		case record.Baseline:
			noun := "files"
			if len(e.Files) == 1 {
				noun = "file"
			}
			fmt.Fprintln(w, p.bold(fmt.Sprintf("○ baseline · %s", ts))+p.dim(fmt.Sprintf(" · %d %s", len(e.Files), noun)))
		default:
			fmt.Fprintln(w, p.bold(fmt.Sprintf("· %s · %s", short(e.Hash, 8), ts)))
			renderFiles(w, p, e.Files, opts.MaxFiles, false)
		}
		if i < len(entries)-1 {
			fmt.Fprintln(w, "│")
		}
	}
}

func renderFiles(w io.Writer, p painter, files []shadow.FileStat, max int, sayNone bool) {
	if len(files) == 0 {
		if sayNone {
			fmt.Fprintf(w, "│   %s\n", p.dim("(no file changes)"))
		}
		return
	}
	for i, f := range files {
		if i == max {
			fmt.Fprintf(w, "│   %s\n", p.dim(fmt.Sprintf("… and %d more", len(files)-max)))
			return
		}
		stat := p.dim("binary")
		if !f.Binary {
			stat = p.green(fmt.Sprintf("+%d", f.Added)) + " " + p.red(fmt.Sprintf("−%d", f.Deleted))
		}
		fmt.Fprintf(w, "│   %s %s\n", f.Path, stat)
	}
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
	label := g.Branch
	if label == "" {
		label = "detached"
	}
	if g.Head != "" {
		label += "@" + short(g.Head, 7)
	}
	return " · " + label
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

func short(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
