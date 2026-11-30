package extract

import (
	"path"
	"regexp"
	"strings"
)

// maxDecisions caps how many inferred decisions one turn gets.
const maxDecisions = 5

var (
	markup = regexp.MustCompile("[*`_>#\"'“”‘’]")
	spaces = regexp.MustCompile(`\s+`)
)

// normalize lowercases text and drops markdown and quote marks, so sentences
// that differ only in formatting compare equal.
func normalize(s string) string {
	s = markup.ReplaceAllString(strings.ToLower(s), "")
	return strings.TrimSpace(spaces.ReplaceAllString(s, " "))
}

// tidy trims s to one line of at most n bytes.
func tidy(s string, n int) string {
	s = strings.TrimSpace(spaces.ReplaceAllString(s, " "))
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

// matchFiles keeps the files that the turn really changed, in the turn's own
// spelling. Models shorten or invent paths.
func matchFiles(claimed, changed []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, c := range claimed {
		c = strings.TrimPrefix(strings.TrimSpace(c), "./")
		if c == "" {
			continue
		}
		for _, f := range changed {
			if seen[f] {
				continue
			}
			if f == c || strings.HasSuffix(f, "/"+c) || strings.HasSuffix(c, "/"+f) || (!strings.Contains(c, "/") && path.Base(f) == c) {
				out = append(out, f)
				seen[f] = true
				break
			}
		}
	}
	return out
}
