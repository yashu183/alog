package view

import (
	"fmt"
	"io"
	"strings"
	"time"

	"alog/internal/engine"
	"alog/internal/event"
	"alog/internal/history"
	"alog/internal/record"
)

const maxShownSummary = 3000

// RenderShow prints one snapshot in full: prompt, decisions, agent summary,
// tool steps, git position, files, and the diff when patch is non-empty.
func RenderShow(w io.Writer, t history.Turn, patch string, opts Options) {
	p := painter{on: opts.Color}
	e, n := t.Entry, t.Note
	fmt.Fprintln(w, header(p, e, n))
	fmt.Fprintln(w, p.dim("snapshot "+e.Hash))

	section := func(title string) { fmt.Fprintf(w, "\n%s\n", p.bold(title)) }

	switch n.Kind {
	case record.Turn:
		if !n.StartedAt.IsZero() && !n.EndedAt.IsZero() {
			fmt.Fprintln(w, p.dim(fmt.Sprintf("%s → %s (%s)",
				n.StartedAt.Local().Format("2006-01-02 15:04:05"),
				n.EndedAt.Local().Format("15:04:05"),
				n.EndedAt.Sub(n.StartedAt).Round(time.Second))))
		}

		section("Prompt")
		if strings.TrimSpace(n.Prompt) == "" {
			fmt.Fprintln(w, "  "+p.dim("(no prompt captured)"))
		} else {
			fmt.Fprintln(w, indentBlock(strings.TrimSpace(n.Prompt), "  "))
		}

		if len(n.Decisions) > 0 {
			title := "Decisions"
			if n.Extracted != "" {
				title += " " + p.dim("(◦ inferred by "+strings.TrimPrefix(n.Extracted, "model:")+", • logged by the agent)")
			}
			section(title)
			for _, d := range n.Decisions {
				decisionBlock(w, p, d)
			}
		}

		if strings.TrimSpace(n.Summary) != "" {
			section("Agent summary")
			fmt.Fprintln(w, indentBlock(engine.Truncate(strings.TrimSpace(n.Summary), maxShownSummary), "  "))
		}

		if len(t.Steps) > 0 {
			section(fmt.Sprintf("Steps (%d)", len(t.Steps)))
			for _, s := range t.Steps {
				mark := " "
				if s.Error != "" {
					mark = p.red("✗")
				}
				line := fmt.Sprintf("  %3d %s %-10s %s", s.N, mark, s.Tool, s.Detail)
				if s.Snapshot != "" {
					line += "  " + p.yellow("@"+short(s.Snapshot, 7))
				}
				fmt.Fprintln(w, strings.TrimRight(line, " "))
				if s.Error != "" {
					fmt.Fprintf(w, "        %s\n", p.red(engine.Truncate(s.Error, 100)))
				}
			}
		} else if len(n.Tools) > 0 {
			section("Tools")
			fmt.Fprintln(w, "  "+toolCounts(n.Tools))
		}

		if len(n.Effects) > 0 {
			section("Reached outside the project " + p.dim("(restoring files can't undo these)"))
			for _, fx := range n.Effects {
				fmt.Fprintf(w, "  %s %s\n", p.red(fmt.Sprintf("⚠ step %d · %s:", fx.Step, fx.Label)), fx.Detail)
			}
		}

		if n.GitBefore != nil || n.GitAfter != nil {
			section("Git")
			before, after := gitRef(n.GitBefore), gitRef(n.GitAfter)
			if before == after {
				fmt.Fprintln(w, "  "+after+p.dim(" (unchanged)"))
			} else {
				line := "  " + before + " → " + after
				if headMove(n) != "" {
					line += "  " + p.yellow("(HEAD moved)")
				}
				fmt.Fprintln(w, line)
			}
		}

	case record.Gap:
		fmt.Fprintln(w, "\n"+p.dim("Changed between agent turns: by you, another tool, or an agent alog isn't tracking."))
	case record.Baseline:
		fmt.Fprintln(w, "\n"+p.dim("The project as it was when alog started tracking it."))
		if n.ForkOf != "" {
			fmt.Fprintln(w, p.dim("Forked from "+n.ForkOf+"."))
		}
	case record.Rewind:
		fmt.Fprintln(w, "\n"+p.dim("Files put back as they were at snapshot "+n.Target+"."))
	case record.Step:
		fmt.Fprintln(w, "\n"+p.dim(fmt.Sprintf("The files right after step %d (%s) of turn %d. Diff is against the previous step.", n.Step, n.Tool, n.Turn)))
	}

	section(fmt.Sprintf("Files (%d)", len(e.Files)))
	fileLines(w, p, "  ", e.Files, 0, true)

	if patch != "" {
		fmt.Fprintln(w)
		fmt.Fprint(w, patch)
	}
}

// RenderDecisions prints decisions in the same form as alog show.
func RenderDecisions(w io.Writer, ds []event.DecisionPayload, opts Options) {
	p := painter{on: opts.Color}
	for _, d := range ds {
		decisionBlock(w, p, d)
	}
}

func decisionBlock(w io.Writer, p painter, d event.DecisionPayload) {
	fmt.Fprintf(w, "  %s %s\n", bullet(d), engine.FirstLine(d.What))
	if d.Why != "" {
		fmt.Fprintf(w, "      why: %s\n", engine.FirstLine(d.Why))
	}
	for _, a := range d.Alternatives {
		if a.RejectedBecause != "" {
			fmt.Fprintf(w, "      rejected: %s (%s)\n", engine.FirstLine(a.Option), engine.FirstLine(a.RejectedBecause))
		} else {
			fmt.Fprintf(w, "      rejected: %s\n", engine.FirstLine(a.Option))
		}
	}
	var meta []string
	if d.Confidence != "" {
		meta = append(meta, "confidence: "+d.Confidence)
	}
	if d.Reversible != nil {
		meta = append(meta, "reversible: "+map[bool]string{true: "yes", false: "no"}[*d.Reversible])
	}
	if len(meta) > 0 {
		fmt.Fprintf(w, "      %s\n", p.dim(strings.Join(meta, " · ")))
	}
	if len(d.Files) > 0 {
		fmt.Fprintf(w, "      %s\n", p.dim("files: "+strings.Join(d.Files, ", ")))
	}
	if d.Revisit != "" {
		fmt.Fprintf(w, "      %s\n", p.yellow("⚠ revisit: "+engine.FirstLine(d.Revisit)))
	}
	if d.Inferred() {
		by := strings.TrimPrefix(d.Source, "model:")
		if d.Evidence != "" {
			fmt.Fprintf(w, "      %s\n", p.dim(fmt.Sprintf("inferred by %s from: “%s”", by, engine.Truncate(d.Evidence, 160))))
		} else {
			fmt.Fprintf(w, "      %s\n", p.dim("inferred by "+by))
		}
	}
}

// bullet marks decisions the agent logged itself (•) apart from inferred ones (◦).
func bullet(d event.DecisionPayload) string {
	if d.Inferred() {
		return "◦"
	}
	return "•"
}

func toolCounts(tools map[string]int) string {
	names := make([]string, 0, len(tools))
	for name := range tools {
		names = append(names, name)
	}
	sortStrings(names)
	parts := make([]string, len(names))
	for i, name := range names {
		parts[i] = fmt.Sprintf("%s×%d", name, tools[name])
	}
	return strings.Join(parts, ", ")
}

func indentBlock(s, prefix string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if strings.TrimSpace(l) != "" {
			lines[i] = prefix + l
		} else {
			lines[i] = ""
		}
	}
	return strings.Join(lines, "\n")
}
