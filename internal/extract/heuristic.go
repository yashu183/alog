package extract

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"alog/internal/event"
)

// HeuristicSource marks decisions found without a model.
const HeuristicSource = "heuristic"

var (
	// cue matches sentences where an agent states a choice.
	cue = regexp.MustCompile(`(?i)\b(i'll use|i will use|i'm using|i used|i chose|i picked|i went with|decided to|opted (for|to)|instead of|rather than|went with|chose|in favou?r of|trade-?off)\b`)
	// reason splits a sentence into the choice and its stated reason.
	reason = regexp.MustCompile(`(?i)\s*[,;—-]?\s*\b(because|since|so that|so it|to avoid|as it|which keeps|which avoids)\b\s*`)
	// sentenceEnd splits text into sentences and list items.
	sentenceEnd = regexp.MustCompile(`([.!?])\s+|\n+`)
	listMark    = regexp.MustCompile(`^\s*([-*•]|\d+[.)])\s+`)
)

// FromHeuristic picks sentences in the agent's text that state a choice. It
// is a fallback for when no model is available: crude, but every decision is a
// real sentence from the transcript, never a guess.
func FromHeuristic(in Input) []event.DecisionPayload {
	var out []event.DecisionPayload
	seen := map[string]bool{}
	for _, s := range agentSentences(in) {
		if len(out) == maxDecisions {
			break
		}
		if len(s) < 25 || len(s) > 300 || strings.HasSuffix(s, "?") || !cue.MatchString(s) {
			continue
		}
		key := normalize(s)
		if seen[key] {
			continue
		}
		seen[key] = true
		d := event.DecisionPayload{What: tidy(s, 160), Evidence: tidy(s, 300), Source: HeuristicSource}
		if loc := reason.FindStringSubmatchIndex(s); loc != nil && loc[0] > 10 {
			d.What = tidy(strings.TrimRight(s[:loc[0]], " ,;—-"), 160)
			d.Why = tidy(strings.TrimRight(s[loc[3]:], "."), 300)
			if d.Why != "" {
				d.Why = s[loc[2]:loc[3]] + " " + d.Why
			}
		}
		out = append(out, d)
	}
	return out
}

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
