// Package record defines the JSON note attached to each shadow-repo commit.
package record

import (
	"time"

	"alog/internal/event"
)

// Kind says what produced a snapshot commit.
type Kind string

const (
	Baseline Kind = "baseline" // state of the project when alog was initialised
	Turn     Kind = "turn"     // changes made during one agent turn
	Gap      Kind = "gap"      // changes made between agent turns (human or untracked tool)
)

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
}
