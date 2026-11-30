package index

import (
	"sort"
	"strings"
	"unicode"

	"alog/internal/record"
)

// Query is a parsed search: words that must all appear, plus filters.
//
//	rate limit                every word somewhere in the snapshot
//	"token bucket"            an exact phrase
//	file:auth.ts              touched a file whose path contains this
//	agent:cursor              recorded from this agent
//	session:a1b2              session id starts with this
//	kind:turn                 turn, gap, baseline or rewind
//	is:effect                 has flagged actions outside the project
//	is:inferred               has inferred decisions (is:logged: logged by the agent)
type Query struct {
	Words    []string
	File     string
	Agent    string
	Session  string
	Kind     string
	Effect   bool
	Inferred bool
	Logged   bool
}

// Empty reports whether the query has no words and no filters.
func (q Query) Empty() bool {
	return len(q.Words) == 0 && q.File == "" && q.Agent == "" && q.Session == "" && q.Kind == "" && !q.Effect && !q.Inferred && !q.Logged
}

// ParseQuery reads a search string.
func ParseQuery(s string) Query {
	var q Query
	for _, tok := range tokens(s) {
		key, val, ok := strings.Cut(tok, ":")
		if ok && val != "" {
			switch strings.ToLower(key) {
			case "file":
				q.File = strings.ToLower(val)
				continue
			case "agent":
				q.Agent = strings.ToLower(val)
				continue
			case "session":
				q.Session = val
				continue
			case "kind":
				q.Kind = strings.ToLower(val)
				continue
			case "is", "has":
				switch strings.ToLower(val) {
				case "effect", "effects":
					q.Effect = true
				case "inferred":
					q.Inferred = true
				case "logged":
					q.Logged = true
				}
				continue
			}
		}
		q.Words = append(q.Words, strings.ToLower(tok))
	}
	return q
}

// tokens splits on spaces, keeping "quoted phrases" together.
func tokens(s string) []string {
	var out []string
	var b strings.Builder
	quoted := false
	flush := func() {
		if t := strings.TrimSpace(b.String()); t != "" {
			out = append(out, t)
		}
		b.Reset()
	}
	for _, r := range s {
		switch {
		case r == '"':
			quoted = !quoted
			if !quoted {
				flush()
			}
		case unicode.IsSpace(r) && !quoted:
			flush()
		default:
			b.WriteRune(r)
		}
	}
	flush()
	return out
}

// Match is one field of a snapshot that a search word was found in.
type Match struct {
	Field   string `json:"field"` // prompt, decision, summary, file, effect, agent
	Snippet string `json:"snippet"`
}

// Hit is a snapshot matching a query.
type Hit struct {
	Item    Item    `json:"item"`
	Matches []Match `json:"matches"`
	Score   int     `json:"score"`
}

type field struct {
	name   string
	text   string
	weight int
}

func fields(it Item) []field {
	n := it.Note
	fs := []field{{"prompt", n.Prompt, 3}}
	for _, d := range n.Decisions {
		text := d.What + " — " + d.Why
		for _, a := range d.Alternatives {
			text += " · rejected " + a.Option + " " + a.RejectedBecause
		}
		if d.Revisit != "" {
			text += " · revisit " + d.Revisit
		}
		if d.Evidence != "" {
			text += " · “" + d.Evidence + "”"
		}
		fs = append(fs, field{"decision", text, 3})
	}
	for _, fx := range n.Effects {
		fs = append(fs, field{"effect", fx.Label + ": " + fx.Detail, 2})
	}
	for _, f := range it.Files {
		fs = append(fs, field{"file", f.Path, 2})
	}
	fs = append(fs, field{"summary", n.Summary, 1}, field{"agent", n.Agent, 1})
	for i := range fs {
		fs[i].text = strings.Join(strings.Fields(fs[i].text), " ") // one line, so match positions hold
	}
	return fs
}

// Search returns the snapshots matching q, best first (newest first among equals).
func (idx *Index) Search(q Query, limit int) []Hit {
	var hits []Hit
	for _, it := range idx.Items {
		if !filter(it, q) {
			continue
		}
		h := Hit{Item: it}
		ok := true
		seen := map[string]bool{}
		fs := fields(it)
		for _, w := range q.Words {
			found := false
			for _, f := range fs {
				if i := strings.Index(strings.ToLower(f.text), w); i >= 0 {
					found = true
					h.Score += f.weight
					key := f.name + "\x00" + f.text
					if !seen[key] {
						seen[key] = true
						h.Matches = append(h.Matches, Match{Field: f.name, Snippet: snippet(f.text, i, len(w))})
					}
				}
			}
			if !found {
				ok = false
				break
			}
		}
		if ok {
			hits = append(hits, h)
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Score > hits[j].Score })
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

func filter(it Item, q Query) bool {
	n := it.Note
	if q.Kind != "" && string(n.Kind) != q.Kind {
		return false
	}
	if q.Agent != "" && !strings.Contains(strings.ToLower(n.Agent), q.Agent) {
		return false
	}
	if q.Session != "" && !strings.HasPrefix(n.Session, q.Session) {
		return false
	}
	if q.Effect && len(n.Effects) == 0 {
		return false
	}
	if q.Inferred && !hasDecision(n, true) {
		return false
	}
	if q.Logged && !hasDecision(n, false) {
		return false
	}
	if q.File != "" {
		found := false
		for _, f := range it.Files {
			if strings.Contains(strings.ToLower(f.Path), q.File) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func hasDecision(n record.Note, inferred bool) bool {
	for _, d := range n.Decisions {
		if d.Inferred() == inferred {
			return true
		}
	}
	return false
}

// snippet cuts one-line text around a match at byte i, length n.
func snippet(text string, i, n int) string {
	const around = 60
	if i+n > len(text) { // lowercasing changed some byte lengths
		i, n = 0, 0
	}
	start, end := max(0, i-around), min(len(text), i+n+around)
	for start > 0 && !utf8Start(text[start]) {
		start--
	}
	for end < len(text) && !utf8Start(text[end]) {
		end++
	}
	s := text[start:end]
	if start > 0 {
		s = "…" + s
	}
	if end < len(text) {
		s += "…"
	}
	return s
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }
