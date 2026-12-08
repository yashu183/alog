package view

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"alog/internal/brain"
)

// RenderTree prints a graph as a tree: the active path in full, inactive
// branches dimmed, the head marked.
func RenderTree(w io.Writer, g brain.Graph, nodes []brain.Node, active map[string]bool, opts Options) {
	p := painter{on: opts.Color}
	fmt.Fprintf(w, "%s  %s\n", p.bold(g.Name), p.dim(fmt.Sprintf("%s · %d %s", g.ID, len(nodes), plural(len(nodes), "node", "nodes"))))
	if g.Branch != "" {
		fmt.Fprintf(w, "%s\n", p.dim("follows git branch "+g.Branch))
	}
	if len(nodes) == 0 {
		fmt.Fprintln(w, p.dim("  empty: the first checkpoint starts it"))
		return
	}
	fmt.Fprintln(w, p.dim("◉ head  ● active path  ○ inactive"))
	fmt.Fprintln(w)

	children := map[string][]brain.Node{}
	for _, n := range nodes {
		children[n.Parent] = append(children[n.Parent], n)
	}
	for _, kids := range children {
		sort.SliceStable(kids, func(i, j int) bool { return kids[i].Created.Before(kids[j].Created) })
	}
	var walk func(n brain.Node, prefix, branch string)
	walk = func(n brain.Node, prefix, branch string) {
		mark, title := "○", p.dim(n.Title)
		switch {
		case n.ID == g.Head:
			mark, title = p.green("◉"), p.bold(n.Title)
		case active[n.ID]:
			mark, title = p.cyan("●"), n.Title
		}
		meta := string(n.Kind)
		if n.CopiedFrom != "" {
			meta += " · copied from " + n.CopiedFrom
		}
		if n.ID == g.Head {
			meta += " · head"
		} else if !active[n.ID] {
			meta += " · inactive"
		}
		fmt.Fprintf(w, "%s%s%s %s  %s  %s\n", prefix, branch, mark, p.dim(n.ID), title, p.dim(meta))
		kids := children[n.ID]
		next := prefix
		switch branch {
		case "├─":
			next += "│ "
		case "└─":
			next += "  "
		}
		for i, k := range kids {
			b := "├─"
			if i == len(kids)-1 {
				b = "└─"
			}
			walk(k, next, b)
		}
	}
	for _, root := range children[""] {
		walk(root, "", "")
	}
}

// RenderNode prints one node in full.
func RenderNode(w io.Writer, n brain.Node, status string, opts Options) {
	p := painter{on: opts.Color}
	fmt.Fprintf(w, "%s  %s\n", p.bold(n.Title), p.dim(n.ID))
	fmt.Fprintf(w, "%s\n", p.dim(fmt.Sprintf("%s · %s · %s", n.Kind, status, n.Created.Local().Format("2006-01-02 15:04"))))
	if n.Parent != "" {
		fmt.Fprintf(w, "%s\n", p.dim("parent "+n.Parent))
	}
	if n.Source != "" {
		fmt.Fprintf(w, "%s\n", p.dim("from "+n.Source))
	}
	if n.CopiedFrom != "" {
		fmt.Fprintf(w, "%s\n", p.dim("copied from graph "+n.CopiedFrom))
	}
	if n.Summary != "" {
		fmt.Fprintf(w, "\n%s\n", n.Summary)
	}
	if d := n.Decision; d != nil {
		fmt.Fprintf(w, "\n%s %s\n", p.green("decided:"), d.Choice)
		if len(d.Rejected) > 0 {
			fmt.Fprintf(w, "%s %s\n", p.yellow("rejected:"), strings.Join(d.Rejected, " · "))
		}
		if d.Why != "" {
			fmt.Fprintf(w, "%s %s\n", p.dim("why:"), d.Why)
		}
		switch {
		case d.By == "user" && d.ProposedBy == "agent":
			fmt.Fprintf(w, "%s the agent proposed it, you accepted: “%s”\n", p.dim("who:"), d.Accepted)
		case d.By == "user":
			fmt.Fprintf(w, "%s you decided\n", p.dim("who:"))
		case d.By == "agent":
			fmt.Fprintf(w, "%s the agent proposed (you haven't answered yet)\n", p.dim("who:"))
		}
		if d.Evidence != "" {
			fmt.Fprintf(w, "%s “%s”\n", p.dim("from the conversation:"), d.Evidence)
		}
	}
	if len(n.Questions) > 0 {
		fmt.Fprintf(w, "\n%s\n", p.dim("open questions:"))
		for _, q := range n.Questions {
			fmt.Fprintf(w, "  - %s\n", q)
		}
	}
}
