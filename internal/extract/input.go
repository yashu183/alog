package extract

import (
	"encoding/json"
	"fmt"
	"strings"

	"alog/internal/adapter/claudecode"
	"alog/internal/event"
	"alog/internal/history"
	"alog/internal/record"
	"alog/internal/redact"
	"alog/internal/shadow"
	"alog/internal/store"
)

// Size caps for what is sent to a model, in bytes. Together they stay well
// inside a 16K-token context.
const (
	maxPrompt    = 4000
	maxAgentText = 20000
	maxDiff      = 6000
	maxSteps     = 40
)

// Input is everything known about one turn, ready for an extractor.
type Input struct {
	Prompt    string
	AgentText string // what the agent wrote during the turn; empty if unknown
	Summary   string
	Files     []string // files the turn changed
	FileStats []string // "path +a -d"
	Steps     []string // "Edit app.go"
	Diff      string
}

// Gather builds the Input for the turn snapshotted as e. Secrets are redacted.
func Gather(st store.Store, repo shadow.Repo, e shadow.Entry, n record.Note) (Input, error) {
	if n.Kind != record.Turn {
		return Input{}, fmt.Errorf("%s is not an agent turn", short(e.Hash))
	}
	in := Input{
		Prompt:  clip(redact.String(n.Prompt), maxPrompt),
		Summary: redact.String(n.Summary),
	}
	for _, f := range e.Files {
		in.Files = append(in.Files, f.Path)
		if f.Binary {
			in.FileStats = append(in.FileStats, f.Path+" (binary)")
		} else {
			in.FileStats = append(in.FileStats, fmt.Sprintf("%s +%d -%d", f.Path, f.Added, f.Deleted))
		}
	}

	steps, err := history.Steps(st, n.Session, n.Turn)
	if err != nil {
		return in, err
	}
	for i, s := range steps {
		if i == maxSteps {
			in.Steps = append(in.Steps, fmt.Sprintf("… %d more", len(steps)-maxSteps))
			break
		}
		line := strings.TrimSpace(s.Tool + " " + s.Detail)
		if s.Error != "" {
			line += " (failed: " + s.Error + ")"
		}
		in.Steps = append(in.Steps, redact.String(line))
	}

	in.AgentText = headTail(redact.String(agentText(st, n)), maxAgentText)

	if len(e.Files) > 0 {
		patch, err := repo.Patch(e.Hash, false)
		if err != nil {
			return in, err
		}
		in.Diff = clip(redact.String(patch), maxDiff)
	}
	return in, nil
}

// agentText is the agent's own words for the turn: from its transcript when
// its adapter can read one, otherwise from agent_message events.
func agentText(st store.Store, n record.Note) string {
	if n.Agent == claudecode.AgentName {
		path := transcriptPath(st, n.Session)
		if path != "" && !n.StartedAt.IsZero() && !n.EndedAt.IsZero() {
			if text := claudecode.TurnText(path, n.StartedAt, n.EndedAt); text != "" {
				return text
			}
		}
	}
	return messageText(st, n.Session, n.Turn)
}

// messageText joins a turn's agent_message events, reasoning included.
func messageText(st store.Store, session string, turn int) string {
	events, err := st.ReadEvents(session)
	if err != nil {
		return ""
	}
	var parts []string
	for _, ev := range events {
		if ev.Kind != event.AgentMessage || ev.Turn != turn {
			continue
		}
		var p event.AgentMessagePayload
		if json.Unmarshal(ev.Payload, &p) == nil && strings.TrimSpace(p.Text) != "" {
			parts = append(parts, strings.TrimSpace(p.Text))
		}
	}
	return strings.Join(parts, "\n\n")
}

// transcriptPath finds the latest transcript path a session's events mention.
func transcriptPath(st store.Store, session string) string {
	events, err := st.ReadEvents(session)
	if err != nil {
		return ""
	}
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Kind != event.TurnEnd {
			continue
		}
		var p event.TurnEndPayload
		if json.Unmarshal(events[i].Payload, &p) == nil && p.Transcript != "" {
			return p.Transcript
		}
	}
	return ""
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "\n… (cut)"
}

// headTail keeps the start and end of long text: agents tend to state their
// plan first and sum up last.
func headTail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	head := n * 3 / 5
	tail := n - head
	return strings.ToValidUTF8(s[:head], "") + "\n\n… (middle cut) …\n\n" + strings.ToValidUTF8(s[len(s)-tail:], "")
}

func short(h string) string {
	if len(h) > 7 {
		return h[:7]
	}
	return h
}
