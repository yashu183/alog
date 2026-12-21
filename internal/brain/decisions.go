package brain

import (
	"strings"
	"unicode"

	"alog/internal/redact"
)

// CurrentDecisions returns the decisions on path that no later decision on
// it revises.
func CurrentDecisions(path []Node) []Node {
	revised := map[string]bool{}
	for _, n := range path {
		if n.Revises != "" {
			revised[n.Revises] = true
		}
	}
	var out []Node
	for _, n := range path {
		if n.Kind == Decision && n.Decision != nil && !revised[n.ID] {
			out = append(out, n)
		}
	}
	return out
}

// Repeats returns the decision in known that choice says again, or nil. A
// choice repeats a decision when at least two thirds of its words are in the
// decision's title and choice, and so is every number and negation in it ($59
// instead of $49, or "no trial" against "a trial", is a new decision). It errs
// towards keeping: a repeat let through costs a click, a decision taken for a
// repeat is lost. Rejected options aren't compared, so bringing one back is new.
func Repeats(choice string, known []Node) *Node {
	w := words(choice)
	if len(w) < 2 {
		return nil
	}
	for i := range known {
		if sameWords(w, words(known[i].Title+" "+known[i].Decision.Choice)) {
			return &known[i]
		}
	}
	return nil
}

func sameWords(w, k map[string]bool) bool {
	hits := 0
	for word := range w {
		if k[word] {
			hits++
		} else if negations[word] || (word[0] >= '0' && word[0] <= '9') {
			return false
		}
	}
	return 3*hits >= 2*len(w)
}

var negations = map[string]bool{"no": true, "not": true, "never": true, "without": true, "don": true, "dont": true}

var stopWords = map[string]bool{"a": true, "an": true, "and": true, "the": true, "of": true, "to": true, "in": true,
	"on": true, "for": true, "with": true, "from": true, "at": true, "by": true, "or": true, "is": true, "be": true,
	"we": true, "it": true, "as": true}

// words splits text into lowercase words without stop words, plurals folded
// ("seats" is "seat").
func words(text string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if stopWords[w] {
			continue
		}
		if len(w) > 3 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") {
			w = w[:len(w)-1]
		}
		out[w] = true
	}
	return out
}

func cleanChoice(c Choice) Choice {
	c.Choice = redact.String(oneLine(c.Choice))
	c.Why = redact.String(oneLine(c.Why))
	c.Evidence = redact.String(oneLine(c.Evidence))
	if c.By != ByUser && c.By != ByAgent {
		c.By = ""
	}
	var rej []string
	for _, r := range c.Rejected {
		if r = redact.String(oneLine(r)); r != "" {
			rej = append(rej, r)
		}
	}
	c.Rejected = rej
	return c
}

// Preview is what a chat continuing from nid would remember, for any node,
// active or not. Only the graph view uses it, to show the user what a node
// holds before they continue from it: chats get Context, which refuses
// inactive nodes.
func (s *Space) Preview(gid, nid string) (Pack, error) {
	g, err := s.loadGraph(gid)
	if err != nil {
		return Pack{}, err
	}
	path, err := s.Path(gid, nid)
	if err != nil {
		return Pack{}, err
	}
	p := Pack{Space: s.Info.Name, Graph: g.Name, GraphID: g.ID, Node: nid, Head: g.Head, Path: path}
	p.Fingerprint = Fingerprint(path)
	p.Markdown = render(p)
	return p, nil
}
