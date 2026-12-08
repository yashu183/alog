// Package claudecode translates Claude Code hook input into alog events.
//
// Claude Code runs `alog hook claude-code` for each hook and passes the hook's
// JSON on stdin. Reference: https://code.claude.com/docs/en/hooks
package claudecode

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"alog/internal/adapter/hookio"
	"alog/internal/event"
)

// AgentName is the agent label alog records for Claude Code.
const AgentName = "claude-code"

// Events are the hooks alog registers, in the order they fire.
var Events = []string{
	"SessionStart",
	"UserPromptSubmit",
	"PreToolUse",
	"PostToolUse",
	"PostToolUseFailure",
	"Stop",
	"SessionEnd",
}

// ToolEvents take a matcher; "*" matches every tool.
var ToolEvents = map[string]bool{"PreToolUse": true, "PostToolUse": true, "PostToolUseFailure": true}

type hookInput struct {
	SessionID            string          `json:"session_id"`
	TranscriptPath       string          `json:"transcript_path"`
	Cwd                  string          `json:"cwd"`
	HookEventName        string          `json:"hook_event_name"`
	Prompt               string          `json:"prompt"`
	Source               string          `json:"source"`
	Reason               string          `json:"reason"`
	ToolName             string          `json:"tool_name"`
	ToolUseID            string          `json:"tool_use_id"`
	ToolInput            json.RawMessage `json:"tool_input"`
	ToolResponse         json.RawMessage `json:"tool_response"`
	Error                string          `json:"error"`
	LastAssistantMessage string          `json:"last_assistant_message"`
}

// Translate converts one hook payload into an alog event. It returns nil for
// hooks alog doesn't use.
func Translate(raw []byte) (*event.Event, error) {
	var in hookInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("claude-code hook input: %w", err)
	}
	if in.SessionID == "" {
		return nil, fmt.Errorf("claude-code hook input has no session_id")
	}
	ev := &event.Event{Agent: AgentName, Session: in.SessionID, Cwd: in.Cwd}

	var payload any
	switch in.HookEventName {
	case "SessionStart":
		ev.Kind = event.SessionStart
		payload = map[string]string{"source": in.Source}
	case "UserPromptSubmit":
		ev.Kind = event.Prompt
		payload = event.PromptPayload{Text: in.Prompt}
	case "PreToolUse":
		ev.Kind = event.ToolCall
		payload = event.ToolPayload{Name: in.ToolName, ID: in.ToolUseID, Input: hookio.Clip(in.ToolInput)}
	case "PostToolUse":
		ev.Kind = event.ToolResult
		payload = event.ToolPayload{Name: in.ToolName, ID: in.ToolUseID, Output: hookio.Clip(in.ToolResponse)}
	case "PostToolUseFailure":
		ev.Kind = event.ToolResult
		payload = event.ToolPayload{Name: in.ToolName, ID: in.ToolUseID, Error: hookio.Truncate(in.Error, hookio.MaxRaw)}
	case "Stop":
		ev.Kind = event.TurnEnd
		summary := in.LastAssistantMessage
		if summary == "" && in.TranscriptPath != "" {
			summary = LastAssistantText(in.TranscriptPath)
		}
		payload = event.TurnEndPayload{Summary: summary, Transcript: in.TranscriptPath}
	case "SessionEnd":
		// Closes a turn that never got a Stop (for example, the user interrupted
		// and then quit). Ignored by the engine when no turn is open.
		ev.Kind = event.TurnEnd
		payload = event.TurnEndPayload{Transcript: in.TranscriptPath}
	default:
		return nil, nil
	}

	b, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	ev.Payload = b
	return ev, nil
}

// LastAssistantText returns the text of the last assistant message in a Claude
// Code transcript (JSONL). It is a fallback for when the Stop hook doesn't carry
// last_assistant_message; the transcript format isn't a stable API, so any
// problem just yields "".
func LastAssistantText(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	type block struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	type line struct {
		Type    string `json:"type"`
		Message struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}

	last := ""
	r := bufio.NewReader(f)
	for {
		raw, err := r.ReadBytes('\n')
		if len(raw) > 0 {
			var l line
			if json.Unmarshal(raw, &l) == nil && l.Type == "assistant" && l.Message.Role == "assistant" {
				var blocks []block
				if json.Unmarshal(l.Message.Content, &blocks) == nil {
					var texts []string
					for _, b := range blocks {
						if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
							texts = append(texts, b.Text)
						}
					}
					if len(texts) > 0 {
						last = strings.Join(texts, "\n")
					}
				}
			}
		}
		if err != nil {
			break
		}
	}
	return last
}

// TurnText returns what the agent wrote (text and any readable thinking) in a
// Claude Code transcript between start and end, oldest first. Subagent
// (sidechain) messages are skipped. This is where an agent explains its
// choices, so decision extraction reads it. Any problem yields "".
func TurnText(path string, start, end time.Time) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	type block struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Thinking string `json:"thinking"`
	}
	type line struct {
		Type        string    `json:"type"`
		IsSidechain bool      `json:"isSidechain"`
		Timestamp   time.Time `json:"timestamp"`
		Message     struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}

	// Hooks and the transcript share a clock, but allow for write ordering.
	from, to := start.Add(-time.Second), end.Add(2*time.Second)
	var parts []string
	r := bufio.NewReader(f)
	for {
		raw, err := r.ReadBytes('\n')
		if len(raw) > 0 && bytes.Contains(raw, []byte(`"assistant"`)) {
			var l line
			if json.Unmarshal(raw, &l) == nil && l.Type == "assistant" && !l.IsSidechain &&
				!l.Timestamp.Before(from) && !l.Timestamp.After(to) {
				var blocks []block
				if json.Unmarshal(l.Message.Content, &blocks) == nil {
					for _, b := range blocks {
						switch {
						case b.Type == "text" && strings.TrimSpace(b.Text) != "":
							parts = append(parts, strings.TrimSpace(b.Text))
						case b.Type == "thinking" && strings.TrimSpace(b.Thinking) != "":
							parts = append(parts, strings.TrimSpace(b.Thinking))
						}
					}
				}
			}
		}
		if err != nil {
			break
		}
	}
	return strings.Join(parts, "\n\n")
}

// Turn is one exchange in a Claude Code transcript: what the user sent, and
// everything the agent wrote until the next prompt.
type Turn struct {
	Prompt    string
	Reply     string   // the agent's text, oldest first
	Reasoning string   // its readable thinking, when the transcript has any
	Tools     []string // names of the tools it called, in order
	Start     time.Time
}

// Turns reads the main conversation (no subagents) of a Claude Code
// transcript as turns. Tool results and meta messages aren't prompts. Any
// problem reading yields what was read so far.
func Turns(path string) []Turn {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	type block struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Thinking string `json:"thinking"`
		Name     string `json:"name"`
	}
	type line struct {
		Type        string    `json:"type"`
		IsSidechain bool      `json:"isSidechain"`
		IsMeta      bool      `json:"isMeta"`
		Timestamp   time.Time `json:"timestamp"`
		Message     struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	var turns []Turn
	var reply, reasoning []string
	flush := func() {
		if len(turns) > 0 {
			turns[len(turns)-1].Reply = strings.Join(reply, "\n\n")
			turns[len(turns)-1].Reasoning = strings.Join(reasoning, "\n\n")
		}
		reply, reasoning = nil, nil
	}
	r := bufio.NewReader(f)
	for {
		raw, err := r.ReadBytes('\n')
		var l line
		if len(raw) > 0 && json.Unmarshal(raw, &l) == nil && !l.IsSidechain && !l.IsMeta {
			var text string
			var blocks []block
			if json.Unmarshal(l.Message.Content, &text) != nil {
				_ = json.Unmarshal(l.Message.Content, &blocks)
			}
			switch l.Type {
			case "user":
				var parts []string
				if text != "" {
					parts = append(parts, text)
				}
				isPrompt := text != ""
				for _, b := range blocks {
					if b.Type == "text" {
						parts = append(parts, b.Text)
						isPrompt = true
					} else if b.Type == "tool_result" {
						isPrompt = false
						break
					}
				}
				if isPrompt {
					flush()
					turns = append(turns, Turn{Prompt: strings.Join(parts, "\n"), Start: l.Timestamp})
				}
			case "assistant":
				for _, b := range blocks {
					switch {
					case b.Type == "text" && strings.TrimSpace(b.Text) != "":
						reply = append(reply, strings.TrimSpace(b.Text))
					case b.Type == "thinking" && strings.TrimSpace(b.Thinking) != "":
						reasoning = append(reasoning, strings.TrimSpace(b.Thinking))
					case b.Type == "tool_use" && b.Name != "" && len(turns) > 0:
						turns[len(turns)-1].Tools = append(turns[len(turns)-1].Tools, b.Name)
					}
				}
			}
		}
		if err != nil {
			break
		}
	}
	flush()
	return turns
}
