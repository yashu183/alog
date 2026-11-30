// Package mcp is a minimal Model Context Protocol server (JSON-RPC 2.0 over
// stdio, one message per line) offering one tool: log_decision. Any agent that
// speaks MCP can use it to record its decisions as it makes them.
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

// ToolName is the one tool this server offers.
const ToolName = "log_decision"

const toolDescription = `Record a decision you made while working, so the user can later see why the code is the way it is (shown next to the code change in alog's history).

Call it right after you make a meaningful choice where another reasonable option existed: an approach, a design, a library, a data format, a trade-off, a scope cut, a default or a workaround. One call per decision. Don't call it for routine steps (reading files, running tests, small fixes).`

const instructions = `alog records this project's history. When you make a meaningful design choice, call log_decision with what you chose and why, and the alternatives you rejected.`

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

// Serve answers requests from r on w until r ends.
func Serve(r io.Reader, w io.Writer, version string, logDecision LogFunc) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	enc := json.NewEncoder(w)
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
		result, rerr := handle(req, version, logDecision)
		resp := response{JSONRPC: "2.0", ID: req.ID, Result: result, Error: rerr}
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return sc.Err()
}

func handle(req request, version string, logDecision LogFunc) (any, *rpcError) {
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
			"serverInfo":      map[string]any{"name": "alog", "version": version},
			"instructions":    instructions,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": []any{map[string]any{
			"name":        ToolName,
			"description": toolDescription,
			"inputSchema": inputSchema,
		}}}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{-32602, "invalid params"}
		}
		if p.Name != ToolName {
			return nil, &rpcError{-32602, fmt.Sprintf("unknown tool %q", p.Name)}
		}
		var d event.DecisionPayload
		if err := json.Unmarshal(p.Arguments, &d); err != nil || strings.TrimSpace(d.What) == "" {
			return toolResult(`log_decision needs at least "what"`, true), nil
		}
		d.Source, d.Evidence = "", "" // the agent logged it: not inferred
		msg, err := logDecision(d)
		if err != nil {
			return toolResult("alog couldn't record the decision: "+err.Error(), true), nil
		}
		return toolResult(msg, false), nil
	}
	return nil, &rpcError{-32601, "method not found: " + req.Method}
}

func toolResult(text string, isError bool) map[string]any {
	return map[string]any{
		"content": []any{map[string]any{"type": "text", "text": text}},
		"isError": isError,
	}
}
