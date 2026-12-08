package extract

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"alog/internal/config"
)

// Checkpoint decisions: the memory graph's checkpoints are summaries of a
// conversation (Claude Desktop, say). The model reads one and proposes the
// decisions the user made in it. They stay suggestions until the user confirms
// them, and each must quote a real sentence of the summary.

// ErrNoModel means suggestions need the local model and it isn't usable.
var ErrNoModel = errors.New("suggesting decisions needs the local model")

// Proposal is one decision read from a checkpoint.
type Proposal struct {
	Choice   string   `json:"choice"`
	Rejected []string `json:"rejected,omitempty"`
	Why      string   `json:"why,omitempty"`
	Evidence string   `json:"evidence"` // the summary's sentence that states it
}

// maxProposals bounds what one checkpoint can propose.
const maxProposals = 4

const checkpointPrompt = `You read one checkpoint of a person's brainstorm with an assistant, and find the decisions the PERSON made in it.

CHECKPOINT TEXT is split into numbered sentences like [3]. For each candidate, give the number of the one sentence that best shows it, and a kind:
- "decision": the person settled something: picked an option, ruled one out, committed to a direction, fixed a number or a scope.
- "idea": an option, proposal or direction still being explored, not settled.
- "question": something still open or to be checked.
- "other": background, facts, context. Also the project's framing, goal or plan ("Building a SaaS from scratch"), the process being followed ("decisions delegated to the assistant"), and sentences about earlier decisions rather than a decision ("This supersedes the old pricing").

Rules:
- Use only what the text says. Never invent a reason or an alternative.
- choice: the decision itself, under 15 words, as a statement ("Charge per seat, not per project").
- why: the reason the text gives, under 25 words. Empty if none is given.
- rejected: options the text explicitly turned down. Empty otherwise.
- Most checkpoints have 0 to 2 decisions. If there are none, return an empty list.`

var checkpointSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"candidates": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind":     map[string]any{"type": "string", "enum": []string{"decision", "idea", "question", "other"}},
					"sentence": map[string]any{"type": "integer"},
					"choice":   map[string]any{"type": "string"},
					"why":      map[string]any{"type": "string"},
					"rejected": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
				"required": []string{"kind", "sentence", "choice", "why"},
			},
		},
	},
	"required": []string{"candidates"},
}

// CheckpointSentences splits a checkpoint's text into the numbered sentences
// the model sees: the summary, then open questions. The title is left out.
func CheckpointSentences(title, summary string, questions []string) []string {
	var out []string
	add := func(text string) {
		text = codeBlock.ReplaceAllString(text, "\n")
		for _, s := range splitSentences(text) {
			if len(strings.Trim(s, " .:-*#|")) >= 3 {
				out = append(out, s)
			}
		}
	}
	// The title only names the checkpoint ("Freelancer plan complete"): it
	// isn't a sentence the user decided, so the model never sees it as one.
	add(summary)
	for _, q := range questions {
		add(q)
	}
	return out
}

// FromCheckpoint asks the model for the decisions in one checkpoint. Only
// candidates labelled as decisions and tied to a real sentence are kept.
func FromCheckpoint(ctx context.Context, o Ollama, title, summary string, questions []string) ([]Proposal, error) {
	sentences := CheckpointSentences(title, summary, questions)
	if len(sentences) == 0 {
		return nil, nil
	}
	var text strings.Builder
	for i, s := range sentences {
		fmt.Fprintf(&text, "[%d] %s\n", i+1, s)
	}
	reply, err := o.Chat(ctx, checkpointPrompt, "## CHECKPOINT TEXT\n"+text.String(), checkpointSchema)
	if err != nil {
		return nil, err
	}
	var out struct {
		Candidates []struct {
			Kind     string   `json:"kind"`
			Sentence int      `json:"sentence"`
			Choice   string   `json:"choice"`
			Why      string   `json:"why"`
			Rejected []string `json:"rejected"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal([]byte(reply), &out); err != nil {
		return nil, fmt.Errorf("model reply isn't the expected JSON: %w", err)
	}
	var kept []Proposal
	seen := map[int]bool{}
	for _, c := range out.Candidates {
		choice := tidy(c.Choice, 160)
		if c.Kind != "decision" || c.Sentence < 1 || c.Sentence > len(sentences) || choice == "" || seen[c.Sentence] {
			continue
		}
		seen[c.Sentence] = true
		p := Proposal{Choice: choice, Why: tidy(c.Why, 300), Evidence: tidy(sentences[c.Sentence-1], 300)}
		// As with turns: keep rejected options only when the sentence weighs two.
		if contrast.MatchString(p.Evidence) {
			for _, r := range c.Rejected {
				if r = tidy(r, 160); r != "" {
					p.Rejected = append(p.Rejected, r)
				}
			}
		}
		kept = append(kept, p)
		if len(kept) == maxProposals {
			break
		}
	}
	return kept, nil
}

// RunCheckpoint proposes decisions with the configured model. Unlike turns,
// there is no heuristic fallback: a summary's sentences are mostly ideas, so
// picking them by pattern would only add noise to confirm away. It returns
// the source label ("model:<name>") with the proposals.
func RunCheckpoint(ctx context.Context, c config.Extract, title, summary string, questions []string) ([]Proposal, string, error) {
	if c.Provider == config.ProviderOff || c.Provider == config.ProviderHeuristic {
		return nil, "", fmt.Errorf("%w, and the extract provider is %q", ErrNoModel, c.Provider)
	}
	o := Ollama{URL: c.URL, Model: c.Model, Think: c.Think}
	if err := o.Available(ctx); err != nil {
		return nil, "", fmt.Errorf("%w: %v", ErrNoModel, err)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(c.TimeoutSeconds)*time.Second)
	defer cancel()
	ps, err := FromCheckpoint(ctx, o, title, summary, questions)
	return ps, "model:" + c.Model, err
}
