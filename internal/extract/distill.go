package extract

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"alog/internal/config"
)

// TurnInput is one turn of a conversation, for Distill.
type TurnInput struct {
	Prompt     string      // what the person wrote
	Reply      string      // what the agent answered
	Reasoning  string      // the agent's reasoning, when its transcript has it
	Earlier    []string    // the person's earlier messages in this conversation, oldest first
	Candidates []Candidate // the current decisions so far, which the person may accept
}

// Candidate is a current decision from earlier in the conversation.
type Candidate struct {
	Statement string // "Topic: choice"
	By        string // "user" or "agent"
}

// Distilled is a turn turned into memory.
type Distilled struct {
	GraphName string
	Title     string
	Summary   string // from the validated records below, plus Context
	// Context is the model's summary with every sentence about a decision
	// (or narrating the conversation) taken out: neutral background only.
	// Capture writes the final summary from it and what it actually saved.
	Context   string
	Decisions []TurnDecision
	Accepted  []Acceptance // earlier proposals the person accepted
	Questions []string
}

// Acceptance is the person accepting an earlier proposal.
type Acceptance struct {
	Proposal int    // index (from 0) into TurnInput.Candidates
	Evidence string // the person's sentence that accepts it
}

// TurnDecision is one decision in a turn.
type TurnDecision struct {
	Topic    string
	Choice   string
	Why      string
	Rejected []string
	By       string // "user" or "agent"
	Evidence string // the sentence it was read from, word for word
}

// Statement is the decision as one line: "Config format: TOML".
func (d TurnDecision) Statement() string {
	if d.Topic == "" {
		return d.Choice
	}
	return d.Topic + ": " + d.Choice
}

// distillTimeout is the least time a distill gets.
const distillTimeout = 10 * time.Minute

const (
	maxTurnDecisions = 10
	maxReplyChars    = 24000
	maxPromptChars   = 6000
	maxReasonChars   = 8000
)

const distillPrompt = `You turn one turn of a conversation between a PERSON and an AI ASSISTANT into memory: a heading, a short summary, and the decisions made in it, each with who made it and why. Later conversations will read only this memory, never the original text.

Return:
- graph_name: 2 to 6 words naming the project or idea the conversation is about, e.g. "Postgres to S3 backup CLI".
- title: 3 to 7 words naming what THIS turn was about, e.g. "Config and error-handling design". Never copy the person's sentence. Never a full sentence.
- summary: 2 or 3 short sentences saying where things stand after this turn. Plain statements of the content ("Config is a strict TOML file; secrets come from the environment."), never narration ("The assistant suggested...").
- decisions: the concrete choices made in this turn. A choice picks one specific option for one specific aspect: a format, a library, a structure, a behaviour, a number, a scope.
  - topic: 1 to 4 words naming the aspect, e.g. "Config format", "Exit codes", "Retry policy".
  - choice: the option itself, specific and under 12 words, naming the actual thing: "TOML", "Next.js, Vercel, Supabase, Stripe, Resend", "0 ok, 1 failed, 2 usage, 3 partial". Never a placeholder like "proposed stack" or "the plan above".
  - evidence: copy, word for word, the one sentence of the text that states exactly this choice. For a person's choice, their sentence. For a choice the assistant narrows or changes, the assistant's sentence, not the person's.
  - why: the reason given for this choice, under 25 words, as a plain reason ("strict parsing catches typos"). For the person's choices, only a reason the person gave. For the assistant's, the reason in its text: look in the evidence sentence and the ones around it ("because...", "so that...", "otherwise..."). Empty if none is given. Never invent a reason, and never describe the conversation ("The assistant questions...").
  - rejected: alternatives the text turns down, each as "option: reason" when the text gives the reason, else just "option". Empty if none.
  - by: "user" when the PERSON'S MESSAGE states or asks for the choice. "agent" when the assistant proposes or recommends it.
  List EVERY choice the PERSON'S MESSAGE states first, even tentative ones ("I'm considering a $15 plan", "reminders can wait"): for those, by is "user" and evidence is the person's own sentence. Then the assistant's choices, including where it pushes back on the person's: a counter-proposal on the same topic is its own decision, by "agent".
  Skip general advice, background facts, and options that are only listed. At most 10 decisions. At most one per topic from each side.
- accepted: EARLIER DECISIONS that the PERSON'S MESSAGE explicitly accepts or keeps, whether the assistant proposed them or the person did ("keep the proposed stack" keeps the stack decision). For each: proposal is its number, and evidence is the person's sentence, word for word, that accepts THAT decision by naming it or its subject ("I'm happy with the free plan" accepts a free-plan decision and nothing else). A general "sounds good" accepts nothing. Never accept a decision the message doesn't mention. Empty if none.
- questions: up to 3 things the turn leaves open. Empty if none.`

// distillSchema is written out, not built from a map, because the model
// fills fields in the schema's order: it copies the sentence first, then
// says why, then names the choice. (A Go map would sort them, putting "why"
// last, and the model then mostly leaves it empty.)
var distillSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "graph_name": {"type": "string"},
    "title": {"type": "string"},
    "summary": {"type": "string"},
    "decisions": {
      "type": "array",
      "items": {
        "type": "object",
        "properties": {
          "topic": {"type": "string"},
          "evidence": {"type": "string"},
          "why": {"type": "string"},
          "choice": {"type": "string"},
          "rejected": {"type": "array", "items": {"type": "string"}},
          "by": {"type": "string", "enum": ["user", "agent"]}
        },
        "required": ["topic", "evidence", "why", "choice", "rejected", "by"]
      }
    },
    "accepted": {
      "type": "array",
      "items": {
        "type": "object",
        "properties": {"proposal": {"type": "integer"}, "evidence": {"type": "string"}},
        "required": ["proposal", "evidence"]
      }
    },
    "questions": {"type": "array", "items": {"type": "string"}}
  },
  "required": ["graph_name", "title", "summary", "decisions", "accepted", "questions"]
}`)

// DistillInput is the text the model reads for a turn.
func DistillInput(in TurnInput) string {
	var b strings.Builder
	if len(in.Earlier) > 0 {
		b.WriteString("## THE PERSON'S EARLIER MESSAGES (context only: take decisions from the PERSON'S MESSAGE below)\n")
		for _, e := range in.Earlier {
			b.WriteString(clip(e, maxPromptChars/2) + "\n---\n")
		}
		b.WriteString("\n")
	}
	if len(in.Candidates) > 0 {
		b.WriteString("## EARLIER DECISIONS (current so far)\n")
		for i, c := range in.Candidates {
			who := "proposed by the assistant"
			if c.By == "user" {
				who = "the person's"
			}
			fmt.Fprintf(&b, "[%d] %s (%s)\n", i+1, c.Statement, who)
		}
		b.WriteString("\n")
	}
	b.WriteString("## PERSON'S MESSAGE\n" + clip(in.Prompt, maxPromptChars) + "\n\n")
	if r := strings.TrimSpace(in.Reasoning); r != "" {
		b.WriteString("## ASSISTANT'S REASONING\n" + clip(r, maxReasonChars) + "\n\n")
	}
	b.WriteString("## ASSISTANT'S REPLY\n" + clip(in.Reply, maxReplyChars) + "\n")
	return b.String()
}

// Distill asks the model to turn a turn into memory. Decisions are checked
// against the text: a decision is the person's when its sentence is in their
// message, else the agent's, whatever the model said.
func Distill(ctx context.Context, o Ollama, in TurnInput) (Distilled, error) {
	reply, err := o.Chat(ctx, distillPrompt, DistillInput(in), distillSchema)
	if err != nil {
		return Distilled{}, err
	}
	var out struct {
		GraphName string `json:"graph_name"`
		Title     string `json:"title"`
		Summary   string `json:"summary"`
		Decisions []struct {
			Topic    string   `json:"topic"`
			Choice   string   `json:"choice"`
			Why      string   `json:"why"`
			Rejected []string `json:"rejected"`
			By       string   `json:"by"`
			Evidence string   `json:"evidence"`
		} `json:"decisions"`
		Accepted  []modelAcceptance `json:"accepted"`
		Questions []string          `json:"questions"`
	}
	if err := json.Unmarshal([]byte(reply), &out); err != nil {
		return Distilled{}, fmt.Errorf("model reply isn't the expected JSON: %w", err)
	}
	d := Distilled{
		GraphName: tidy(out.GraphName, 60),
		Title:     tidy(out.Title, 72),
	}
	v := newVoices(in)
	assistantText := in.Reasoning + "\n" + in.Reply
	prompt, said := norm(in.Prompt), norm(assistantText)
	var cands []string
	for _, c := range in.Candidates {
		cands = append(cands, c.Statement)
	}
	all := norm(in.Prompt + "\n" + strings.Join(in.Earlier, "\n") + "\n" + strings.Join(cands, "\n") + "\n" + assistantText)
	// statesIt reports whether sentence ev states the choice: they share a
	// meaningful word, as before, or, for a paraphrase that shares none, the
	// model says so when asked about that one decision alone.
	statesIt := func(ev string, td TurnDecision) bool {
		if sharesWord(norm(td.Choice), norm(ev)) {
			return true
		}
		refs, err := refersTo(ctx, o, ev, []string{td.Statement()})
		return err == nil && len(refs) == 1 && refs[0] == 0
	}
	topics := map[string]bool{}
	rejected := map[string][]map[string]bool{} // by side
	var taken []string                         // the person's sentences of decisions dropped for the assistant's concepts
	for _, x := range out.Decisions {
		td := TurnDecision{Topic: tidy(x.Topic, 40), Choice: tidy(x.Choice, 120), Evidence: tidy(x.Evidence, 300)}
		// A schema slot copied as a decision ("option: designers") is none.
		if td.Choice == "" || optionPrefix.MatchString(td.Choice) || strings.EqualFold(td.Topic, "option") {
			continue
		}
		// A number the conversation never mentions was made up ("$14,400"
		// for "$144"): drop the decision.
		if !numbersIn(norm(td.Choice), all) {
			continue
		}
		// Who made it follows from where its sentence is, not from the
		// model's label: the person's message, or the assistant's text. The
		// sentence must also state the choice.
		ev := norm(td.Evidence)
		switch {
		case ev != "" && strings.Contains(prompt, ev) && statesIt(td.Evidence, td):
			td.By = "user"
		case ev != "" && strings.Contains(said, ev) && statesIt(td.Evidence, td):
			td.By = "agent"
		default:
			td.Evidence = "" // not a sentence of the text that states it: don't show it as one
			td.By = "agent"
		}
		// The person's decision can't carry a concept only the assistant used
		// ("Branded free plan" when they said "the free plan"). If they took
		// up the assistant's idea, that's an acceptance, checked below.
		if td.By == "user" && len(v.assistantOnly(td.Choice)) > 0 {
			taken = append(taken, td.Evidence)
			continue
		}
		k := td.By + "|" + strings.ToLower(td.Topic)
		if topics[k] {
			continue
		}
		topics[k] = true
		// The reason comes from the speaker's own text: the person's message
		// for theirs, the assistant's text for its own.
		reasonText := assistantText
		if td.By == "user" {
			reasonText = in.Prompt
		}
		td.Why = reasonIn(reasonText, td.Statement(), tidy(x.Why, 300), td.Evidence)
		td.Rejected = v.rejectedFor(x.Rejected, td.By, in.Prompt, assistantText, td.Choice)
		for _, r := range td.Rejected {
			opt, _, _ := strings.Cut(r, ":")
			rejected[td.By] = append(rejected[td.By], stems(opt))
		}
		d.Decisions = append(d.Decisions, td)
		if len(d.Decisions) == maxTurnDecisions {
			break
		}
	}
	// An option a side rejected is never a decision of that side's.
	kept := d.Decisions[:0]
	for _, td := range d.Decisions {
		cs := stems(td.Choice)
		isRejected := false
		for _, r := range rejected[td.By] {
			if sameMeaning(cs, r) {
				isRejected = true
				break
			}
		}
		if !isRejected {
			kept = append(kept, td)
		}
	}
	d.Decisions = kept
	// A dropped decision's sentence may still accept an earlier one: "I'm
	// happy with the free plan" read as "Branded free plan" keeps the plan
	// it actually names, if exactly one.
	for _, ev := range taken {
		out.Accepted = append(out.Accepted, modelAcceptance{Evidence: ev})
	}
	d.Accepted = acceptances(ctx, o, in, v, out.Accepted, prompt, d.Decisions)
	var subjects []string // every decision the turn touches, kept or not
	for _, x := range out.Decisions {
		subjects = append(subjects, x.Topic+" "+x.Choice)
	}
	context := neutralContext(out.Summary, d, in.Candidates, subjects)
	d.Context = strings.Join(context, " ")
	d.Summary = summarize(context, d, in.Candidates)
	for _, q := range out.Questions {
		if q = tidy(q, 200); q != "" && len(d.Questions) < 3 {
			d.Questions = append(d.Questions, q)
		}
	}
	return d, nil
}

// neutralContext keeps the sentences of the model's summary that state no
// decision, status or attribution: a sentence that touches any decision
// subject (this turn's, kept or dropped, or an earlier one) or narrates the
// conversation is left out. At most two are kept.
func neutralContext(model string, d Distilled, cands []Candidate, subjects []string) []string {
	touched := map[string]bool{}
	add := func(text string) {
		for w := range stems(text) {
			touched[w] = true
		}
	}
	for _, x := range subjects {
		add(x)
	}
	for _, c := range cands {
		add(c.Statement)
	}
	for _, x := range d.Decisions {
		add(x.Statement())
	}
	var out []string
	for _, s := range splitSentences(clip(model, 800)) {
		if s = strings.TrimSpace(s); s == "" || narration.MatchString(s) || overlaps(stems(s), touched) {
			continue
		}
		if len(out) < 2 {
			out = append(out, strings.TrimRight(s, ".")+".")
		}
	}
	return out
}

// Who a summary line says made the decision.
const (
	WhoDecided   = "you decided"
	WhoChanged   = "you decided, replacing an earlier choice"
	WhoProposed  = "the assistant proposed"
	WhoConfirmed = "you confirmed"
	WhoAccepted  = "you accepted the assistant's proposal"
)

// SummaryLine states one record for a summary: "Pricing — $15/month (you decided)."
func SummaryLine(statement, who string) string {
	if topic, choice, ok := strings.Cut(statement, ":"); ok {
		statement = strings.TrimSpace(topic) + " — " + strings.TrimSpace(choice)
	}
	return statement + " (" + who + ")."
}

// summarize builds the turn's summary from its validated records, so it
// can't state a decision, a status or who made it that the records don't:
// the neutral context, then each record with who made it. Capture rewrites
// it once it knows which records it saved (a repeat isn't saved again).
func summarize(context []string, d Distilled, cands []Candidate) string {
	out := append([]string{}, context...)
	for _, x := range d.Decisions {
		who := WhoProposed
		if x.By == "user" {
			who = WhoDecided
		}
		out = append(out, SummaryLine(x.Statement(), who))
	}
	for _, a := range d.Accepted {
		who := WhoAccepted
		if cands[a.Proposal].By == "user" {
			who = WhoConfirmed
		}
		out = append(out, SummaryLine(cands[a.Proposal].Statement, who))
	}
	return strings.Join(out, " ")
}

type modelAcceptance struct {
	Proposal int    `json:"proposal"` // 1-based, as the model saw them
	Evidence string `json:"evidence"`
}

// acceptances keeps the acceptances that hold up, and resolves which earlier
// decisions each sentence accepts.
//
// The model only says which of the person's sentences accept something. The
// sentence is then split into its parts ("I am happy with the free plan" /
// "$15 Pro pricing"), and every earlier decision is checked against each
// part on its own, so one sentence can accept several decisions, each
// citing it. A part fits a decision when they share a word and don't pull in
// opposite directions ("retain the portal" doesn't accept "cut the
// portal"). Within a part, one decision wins when the part uses what sets it
// apart. When it uses none of that, the person's own earlier decision wins
// only if the others differ by words only the assistant used (the person
// said "the free plan", not "the branded free plan"). Otherwise that part is
// ambiguous and accepts nothing, which leaves the other parts as they are.
// A sentence whose parts fit nothing may still be a paraphrase: it counts
// when the model, asked what it refers to, names one decision alone (several
// make it a broad approval, which accepts nothing).
func acceptances(ctx context.Context, o Ollama, in TurnInput, v voices, model []modelAcceptance, prompt string, stated []TurnDecision) []Acceptance {
	cs := make([]map[string]bool, len(in.Candidates))
	var statements []string
	for i, c := range in.Candidates {
		cs[i] = stems(c.Statement)
		statements = append(statements, c.Statement)
	}
	before := map[string]bool{} // the person's words before this message
	for _, e := range in.Earlier {
		for w := range stems(e) {
			before[w] = true
		}
	}
	var out []Acceptance
	seen := map[int]bool{}
	done := map[string]bool{}
	accept := func(i int, evidence string) {
		// Not when the person states a different choice on its topic in this
		// message: that choice wins. The same choice in other words
		// ("$15/month, $144/year" for "$15/month or $144/year") confirms it.
		topic, _, _ := strings.Cut(in.Candidates[i].Statement, ":")
		for _, x := range stated {
			if x.By == "user" && strings.EqualFold(strings.TrimSpace(x.Topic), strings.TrimSpace(topic)) && !SameDecision(x.Statement(), in.Candidates[i].Statement) {
				return
			}
		}
		if !seen[i] {
			seen[i] = true
			out = append(out, Acceptance{Proposal: i, Evidence: evidence})
		}
	}
	for _, a := range model {
		ev := norm(a.Evidence)
		if ev == "" || done[ev] || !strings.Contains(prompt, ev) {
			continue
		}
		done[ev] = true
		evidence := tidy(a.Evidence, 300)
		parts := clauses(a.Evidence)
		matched := false
		for _, part := range parts {
			ps := stems(part)
			var fits []int
			for j := range in.Candidates {
				if sharesWord(norm(part), norm(in.Candidates[j].Statement)) && !contradicts(parts, in.Candidates[j].Statement) {
					fits = append(fits, j)
				}
			}
			if len(fits) == 0 {
				continue
			}
			matched = true
			i, ok := resolve(dedupe(fits, cs), cs, ps, in.Candidates, v)
			if !ok || unnamedConcept(in.Candidates[i], ps, v, before) {
				continue // ambiguous: don't guess
			}
			accept(i, evidence)
		}
		if matched {
			continue
		}
		r, err := refersTo(ctx, o, a.Evidence, statements)
		if err != nil || len(r) != 1 || contradicts(parts, in.Candidates[r[0]].Statement) ||
			unnamedConcept(in.Candidates[r[0]], stems(a.Evidence), v, before) {
			continue // refers to none, to several (a broad approval), or the other way
		}
		accept(r[0], evidence)
	}
	return out
}

// dedupe keeps one of two decisions that say nearly the same thing.
func dedupe(fits []int, cs []map[string]bool) []int {
	var uniq []int
	for _, j := range fits {
		dup := false
		for _, k := range uniq {
			if subset(cs[j], cs[k]) || subset(cs[k], cs[j]) {
				dup = true
				break
			}
		}
		if !dup {
			uniq = append(uniq, j)
		}
	}
	return uniq
}

// unnamedConcept reports an assistant's proposal with a concept the
// sentence doesn't use ("branded"), when the person had their own version
// before: they may mean theirs.
func unnamedConcept(c Candidate, es map[string]bool, v voices, before map[string]bool) bool {
	if c.By == "user" {
		return false
	}
	rest := map[string]bool{}
	unnamed := false
	for w := range stems(choiceOf(c.Statement)) {
		if v.assistant[w] && !v.person[w] {
			unnamed = unnamed || !es[w]
		} else {
			rest[w] = true
		}
	}
	return unnamed && overlaps(rest, before)
}

// clauseSplit splits a sentence into the parts that can each accept
// something.
var clauseSplit = regexp.MustCompile(`(?i)[.;!?]+(\s|$)|,\s*|\s+(and|but|plus|also)\s+`)

func clauses(text string) []string {
	var out []string
	for _, c := range clauseSplit.Split(text, -1) {
		if c = strings.TrimSpace(c); c != "" {
			out = append(out, c)
		}
	}
	return out
}

// removal matches a part that takes something out, puts it off or turns it
// down.
var removal = regexp.MustCompile(`(?i)\b(no|not|never|cut|cutting|drop\w*|remov\w*|defer\w*|skip\w*|postpon\w*|later|wait|without|exclud\w*|reject\w*|instead of|rather than|avoid\w*)\b|n't\b`)

// contradicts reports whether a part of the sentence and a part of the
// decision's choice are about the same thing but pull in opposite
// directions: one keeps it, the other removes or defers it.
func contradicts(parts []string, statement string) bool {
	for _, cp := range clauses(choiceOf(statement)) {
		cps := stems(cp)
		for _, p := range parts {
			if overlaps(stems(p), cps) && removal.MatchString(p) != removal.MatchString(cp) {
				return true
			}
		}
	}
	return false
}

// choiceOf is the choice part of "Topic: choice".
func choiceOf(statement string) string {
	if _, c, ok := strings.Cut(statement, ":"); ok {
		return c
	}
	return statement
}

// resolve picks the one decision of fits the sentence (root words es)
// accepts, if it can.
func resolve(fits []int, cs []map[string]bool, es map[string]bool, cands []Candidate, v voices) (int, bool) {
	if len(fits) == 1 {
		return fits[0], true
	}
	if len(fits) == 0 {
		return 0, false
	}
	others := func(i int) []map[string]bool {
		var o []map[string]bool
		for _, j := range fits {
			if j != i {
				o = append(o, cs[j])
			}
		}
		return o
	}
	var named []int
	for _, i := range fits {
		if overlaps(es, distinguishing(cs[i], others(i))) {
			named = append(named, i)
		}
	}
	if len(named) == 1 {
		return named[0], true
	}
	if len(named) > 1 {
		return 0, false
	}
	// The sentence names nothing that sets one apart. It still means the
	// person's own decision when every other differs only by the assistant's
	// concepts, which the person didn't use.
	own := -1
	for _, i := range fits {
		if cands[i].By == "user" {
			if own >= 0 {
				return 0, false
			}
			own = i
		}
	}
	if own < 0 {
		return 0, false
	}
	for _, j := range fits {
		if j == own {
			continue
		}
		for w := range distinguishing(cs[j], []map[string]bool{cs[own]}) {
			if !v.assistant[w] || v.person[w] {
				return 0, false
			}
		}
	}
	return own, true
}

// subset reports whether every root word of a is in b.
func subset(a, b map[string]bool) bool {
	if len(a) == 0 {
		return false
	}
	for w := range a {
		if !b[w] {
			return false
		}
	}
	return true
}

// sharedWith returns the root words a and b have in common.
func sharedWith(a, b map[string]bool) map[string]bool {
	out := map[string]bool{}
	for w := range a {
		if b[w] {
			out[w] = true
		}
	}
	return out
}

const refersPrompt = `A PERSON wrote the SENTENCE below in a conversation. DECISIONS lists numbered decisions made earlier in that conversation.

Return in "refers" the numbers of the decisions the sentence specifically names or clearly points to (by its subject, its content, or a reference like "the proposed stack"). A general approval that names nothing ("sounds good", "all of that works") refers to none. If nothing in the sentence points to a decision, return an empty list.`

var refersSchema = json.RawMessage(`{"type":"object","properties":{"refers":{"type":"array","items":{"type":"integer"}}},"required":["refers"]}`)

// refersTo asks the model which of statements a sentence refers to. It
// returns their indexes (from 0).
func refersTo(ctx context.Context, o Ollama, sentence string, statements []string) ([]int, error) {
	var b strings.Builder
	b.WriteString("## SENTENCE\n" + sentence + "\n\n## DECISIONS\n")
	for i, s := range statements {
		fmt.Fprintf(&b, "[%d] %s\n", i+1, s)
	}
	reply, err := o.Chat(ctx, refersPrompt, b.String(), refersSchema)
	if err != nil {
		return nil, err
	}
	var out struct {
		Refers []int `json:"refers"`
	}
	if err := json.Unmarshal([]byte(reply), &out); err != nil {
		return nil, err
	}
	var idx []int
	seen := map[int]bool{}
	for _, n := range out.Refers {
		if n >= 1 && n <= len(statements) && !seen[n] {
			seen[n] = true
			idx = append(idx, n-1)
		}
	}
	return idx, nil
}

// ErrNoModel means the local model is needed and isn't usable: the extract
// provider is off, or Ollama or the model isn't there.
var ErrNoModel = errors.New("this needs the local model")

// RunDistill distills a turn with the configured model.
func RunDistill(ctx context.Context, c config.Extract, in TurnInput) (Distilled, string, error) {
	if c.Provider == config.ProviderOff {
		return Distilled{}, "", fmt.Errorf("%w, and the extract provider is %q", ErrNoModel, c.Provider)
	}
	// Reasoning stays off: with it, qwen3 can loop and never answer on a long
	// reply with a schema, and without it a turn takes about 20 seconds.
	o := Ollama{URL: c.URL, Model: c.Model}
	if err := o.Available(ctx); err != nil {
		return Distilled{}, "", fmt.Errorf("%w: %v", ErrNoModel, err)
	}
	// It runs in the background, after the turn, so it can wait for the model:
	// other alog runs may be using it, and Ollama answers one at a time.
	timeout := max(time.Duration(c.TimeoutSeconds)*time.Second, distillTimeout)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	d, err := Distill(ctx, o, in)
	return d, "model:" + c.Model, err
}

// norm lowers and collapses text so a copied sentence can be found in it,
// ignoring Markdown emphasis and code marks.
func norm(s string) string {
	s = strings.NewReplacer("*", "", "`", "", "_", "", "“", "\"", "”", "\"", "’", "'").Replace(strings.ToLower(s))
	return strings.Join(strings.Fields(strings.TrimRight(strings.TrimSpace(s), ".")), " ")
}

// sharesWord reports whether a and b share a word that carries meaning: at
// least 4 letters, or any number ("$15"), and not a common word.
func sharesWord(a, b string) bool {
	in := map[string]bool{}
	for _, w := range strings.FieldsFunc(b, notWordRune) {
		in[w] = true
	}
	for _, w := range strings.FieldsFunc(a, notWordRune) {
		if !in[w] || common[w] {
			continue
		}
		if len(w) >= 4 || strings.ContainsAny(w, "0123456789") {
			return true
		}
	}
	return false
}

func notWordRune(r rune) bool {
	return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '$' || r == '%' || r > 127)
}

var common = map[string]bool{
	"with": true, "that": true, "this": true, "from": true, "have": true, "will": true, "should": true, "would": true,
	"about": true, "them": true, "they": true, "then": true, "than": true, "what": true, "when": true, "your": true,
	"happy": true, "fine": true, "good": true, "great": true, "okay": true, "sure": true, "agree": true, "proceed": true,
	"lets": true, "let's": true, "keep": true, "use": true, "go": true, "first": true, "start": true,
}

var number = regexp.MustCompile(`\d[\d,.]*`)

// numbersIn reports whether every number in choice appears in text.
func numbersIn(choice, text string) bool {
	for _, n := range number.FindAllString(choice, -1) {
		if n = strings.TrimRight(n, ",."); !strings.Contains(text, n) {
			return false
		}
	}
	return true
}
