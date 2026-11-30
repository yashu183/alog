package engine

import (
	"fmt"
	"sort"
	"strings"

	"alog/internal/record"
)

const (
	maxSubject = 72
	maxPrompt  = 4000
	maxSummary = 1500
)

// turnMessage builds a commit message that reads well in plain `git log`:
// prompt as the subject, then the full prompt, decisions, tools and trailers.
func turnMessage(n record.Note) string {
	var b strings.Builder
	b.WriteString(Subject(n.Prompt))
	b.WriteString("\n\n")

	if strings.TrimSpace(n.Prompt) != "" {
		b.WriteString("Prompt:\n")
		b.WriteString(indent(Truncate(strings.TrimSpace(n.Prompt), maxPrompt)))
		b.WriteString("\n\n")
	}

	if len(n.Decisions) > 0 {
		b.WriteString("Decisions:\n")
		for _, d := range n.Decisions {
			fmt.Fprintf(&b, "- %s\n", oneLine(d.What))
			if d.Why != "" {
				fmt.Fprintf(&b, "  why: %s\n", oneLine(d.Why))
			}
			for _, alt := range d.Alternatives {
				if alt.RejectedBecause != "" {
					fmt.Fprintf(&b, "  rejected: %s (%s)\n", oneLine(alt.Option), oneLine(alt.RejectedBecause))
				} else {
					fmt.Fprintf(&b, "  rejected: %s\n", oneLine(alt.Option))
				}
			}
			if d.Revisit != "" {
				fmt.Fprintf(&b, "  revisit: %s\n", oneLine(d.Revisit))
			}
		}
		b.WriteString("\n")
	} else if strings.TrimSpace(n.Summary) != "" {
		b.WriteString("Agent summary:\n")
		b.WriteString(indent(Truncate(strings.TrimSpace(n.Summary), maxSummary)))
		b.WriteString("\n\n")
	}

	if len(n.Tools) > 0 {
		names := make([]string, 0, len(n.Tools))
		for name := range n.Tools {
			names = append(names, name)
		}
		sort.Strings(names)
		parts := make([]string, len(names))
		for i, name := range names {
			parts[i] = fmt.Sprintf("%s×%d", oneLine(name), n.Tools[name])
		}
		fmt.Fprintf(&b, "Tools: %s\n\n", strings.Join(parts, ", "))
	}

	// Trailers must be the final paragraph.
	b.WriteString("Alog-Kind: turn\n")
	fmt.Fprintf(&b, "Alog-Agent: %s\n", oneLine(n.Agent))
	fmt.Fprintf(&b, "Alog-Session: %s\n", oneLine(n.Session))
	fmt.Fprintf(&b, "Alog-Turn: %d\n", n.Turn)
	if g := n.GitAfter; g != nil {
		if g.Branch != "" {
			fmt.Fprintf(&b, "Alog-Git-Branch: %s\n", g.Branch)
		}
		if g.Head != "" {
			fmt.Fprintf(&b, "Alog-Git-Head: %s\n", g.Head)
		}
	}
	return b.String()
}

// Subject is the first non-empty line of a prompt, shortened for a commit subject.
func Subject(prompt string) string {
	line := FirstLine(prompt)
	if line == "" {
		return "(no prompt captured)"
	}
	return Truncate(line, maxSubject)
}

// FirstLine returns the first non-blank line with whitespace collapsed.
func FirstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.Join(strings.Fields(line), " "); t != "" {
			return t
		}
	}
	return ""
}

// Truncate shortens s to at most n runes, ending in "…" when cut.
func Truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func indent(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if strings.TrimSpace(l) == "" {
			lines[i] = ""
		} else {
			lines[i] = "  " + l
		}
	}
	return strings.Join(lines, "\n")
}
