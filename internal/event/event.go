// Package event defines the agent-agnostic event format every adapter emits.
package event

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// SchemaVersion is the current event format version.
const SchemaVersion = 1

// Kind is the type of an event.
type Kind string

const (
	SessionStart Kind = "session_start"
	Prompt       Kind = "prompt"
	TurnStart    Kind = "turn_start"
	ToolCall     Kind = "tool_call"
	ToolResult   Kind = "tool_result"
	Decision     Kind = "decision"
	TurnEnd      Kind = "turn_end"
	// AgentMessage is text the agent wrote during a turn: its reply, or its
	// reasoning when Thinking is set. Extraction reads it when the agent has no
	// transcript alog can read.
	AgentMessage Kind = "agent_message"
)

var validKinds = map[Kind]bool{
	SessionStart: true, Prompt: true, TurnStart: true,
	ToolCall: true, ToolResult: true, Decision: true, TurnEnd: true, AgentMessage: true,
}

// Event is one thing that happened in an agent session.
type Event struct {
	V       int             `json:"v"`
	ID      string          `json:"id"`
	TS      time.Time       `json:"ts"`
	Agent   string          `json:"agent"`
	Session string          `json:"session"`
	Turn    int             `json:"turn,omitempty"`
	Step    int             `json:"step,omitempty"`
	Kind    Kind            `json:"kind"`
	Cwd     string          `json:"cwd,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// PromptPayload is the payload of prompt and turn_start events.
type PromptPayload struct {
	Text string `json:"text"`
}

// ToolPayload is the payload of tool_call and tool_result events.
type ToolPayload struct {
	Name   string          `json:"name"`
	ID     string          `json:"id,omitempty"` // agent's id for this call, pairs call with result
	Input  json.RawMessage `json:"input,omitempty"`
	Output json.RawMessage `json:"output,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// TurnEndPayload is the payload of turn_end events.
type TurnEndPayload struct {
	Summary    string `json:"summary,omitempty"`    // empty keeps the last agent_message reply
	Transcript string `json:"transcript,omitempty"` // agent's own transcript file, read by decision extraction
	// SkipIfUnchanged drops the turn instead of recording it when no file
	// changed and nothing was decided. Used where turns are guessed (alog run).
	SkipIfUnchanged bool `json:"skip_if_unchanged,omitempty"`
}

// AgentMessagePayload is the payload of agent_message events.
type AgentMessagePayload struct {
	Text     string `json:"text"`
	Thinking bool   `json:"thinking,omitempty"` // reasoning rather than the reply
}

// Alternative is an option the agent considered and did not take.
type Alternative struct {
	Option          string `json:"option"`
	RejectedBecause string `json:"rejected_because,omitempty"`
}

// DecisionPayload is the payload of decision events.
type DecisionPayload struct {
	What         string        `json:"what"`
	Why          string        `json:"why,omitempty"`
	Alternatives []Alternative `json:"alternatives,omitempty"`
	Confidence   string        `json:"confidence,omitempty"`
	Reversible   *bool         `json:"reversible,omitempty"`
	Files        []string      `json:"files,omitempty"`
	Revisit      string        `json:"revisit,omitempty"`
	// Source is empty when the agent logged the decision itself, otherwise who
	// inferred it: "model:<name>" or "heuristic".
	Source string `json:"source,omitempty"`
	// Evidence is the sentence from the transcript or prompt an inferred
	// decision was taken from, so a reader can check it.
	Evidence string `json:"evidence,omitempty"`
}

// Inferred reports whether the decision was extracted rather than logged by the agent.
func (d DecisionPayload) Inferred() bool { return d.Source != "" }

// Normalize validates required fields and fills in defaults.
func (e *Event) Normalize(now time.Time) error {
	if e.V == 0 {
		e.V = SchemaVersion
	}
	if e.V != SchemaVersion {
		return fmt.Errorf("unsupported event version %d", e.V)
	}
	if e.Agent == "" {
		return errors.New("event is missing \"agent\"")
	}
	if e.Session == "" {
		return errors.New("event is missing \"session\"")
	}
	if !validKinds[e.Kind] {
		return fmt.Errorf("unknown event kind %q", e.Kind)
	}
	if e.ID == "" {
		e.ID = NewID()
	}
	if e.TS.IsZero() {
		e.TS = now.UTC()
	}
	return nil
}

// NewID returns a random event id.
func NewID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "ev_" + hex.EncodeToString(b)
}
