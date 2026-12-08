// Package mcp is a minimal Model Context Protocol server (JSON-RPC 2.0 over
// stdio, one message per line). It serves alog's tools: log_decision for
// coding agents, and the memory-graph tools (see internal/brainmcp).
package mcp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"alog/internal/event"
)

// LatestVersion is the protocol version offered when the client asks for one
// this server doesn't know.
const LatestVersion = "2025-06-18"

var knownVersions = map[string]bool{"2024-11-05": true, "2025-03-26": true, "2025-06-18": true}

// ToolName is the coding agents' decision tool.
const ToolName = "log_decision"

// Tool is one tool the server offers.
type Tool struct {
	Name        string
	Description string
	Schema      map[string]any
	// Call runs the tool. client is the MCP client's name ("claude-ai", …).
	// An error is shown to the model as a failed tool call, not a protocol error.
	Call func(args json.RawMessage, client string) (string, error)
}

// Server is a set of tools.
type Server struct {
	Version      string
	Instructions string
	// InstructionsFor, when set, gives the instructions for a client by name
	// ("claude-code", "claude-ai", …) in place of Instructions.
	InstructionsFor func(client string) string
	Tools           []Tool
}

const toolDescription = `Record a decision you made while working, so the user can later see why the code is the way it is (shown next to the code change in alog's history).

Call it right after you make a meaningful choice where another reasonable option existed: an approach, a design, a library, a data format, a trade-off, a scope cut, a default or a workaround. One call per decision. Don't call it for routine steps (reading files, running tests, small fixes).`

// DecisionInstructions tell a coding agent when to use log_decision.
const DecisionInstructions = `alog records this project's history. When you make a meaningful design choice, call log_decision with what you chose and why, and the alternatives you rejected.`

var inputSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"what": map[string]any{"type": "string", "description": "The choice, in a short sentence."},
		"why":  map[string]any{"type": "string", "description": "The reason for it."},
		"alternatives": map[string]any{
			"type":        "array",
			"description": "Options considered and not taken.",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"option":           map[string]any{"type": "string"},
					"rejected_because": map[string]any{"type": "string"},
				},
				"required": []string{"option"},
			},
		},
		"confidence": map[string]any{"type": "string", "enum": []string{"low", "medium", "high"}},
		"reversible": map[string]any{"type": "boolean", "description": "Can it be undone cheaply later?"},
		"files":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Files the decision shaped."},
		"revisit":    map[string]any{"type": "string", "description": "When this choice should be reconsidered, if ever."},
	},
	"required": []string{"what"},
}

// LogFunc records a decision and returns a short confirmation for the agent.
type LogFunc func(d event.DecisionPayload) (string, error)

// DecisionTool is log_decision, recording through log.
func DecisionTool(log LogFunc) Tool {
	return Tool{Name: ToolName, Description: toolDescription, Schema: inputSchema, Call: func(args json.RawMessage, _ string) (string, error) {
		var d event.DecisionPayload
		if err := json.Unmarshal(args, &d); err != nil || strings.TrimSpace(d.What) == "" {
			return "", fmt.Errorf(`log_decision needs at least "what"`)
		}
		d.Source, d.Evidence = "", "" // the agent logged it: not inferred
		msg, err := log(d)
		if err != nil {
			return "", fmt.Errorf("alog couldn't record the decision: %w", err)
		}
		return msg, nil
	}}
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Serve answers requests from r on w until r ends, offering log_decision only.
func Serve(r io.Reader, w io.Writer, version string, logDecision LogFunc) error {
	return Server{Version: version, Instructions: DecisionInstructions, Tools: []Tool{DecisionTool(logDecision)}}.Serve(r, w)
}

// Serve answers requests from r on w until r ends.
func (srv Server) Serve(r io.Reader, w io.Writer) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	enc := json.NewEncoder(w)
	client := ""
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var req request
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			if err := enc.Encode(response{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{-32700, "parse error"}}); err != nil {
				return err
			}
			continue
		}
		if len(req.ID) == 0 {
			continue // a notification (initialized, cancelled, …): nothing to answer
		}
		if req.Method == "initialize" {
			var p struct {
				ClientInfo struct {
					Name string `json:"name"`
				} `json:"clientInfo"`
			}
			_ = json.Unmarshal(req.Params, &p)
			client = p.ClientInfo.Name
		}
		result, rerr := srv.handle(req, client)
		resp := response{JSONRPC: "2.0", ID: req.ID, Result: result, Error: rerr}
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return sc.Err()
}

func (srv Server) instructions(client string) string {
	if srv.InstructionsFor != nil {
		return srv.InstructionsFor(client)
	}
	return srv.Instructions
}

func (srv Server) handle(req request, client string) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		v := p.ProtocolVersion
		if !knownVersions[v] {
			v = LatestVersion
		}
		return map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "alog", "version": srv.Version},
			"instructions":    srv.instructions(client),
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		tools := []any{}
		for _, t := range srv.Tools {
			tools = append(tools, map[string]any{"name": t.Name, "description": t.Description, "inputSchema": t.Schema})
		}
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{-32602, "invalid params"}
		}
		for _, t := range srv.Tools {
			if t.Name != p.Name {
				continue
			}
			args := p.Arguments
			if len(args) == 0 {
				args = json.RawMessage("{}")
			}
			msg, err := t.Call(args, client)
			if err != nil {
				return toolResult(err.Error(), true), nil
			}
			return toolResult(msg, false), nil
		}
		return nil, &rpcError{-32602, fmt.Sprintf("unknown tool %q", p.Name)}
	}
	return nil, &rpcError{-32601, "method not found: " + req.Method}
}

func toolResult(text string, isError bool) map[string]any {
	return map[string]any{
		"content": []any{map[string]any{"type": "text", "text": text}},
		"isError": isError,
	}
}
