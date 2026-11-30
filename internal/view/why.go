package view

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"alog/internal/engine"
	"alog/internal/history"
	"alog/internal/record"
	"alog/internal/shadow"
)

// maxWhyLines is how many source lines are quoted per origin.
const maxWhyLines = 6

// RenderWhy explains which turn (and prompt and decision) last changed each
// group of lines in path.
func RenderWhy(w io.Writer, path string, origins []history.Origin, opts Options) {
	p := painter{on: opts.Color}
	for i, o := range origins {
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "%s %s\n", p.bold(path+":"+lineRanges(o.Lines)), p.dim(plural(len(o.Lines), "(1 line)", fmt.Sprintf("(%d lines)", len(o.Lines)))))

		if o.Uncommitted {
			fmt.Fprintln(w, p.bold("· not recorded yet"))
			quoteLines(w, p, o.Lines)
			fmt.Fprintf(w, "│ %s\n", p.dim("Changed after the last snapshot. It will be attributed when the current turn ends or the next one starts."))
			continue
		}

		fmt.Fprintln(w, header(p, o.Entry, o.Note))
		quoteLines(w, p, o.Lines)
		switch o.Note.Kind {
		case record.Turn:
			turnLines(w, p, "│ ", o.Note, history.RelevantDecisions(o.Note, path))
		case record.Gap:
			fmt.Fprintf(w, "│ %s\n", p.dim("Changed between agent turns: by you, another tool, or an agent alog isn't tracking."))
		case record.Baseline:
			fmt.Fprintf(w, "│ %s\n", p.dim("Already there when alog started tracking. Try `git blame` for older history."))
		}
		fmt.Fprintf(w, "│ %s\n", p.dim("→ alog show "+short(o.Entry.Hash, 7)))
	}
}

func quoteLines(w io.Writer, p painter, lines []shadow.BlameLine) {
	width := len(fmt.Sprint(lines[len(lines)-1].Line))
	for i, l := range lines {
		if i == maxWhyLines {
			fmt.Fprintf(w, "│ %s\n", p.dim(fmt.Sprintf("… %d more lines", len(lines)-maxWhyLines)))
			return
		}
		fmt.Fprintf(w, "│ %s %s\n", p.dim(fmt.Sprintf("%*d │", width, l.Line)), engine.Truncate(strings.TrimRight(l.Text, " \t"), 110))
	}
}

// lineRanges compresses line numbers: 3,4,5,9 -> "3-5,9".
func lineRanges(lines []shadow.BlameLine) string {
	nums := make([]int, len(lines))
	for i, l := range lines {
		nums[i] = l.Line
	}
	sort.Ints(nums)
	var parts []string
	for i := 0; i < len(nums); {
		j := i
		for j+1 < len(nums) && nums[j+1] == nums[j]+1 {
			j++
		}
		if i == j {
			parts = append(parts, fmt.Sprint(nums[i]))
		} else {
			parts = append(parts, fmt.Sprintf("%d-%d", nums[i], nums[j]))
		}
		i = j + 1
	}
	return strings.Join(parts, ",")
}

func sortStrings(s []string) { sort.Strings(s) }
