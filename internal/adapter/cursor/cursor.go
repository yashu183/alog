// Package cursor translates Cursor agent hook input into alog events.
//
// Cursor runs `alog hook cursor` for each hook in .cursor/hooks.json and passes
// the hook's JSON on stdin. Reference: https://cursor.com/docs/agent/hooks
//
// alog only uses hooks that observe. Permission hooks (preToolUse,
// beforeShellExecution, beforeReadFile, …) block the action on empty output,
// and answering "allow" could skip the user's own approval prompts.
package cursor

import (
	"encoding/json"
	"fmt"

	"alog/internal/adapter/hookio"
	"alog/internal/event"
)

// AgentName is the agent label alog records for Cursor.
const AgentName = "cursor"

// Events are the hooks alog registers.
var Events = []string{
	"sessionStart",
	"beforeSubmitPrompt",
	"postToolUse",
	"postToolUseFailure",
	"afterAgentThought",
	"afterAgentResponse",
	"stop",
	"sessionEnd",
}

type hookInput struct {
	ConversationID string          `json:"conversation_id"`
	HookEventName  string          `json:"hook_event_name"`
	WorkspaceRoots []string        `json:"workspace_roots"`
	TranscriptPath string          `json:"transcript_path"`
	Cwd            string          `json:"cwd"`
	Prompt         string          `json:"prompt"`
	ToolName       string          `json:"tool_name"`
	ToolUseID      string          `json:"tool_use_id"`
	ToolInput      json.RawMessage `json:"tool_input"`
	ToolOutput     json.RawMessage `json:"tool_output"` // a JSON-encoded string
	ErrorMessage   string          `json:"error_message"`
	FailureType    string          `json:"failure_type"`
	Text           string          `json:"text"`
	Status         string          `json:"status"`
	Reason         string          `json:"reason"`
	IsBackground   bool            `json:"is_background_agent"`
}

// Response is what alog must print for a hook, or nil to print nothing.
// beforeSubmitPrompt is answered explicitly so the prompt always goes through.
func Response(hookEvent string) []byte {
	if hookEvent == "beforeSubmitPrompt" {
		return []byte(`{"continue":true}` + "\n")
	}
	return nil
}

// HookEventName reads just the event name, so the response can be printed
// even when the rest of the input is unusable.
func HookEventName(raw []byte) string {
	var in struct {
		HookEventName string `json:"hook_event_name"`
	}
	_ = json.Unmarshal(raw, &in)
	return in.HookEventName
}

// Translate converts one hook payload into alog events (none for hooks alog
// doesn't use). postToolUse gives a call and its result together, so it
// becomes a tool_call followed by a tool_result.
func Translate(raw []byte) ([]event.Event, error) {
	var in hookInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("cursor hook input: %w", err)
	}
	if in.ConversationID == "" {
		return nil, fmt.Errorf("cursor hook input has no conversation_id")
	}
	cwd := in.Cwd
	if cwd == "" && len(in.WorkspaceRoots) > 0 {
		cwd = in.WorkspaceRoots[0]
	}
	mk := func(kind event.Kind, payload any) event.Event {
		b, _ := json.Marshal(payload)
		return event.Event{Agent: AgentName, Session: in.ConversationID, Cwd: cwd, Kind: kind, Payload: b}
	}

	switch in.HookEventName {
	case "sessionStart":
		return []event.Event{mk(event.SessionStart, map[string]any{"background": in.IsBackground})}, nil
	case "beforeSubmitPrompt":
		return []event.Event{mk(event.Prompt, event.PromptPayload{Text: in.Prompt})}, nil
	case "postToolUse":
		return []event.Event{
			mk(event.ToolCall, event.ToolPayload{Name: in.ToolName, ID: in.ToolUseID, Input: hookio.Clip(in.ToolInput)}),
			mk(event.ToolResult, event.ToolPayload{Name: in.ToolName, ID: in.ToolUseID, Output: hookio.Clip(unstring(in.ToolOutput))}),
		}, nil
	case "postToolUseFailure":
		msg := in.ErrorMessage
		if msg == "" {
			msg = in.FailureType
		}
		return []event.Event{
			mk(event.ToolCall, event.ToolPayload{Name: in.ToolName, ID: in.ToolUseID, Input: hookio.Clip(in.ToolInput)}),
			mk(event.ToolResult, event.ToolPayload{Name: in.ToolName, ID: in.ToolUseID, Error: hookio.Truncate(msg, hookio.MaxRaw)}),
		}, nil
	case "afterAgentThought":
		return []event.Event{mk(event.AgentMessage, event.AgentMessagePayload{Text: in.Text, Thinking: true})}, nil
	case "afterAgentResponse":
		return []event.Event{mk(event.AgentMessage, event.AgentMessagePayload{Text: in.Text})}, nil
	case "stop", "sessionEnd":
		// The summary is the last afterAgentResponse text, already recorded.
		return []event.Event{mk(event.TurnEnd, event.TurnEndPayload{Transcript: in.TranscriptPath})}, nil
	}
	return nil, nil
}

// unstring turns tool_output, which Cursor sends as JSON inside a string, back
// into JSON. Anything else is kept as it came.
func unstring(raw json.RawMessage) json.RawMessage {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return raw
	}
	if json.Valid([]byte(s)) {
		return json.RawMessage(s)
	}
	b, _ := json.Marshal(s)
	return b
}
