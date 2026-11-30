package view

import (
	"fmt"
	"io"
	"strings"

	"alog/internal/index"
)

// RenderHits prints search results: each snapshot's header, then the matched
// fields with the search words highlighted.
func RenderHits(w io.Writer, hits []index.Hit, words []string, opts Options) {
	p := painter{on: opts.Color}
	for i, h := range hits {
		e := h.Item.Entry()
		fmt.Fprintln(w, header(p, e, h.Item.Note))
		for _, m := range h.Matches {
			fmt.Fprintf(w, "│   %s %s\n", p.dim(fmt.Sprintf("%-8s", m.Field)), highlight(p, m.Snippet, words))
		}
		if len(h.Matches) == 0 { // matched on filters only
			if prompt := strings.TrimSpace(h.Item.Note.Prompt); prompt != "" {
				fmt.Fprintf(w, "│   %s %s\n", p.dim(fmt.Sprintf("%-8s", "prompt")), firstLine(prompt, 100))
			}
			for _, fx := range h.Item.Note.Effects {
				fmt.Fprintf(w, "│   %s %s\n", p.dim(fmt.Sprintf("%-8s", "effect")), p.red(fx.Label+": "+fx.Detail))
			}
		}
		if i < len(hits)-1 {
			fmt.Fprintln(w, "│")
		}
	}
}

// highlight marks every case-insensitive occurrence of the words in s.
func highlight(p painter, s string, words []string) string {
	if !p.on || len(words) == 0 {
		return s
	}
	lower := strings.ToLower(s)
	mark := make([]bool, len(s))
	for _, w := range words {
		for from := 0; ; {
			i := strings.Index(lower[from:], w)
			if i < 0 || len(lower) != len(s) {
				break
			}
			for j := from + i; j < from+i+len(w); j++ {
				mark[j] = true
			}
			from += i + len(w)
		}
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		j := i
		for j < len(s) && mark[j] == mark[i] {
			j++
		}
		if mark[i] {
			b.WriteString(p.wrap("1;33", s[i:j]))
		} else {
			b.WriteString(s[i:j])
		}
		i = j
	}
	return b.String()
}

func firstLine(s string, n int) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > n {
		s = strings.ToValidUTF8(s[:n], "") + "…"
	}
	return s
}
