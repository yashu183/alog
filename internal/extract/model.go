package extract

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"alog/internal/event"
)

const systemPrompt = `You read one turn of a coding agent's work and find the decisions the agent made.

AGENT TEXT is split into numbered sentences like [12]. For each candidate you find, give the number of the one sentence that best shows it, and label it with a kind:
- "choice": the agent chose HOW to do something where another reasonable option existed: an approach, a design, a library, a data format, a scope cut, a trade-off, a default or a workaround. Choices often come with a reason ("because", "so that", "otherwise", "instead of").
- "task": what the user asked for, or a summary of work done ("implemented X", "added tests", "updated the docs", "fixed a bug").
- "suggestion": an option offered to the user but not chosen ("if you want lighter, use X").
- "other": routine actions (reading files, running tests or builds), facts, status, questions.

Rules:
- Use only what the text says. Never invent a reason or an alternative.
- sentence: the number of the sentence that states the choice.
- what: the choice itself, under 15 words.
- why: the reason the text gives, under 25 words. Empty if none is given.
- rejected_option and rejected_because: an alternative the text explicitly turned down. Empty otherwise.
- files: paths from FILES CHANGED that the choice shaped. Empty if unclear.
- List at most 8 candidates, choices first. Most turns have 0 to 3 choices. If there are none, return an empty list.`

// schema is the JSON Schema Ollama constrains the reply to. Kept flat: small
// models fill flat objects more reliably than nested ones.
var schema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"decisions": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind":             map[string]any{"type": "string", "enum": []string{"choice", "task", "suggestion", "other"}},
					"sentence":         map[string]any{"type": "integer"},
					"what":             map[string]any{"type": "string"},
					"why":              map[string]any{"type": "string"},
					"rejected_option":  map[string]any{"type": "string"},
					"rejected_because": map[string]any{"type": "string"},
					"files":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
				"required": []string{"kind", "sentence", "what", "why"},
			},
		},
	},
	"required": []string{"decisions"},
}

// Dropped is a candidate the model returned that wasn't kept, and why.
type Dropped struct {
	What   string `json:"what"`
	Reason string `json:"reason"`
}

// contrast matches sentences that weigh one option against another.
var contrast = regexp.MustCompile(`(?i)\b(instead|rather than|over|than|not|no longer|without|avoid\w*|reject\w*|chose|choose|prefer\w*|vs\.?|versus)\b|n't\b`)

type modelDecision struct {
	Kind            string   `json:"kind"`
	Sentence        int      `json:"sentence"`
	What            string   `json:"what"`
	Why             string   `json:"why"`
	RejectedOption  string   `json:"rejected_option"`
	RejectedBecause string   `json:"rejected_because"`
	Files           []string `json:"files"`
}

// userMessage lays the turn out in labelled sections.
func userMessage(in Input, sentences []string) string {
	var b strings.Builder
	section := func(title, body string) {
		if strings.TrimSpace(body) == "" {
			body = "(none)"
		}
		fmt.Fprintf(&b, "## %s\n%s\n\n", title, strings.TrimSpace(body))
	}
	section("USER PROMPT", in.Prompt)
	section("FILES CHANGED", strings.Join(in.FileStats, "\n"))
	section("TOOL CALLS", strings.Join(in.Steps, "\n"))
	section("DIFF (context only, never quote it)", in.Diff)
	var agent strings.Builder
	for i, s := range sentences {
		fmt.Fprintf(&agent, "[%d] %s\n", i+1, s)
	}
	section("AGENT TEXT", agent.String())
	return b.String()
}

// FromModel asks the model for decisions. Only those it labels as choices
// and ties to a real sentence of the agent's text are kept; that sentence is
// stored as the evidence.
func FromModel(ctx context.Context, o Ollama, in Input) (kept []event.DecisionPayload, dropped []Dropped, err error) {
	sentences := agentSentences(in)
	if len(sentences) == 0 {
		return nil, nil, nil
	}
	reply, err := o.Chat(ctx, systemPrompt, userMessage(in, sentences), schema)
	if err != nil {
		return nil, nil, err
	}
	var out struct {
		Decisions []modelDecision `json:"decisions"`
	}
	if err := json.Unmarshal([]byte(reply), &out); err != nil {
		return nil, nil, fmt.Errorf("model reply isn't the expected JSON: %w", err)
	}
	seen := map[int]bool{}
	for _, m := range out.Decisions {
		what := tidy(m.What, 160)
		switch {
		case m.Kind != "choice":
			dropped = append(dropped, Dropped{What: what, Reason: "labelled " + m.Kind})
			continue
		case m.Sentence < 1 || m.Sentence > len(sentences):
			dropped = append(dropped, Dropped{What: what, Reason: fmt.Sprintf("no sentence [%d]", m.Sentence)})
			continue
		case what == "" || seen[m.Sentence] || len(kept) == maxDecisions:
			continue
		}
		seen[m.Sentence] = true
		d := event.DecisionPayload{
			What:     what,
			Why:      tidy(m.Why, 300),
			Files:    matchFiles(m.Files, in.Files),
			Evidence: tidy(sentences[m.Sentence-1], 300),
			Source:   "model:" + o.Model,
		}
		// Models fill "rejected" with obvious opposites nobody considered; keep
		// it only when the quoted sentence really weighs two options.
		if opt := tidy(m.RejectedOption, 160); opt != "" && contrast.MatchString(d.Evidence) {
			d.Alternatives = []event.Alternative{{Option: opt, RejectedBecause: tidy(m.RejectedBecause, 200)}}
		}
		kept = append(kept, d)
	}
	return kept, dropped, nil
}
