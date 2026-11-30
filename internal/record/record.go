// Package record defines the JSON note attached to each shadow-repo commit.
package record

import (
	"encoding/json"
	"time"

	"alog/internal/effects"
	"alog/internal/event"
)

// Parse decodes a raw JSON note. A missing or unreadable note gives a zero Note.
func Parse(raw string) Note {
	var n Note
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &n)
	}
	return n
}

// Kind says what produced a snapshot commit.
type Kind string

const (
	Baseline Kind = "baseline" // state of the project when alog was initialised
	Turn     Kind = "turn"     // changes made during one agent turn
	Gap      Kind = "gap"      // changes made between agent turns (human or untracked tool)
	Rewind   Kind = "rewind"   // files put back as they were at an earlier snapshot
	Step     Kind = "step"     // one tool call's changes (snapshot = "step"), on a side ref
)

// GitRef is where the project's own git repo stood: its branch and HEAD commit.
// Head is empty before the project's first commit.
type GitRef struct {
	Branch string `json:"branch,omitempty"`
	Head   string `json:"head,omitempty"`
}

// Note is the full record stored as a git note (refs/notes/alog) on a snapshot commit.
type Note struct {
	Kind      Kind                    `json:"kind"`
	Agent     string                  `json:"agent,omitempty"`
	Session   string                  `json:"session,omitempty"`
	Turn      int                     `json:"turn,omitempty"`
	Prompt    string                  `json:"prompt,omitempty"`
	StartedAt time.Time               `json:"started_at,omitzero"`
	EndedAt   time.Time               `json:"ended_at,omitzero"`
	Tools     map[string]int          `json:"tools,omitempty"`
	Decisions []event.DecisionPayload `json:"decisions,omitempty"`
	Summary   string                  `json:"summary,omitempty"`
	GitBefore *GitRef                 `json:"git_before,omitempty"` // project git at turn start
	GitAfter  *GitRef                 `json:"git_after,omitempty"`  // project git when snapshotted
	// Extracted names what last ran decision extraction on this turn
	// ("model:qwen3:8b", "heuristic"), so it isn't repeated needlessly.
	Extracted string `json:"extracted,omitempty"`
	// Effects are tool calls that reached outside the project (push, deploy…):
	// restoring files can't undo them.
	Effects []effects.Effect `json:"effects,omitempty"`
	// StepSnapshots maps step numbers to their snapshots (snapshot = "step").
	StepSnapshots map[int]string `json:"step_snapshots,omitempty"`
	// Step and Tool describe a step snapshot.
	Step int    `json:"step,omitempty"`
	Tool string `json:"tool,omitempty"`
	// Target is the snapshot a rewind restored.
	Target string `json:"target,omitempty"`
	// ForkOf names where a forked project came from: "<project dir>@<snapshot>".
	ForkOf string `json:"fork_of,omitempty"`
}
