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

// maxRaw caps how much of a tool's input or output is kept per event. Tool
// output can be whole files; the snapshot already holds the real content.
const maxRaw = 4096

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
		payload = event.ToolPayload{Name: in.ToolName, ID: in.ToolUseID, Input: clip(in.ToolInput)}
	case "PostToolUse":
		ev.Kind = event.ToolResult
		payload = event.ToolPayload{Name: in.ToolName, ID: in.ToolUseID, Output: clip(in.ToolResponse)}
	case "PostToolUseFailure":
		ev.Kind = event.ToolResult
		payload = event.ToolPayload{Name: in.ToolName, ID: in.ToolUseID, Error: truncate(in.Error, maxRaw)}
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

// clip keeps small JSON values as they are and replaces large ones with a preview.
func clip(raw json.RawMessage) json.RawMessage {
	if len(raw) <= maxRaw {
		return raw
	}
	b, _ := json.Marshal(map[string]any{
		"truncated": true,
		"bytes":     len(raw),
		"preview":   truncate(string(raw), maxRaw/2),
	})
	return b
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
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
