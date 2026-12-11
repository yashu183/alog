package extract

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	// sentenceEnd splits text into sentences and list items.
	sentenceEnd = regexp.MustCompile(`([.!?])\s+|\n+`)
	listMark    = regexp.MustCompile(`^\s*([-*•]|\d+[.)])\s+`)
)

// codeBlock matches fenced code: commit messages, code samples and command
// output the agent printed are results, not its reasoning.
var codeBlock = regexp.MustCompile("(?s)```.*?(```|$)")

// agentSentences splits the agent's text (or, without it, the summary) into
// sentences, leaving out code blocks and empty pieces.
func agentSentences(in Input) []string {
	text := in.AgentText
	if text == "" {
		text = in.Summary
	}
	text = codeBlock.ReplaceAllString(text, "\n")
	var out []string
	for _, s := range splitSentences(text) {
		if len(strings.Trim(s, " .:-*#|")) >= 3 {
			out = append(out, s)
		}
	}
	return out
}

// midSentence are abbreviations that a sentence doesn't end on.
var midSentence = map[string]bool{"incl": true, "e.g": true, "eg": true, "i.e": true, "ie": true,
	"vs": true, "cf": true, "approx": true, "esp": true, "w.r.t": true}

// abbreviationEnds reports whether the period at the end of before belongs to
// an abbreviation rather than ending a sentence. "etc." can end one, so it
// only counts when the text goes on in lowercase or with a number.
func abbreviationEnds(before, after string) bool {
	i := len(before)
	for i > 0 && (unicode.IsLetter(rune(before[i-1])) || before[i-1] == '.') {
		i--
	}
	word := strings.ToLower(strings.Trim(before[i:], "."))
	if midSentence[word] {
		return true
	}
	if word == "etc" {
		r, _ := utf8.DecodeRuneInString(after)
		return unicode.IsLower(r) || unicode.IsDigit(r)
	}
	return false
}

func splitSentences(text string) []string {
	var out []string
	last := 0
	for _, m := range sentenceEnd.FindAllStringSubmatchIndex(text, -1) {
		if m[2] >= 0 && text[m[2]] == '.' && abbreviationEnds(text[:m[2]], text[m[1]:]) {
			continue // "incl. 3 seats" is one sentence
		}
		end := m[1]
		if m[2] >= 0 {
			end = m[3] // keep the punctuation
		}
		out = append(out, text[last:end])
		last = m[1]
	}
	out = append(out, text[last:])
	for i, s := range out {
		out[i] = strings.TrimSpace(listMark.ReplaceAllString(s, ""))
	}
	return out
}
