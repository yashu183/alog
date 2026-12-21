package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"alog/internal/brain"
	"alog/internal/brainmcp"
	"alog/internal/config"
	"alog/internal/engine"
	"alog/internal/event"
	"alog/internal/mcp"
	"alog/internal/store"
)

// activeWindow is how recently a session must have been active for an MCP
// decision to join its open turn.
const activeWindow = 2 * time.Hour

// cmdMCP serves alog's tools over stdio for any MCP client: the memory-graph
// tools always (Claude Desktop, or any agent), plus log_decision when started
// in a project alog tracks.
func cmdMCP(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	dir := fs.String("dir", "", "project directory (default: $ALOG_DIR, the agent's project dir, then the current directory)")
	_ = fs.Parse(args)

	home, err := brain.Home()
	if err != nil {
		return err
	}
	root := firstNonEmpty(*dir, os.Getenv("ALOG_DIR"), os.Getenv("CLAUDE_PROJECT_DIR"), os.Getenv("CURSOR_PROJECT_DIR"), ".")
	return mcpServer(home, root, homeMode(home)).Serve(os.Stdin, os.Stdout)
}

// mcpServer is alog's MCP server for a mode. The mode is read once: Claude
// reads the instructions only when a session starts. In manual mode nothing
// saves on its own, so log_decision isn't offered in projects either.
func mcpServer(home, root, mode string) mcp.Server {
	instructions := brainmcp.InstructionsForMode(mode)
	srv := mcp.Server{Version: version, InstructionsFor: instructions, Tools: brainmcp.ToolsFor(home, nil, mode)}
	if _, err := store.Find(root); err == nil && mode != config.ModeManual {
		srv.InstructionsFor = func(client string) string {
			return mcp.DecisionInstructions + "\n\n" + instructions(client)
		}
		srv.Tools = append([]mcp.Tool{mcp.DecisionTool(decisionLogger(root))}, srv.Tools...)
	}
	return srv
}

// decisionLogger records log_decision calls into the project at root.
func decisionLogger(root string) mcp.LogFunc {
	return func(d event.DecisionPayload) (string, error) {
		eng, err := engine.Open(root)
		if errors.Is(err, store.ErrNotInitialized) {
			return "", fmt.Errorf("alog isn't tracking %s (run `alog init` there)", root)
		}
		if err != nil {
			return "", err
		}
		s, err := pickSession(eng.Store, os.Getenv("ALOG_SESSION"))
		if err != nil {
			return "", err
		}
		payload, _ := json.Marshal(d)
		if err := eng.Handle(event.Event{Agent: s.Agent, Session: s.Session, Kind: event.Decision, Payload: payload}); err != nil {
			eng.LogError(err)
			return "", err
		}
		where := fmt.Sprintf("turn %d", s.Turn)
		if !s.Open {
			where = fmt.Sprintf("the last finished turn (%d)", s.Turn)
		}
		return fmt.Sprintf("Recorded in alog: %q, attached to %s of session %s.", d.What, where, short12(s.Session)), nil
	}
}

// pickSession chooses the session a decision belongs to: the one named by
// ALOG_SESSION (set by whoever starts the agent), else the most recently active session with
// an open turn, else the most recent session (the decision joins its last turn).
func pickSession(st store.Store, named string) (store.SessionState, error) {
	if named != "" {
		s, err := st.LoadSession(named)
		if err != nil {
			return store.SessionState{}, err
		}
		if s.Agent == "" {
			return store.SessionState{}, fmt.Errorf("ALOG_SESSION=%s has no recorded events", named)
		}
		return *s, nil
	}
	sessions, err := st.Sessions()
	if err != nil {
		return store.SessionState{}, err
	}
	for _, s := range sessions {
		if s.Open && time.Since(s.UpdatedAt) < activeWindow {
			return s, nil
		}
	}
	for _, s := range sessions {
		if s.Turn > 0 {
			return s, nil
		}
	}
	return store.SessionState{}, errors.New("no agent turn has been recorded yet, so there's nothing to attach the decision to")
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func short12(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}
