package extract

import (
	"regexp"
	"strings"
)

// The checks in this file decide what a distilled turn may claim. They look
// at who said which words, not at exact sentences: a paraphrase in the
// model's own words passes, but a word only the assistant used can't end up
// in the person's decision or reasoning.

// stems splits text into the roots of its meaningful words: lower case,
// common endings dropped ("freelancers" and "freelance" share "freelanc"),
// stopwords and short words left out. Numbers are kept as they are.
func stems(text string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(text), notWordRune) {
		w = strings.Trim(w, "'")
		if common[w] || stop[w] {
			continue
		}
		if strings.ContainsAny(w, "0123456789") {
			out[strings.TrimRight(w, ",.")] = true
			continue
		}
		if len(w) < 4 {
			continue
		}
		out[stem(w)] = true
	}
	return out
}

func stem(w string) string {
	for _, suf := range []string{"ations", "ation", "ings", "ing", "ers", "er", "ies", "es", "ed", "ly", "s", "e"} {
		if strings.HasSuffix(w, suf) && len(w)-len(suf) >= 4 {
			return w[:len(w)-len(suf)]
		}
	}
	return w
}

// overlaps reports whether a and b share a meaningful root word.
func overlaps(a, b map[string]bool) bool {
	for w := range a {
		if b[w] {
			return true
		}
	}
	return false
}

// voices holds the words each side of the conversation has used: the
// person's (this message, their earlier messages, their earlier decisions)
// and the assistant's (its reply, its reasoning, its earlier proposals).
type voices struct{ person, assistant map[string]bool }

func newVoices(in TurnInput) voices {
	v := voices{person: map[string]bool{}, assistant: map[string]bool{}}
	add := func(m map[string]bool, text string) {
		for w := range stems(text) {
			m[w] = true
		}
	}
	add(v.person, in.Prompt)
	for _, e := range in.Earlier {
		add(v.person, e)
	}
	add(v.assistant, in.Reply)
	add(v.assistant, in.Reasoning)
	for _, c := range in.Candidates {
		if c.By == "user" {
			add(v.person, c.Statement)
		} else {
			add(v.assistant, c.Statement)
		}
	}
	return v
}

// assistantOnly returns the meaningful words of text that the assistant
// used and the person never did: concepts the person can't be said to hold.
// Words neither side used (the model's own paraphrase) don't count.
func (v voices) assistantOnly(text string) []string {
	var out []string
	for w := range stems(text) {
		if v.assistant[w] && !v.person[w] {
			out = append(out, w)
		}
	}
	return out
}

// narration matches text that describes the conversation instead of giving
// a reason, wherever it is in the text: a participant doing something in the
// conversation ("User explicitly accepts…", "since the assistant suggested
// it"), "explicitly", or "as stated". A reason that is about users of a
// product ("free users create support work") is not narration.
var narration = regexp.MustCompile(`(?i)\b(user|person|assistant|agent|claude|ai)('s)?\s+(\w+ly\s+)?(accept|agree|confirm|chos|choos|decid|state|said|says|want|ask|mention|list|prefer|propos|suggest|recommend|defer|keep|kept|request|indicat|express|approv|select|pick|question|push|challeng|lean|repl|answer|origin|own|initial)\w*|\bexplicit(ly)?\b|\b(as|was|were) (stated|said|mentioned|discussed|proposed|suggested|requested|agreed)\b`)

// forward and backward match explicit causal wording: forward puts the
// reason after it ("…because it is cheaper"), backward before it ("it is
// cheaper, which is why…").
var (
	forward  = regexp.MustCompile(`(?i)\b(because( of)?|since|so that|due to|given that|in order to|to avoid|otherwise|which means|as a result of)\b`)
	backward = regexp.MustCompile(`(?i)(,\s*)?\b(that'?s why|which is why|therefore|hence|thus)\b`)
)

// causalPart is the reason a sentence states explicitly, in its own words,
// or "" when it states none.
func causalPart(sentence string) string {
	var part string
	if m := forward.FindStringIndex(sentence); m != nil {
		part = sentence[m[1]:]
	} else if m := backward.FindStringIndex(sentence); m != nil {
		part = sentence[:m[0]]
	}
	part = strings.Trim(strings.TrimSpace(part), " ,;:.!?*_`\"'—-")
	if len(strings.Fields(part)) < 2 {
		return ""
	}
	return tidy(part, 300)
}

// reasonIn finds the reason for a decision about subject in text, the
// speaker's own text only, so the person's reasons and the assistant's stay
// apart. A reason needs explicit causal wording in a sentence that mentions
// the decision: never a neighbouring sentence, shared vocabulary or a
// plausible guess. The model's why says which reason it read: it must match
// most of that sentence's reason. The reason kept is the source's own words.
// With no match, the decision's own sentence (evidence) is used when it
// gives a reason explicitly. Otherwise there is none.
func reasonIn(text, subject, why, evidence string) string {
	why = strings.TrimSpace(why)
	if why != "" && !narration.MatchString(why) {
		ws := stems(why)
		for _, s := range splitSentences(text) {
			if !sharesWord(norm(subject), norm(s)) {
				continue
			}
			part := causalPart(s)
			if part == "" {
				continue
			}
			if shared := len(sharedWith(ws, stems(part))); len(ws) > 0 && 2*shared >= len(ws) {
				return part
			}
		}
	}
	if evidence != "" && strings.Contains(norm(text), norm(evidence)) {
		return causalPart(evidence)
	}
	return ""
}

// rejection matches a sentence that turns something down.
var rejection = regexp.MustCompile(`(?i)\b(instead|rather than|over|not|no longer|without|avoid\w*|reject\w*|cut|drop\w*|defer\w*|skip\w*|postpon\w*|later|wait|vs\.?|versus)\b|n't\b`)

var optionPrefix = regexp.MustCompile(`(?i)^\s*option\s*:\s*`)

// rejectedFor checks the rejected options of a decision made by by. Each one
// must name something the speaker's own text turns down (a sentence of
// theirs that mentions it and rejects something). A literal "option:" from
// the schema is dropped. An option's reason must be stated explicitly in
// the speaker's text (reasonIn).
func (v voices) rejectedFor(list []string, by, prompt, assistantText, choice string) []string {
	text := assistantText
	if by == "user" {
		text = prompt
	}
	sentences := splitSentences(text)
	var out []string
	for _, r := range list {
		r = optionPrefix.ReplaceAllString(tidy(r, 160), "")
		opt, reason, _ := strings.Cut(r, ":")
		opt, reason = strings.TrimSpace(opt), strings.TrimSpace(reason)
		// What sets it apart from the choice: "designers" against "Design
		// and branding freelancers" is part of the choice, not an alternative.
		os := distinguishing(stems(opt), []map[string]bool{stems(choice)})
		if len(os) == 0 {
			continue
		}
		turnedDown := false
		for _, s := range sentences {
			if rejection.MatchString(s) && overlaps(os, stems(s)) {
				turnedDown = true
				break
			}
		}
		if !turnedDown {
			continue
		}
		if reason = reasonIn(text, opt, reason, ""); reason != "" {
			opt += ": " + reason
		}
		out = append(out, opt)
	}
	return out
}

// sameMeaning reports whether two sets of root words are the same.
func sameMeaning(a, b map[string]bool) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	for w := range a {
		if !b[w] {
			return false
		}
	}
	return true
}

// distinguishing returns the root words of c that none of others has: what
// tells c apart from the other decisions on its topic.
func distinguishing(c map[string]bool, others []map[string]bool) map[string]bool {
	out := map[string]bool{}
	for w := range c {
		unique := true
		for _, o := range others {
			if o[w] {
				unique = false
				break
			}
		}
		if unique {
			out[w] = true
		}
	}
	return out
}

// stop holds words too general to tie a sentence to a decision.
var stop = map[string]bool{
	"the": true, "and": true, "for": true, "but": true, "are": true, "was": true, "our": true, "out": true,
	"into": true, "just": true, "only": true, "also": true, "more": true, "most": true, "much": true, "some": true,
	"each": true, "every": true, "other": true, "over": true, "under": true, "very": true, "well": true, "like": true,
	"make": true, "made": true, "need": true, "want": true, "work": true, "does": true, "done": true, "were": true,
	"been": true, "being": true, "here": true, "there": true, "these": true, "those": true, "which": true, "while": true,
	"where": true, "because": true, "since": true, "until": true, "after": true, "before": true, "still": true,
	"choice": true, "choose": true, "decision": true, "decide": true, "option": true, "proposal": true, "proposed": true,
	"approach": true, "direction": true, "thing": true, "things": true, "really": true, "maybe": true,
}

// filler holds words that don't change what a decision says.
var filler = map[string]bool{
	"and": true, "or": true, "with": true, "for": true, "up": true, "to": true, "the": true, "a": true, "an": true,
	"of": true, "in": true, "on": true, "per": true, "at": true, "by": true, "plus": true, "both": true, "either": true,
}

// decisionWords splits "Topic: choice" into the words of its topic and of
// its choice: lower case, filler dropped, longer words reduced to their root,
// numbers kept without a "$" ("$15/month" gives "15" and "month").
func decisionWords(statement string) (topic, choice map[string]bool) {
	words := func(text string) map[string]bool {
		out := map[string]bool{}
		for _, w := range strings.FieldsFunc(strings.ToLower(text), notWordRune) {
			w = strings.TrimRight(strings.TrimLeft(w, "$'"), ",.'")
			switch {
			case w == "" || filler[w]:
			case strings.ContainsAny(w, "0123456789"):
				out[w] = true
			case len(w) < 2:
			case len(w) >= 4:
				out[stem(w)] = true
			default:
				out[w] = true
			}
		}
		return out
	}
	t, c, ok := strings.Cut(statement, ":")
	if !ok {
		return map[string]bool{}, words(statement)
	}
	return words(t), words(c)
}

// SameDecision reports whether two decisions ("Topic: choice") say the same
// thing in different words: "Pricing: $15/month, $144/year" and "Pricing:
// $15/month or $144/year", or "Free plan limit: 2 clients" and "Free plan:
// Free plan for up to 2 clients". Their numbers must match exactly, and every
// word one has and the other lacks must be a topic word, never a choice
// word. So "$15/month" and "$19/month" differ, and so do "Proposals with
// e-signing, invoices" and "Proposals, invoices".
func SameDecision(a, b string) bool {
	ta, ca := decisionWords(a)
	tb, cb := decisionWords(b)
	if len(ca) == 0 || len(cb) == 0 {
		return false
	}
	all := func(m ...map[string]bool) map[string]bool {
		out := map[string]bool{}
		for _, x := range m {
			for w := range x {
				out[w] = true
			}
		}
		return out
	}
	wa, wb := all(ta, ca), all(tb, cb)
	topics, choices := all(ta, tb), all(ca, cb)
	isNum := func(w string) bool { return strings.ContainsAny(w, "0123456789") }
	for _, pair := range [][2]map[string]bool{{wa, wb}, {wb, wa}} {
		for w := range pair[0] {
			if pair[1][w] {
				continue
			}
			// A word only one side has: fine if it only names the topic.
			if isNum(w) || choices[w] || !topics[w] {
				return false
			}
		}
	}
	return true
}
