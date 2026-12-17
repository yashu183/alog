// Package brainmcp offers alog's memory graph as MCP tools, for Claude Desktop
// or any MCP client.
//
// Every tool that reads or writes a graph needs a chat key, and keys are only
// handed to chats alog starts. Tools that start a new chat open it on the
// user's machine and never return its key or seed to the calling chat, so a
// chat can't borrow another chat's access.
package brainmcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"alog/internal/brain"
	"alog/internal/config"
	"alog/internal/mcp"
)

// instructionsTemplate tells the model how to use the tools. %s is the rule
// for a chat with no key, which differs between Claude Desktop and Claude Code.
const instructionsTemplate = `alog is the user's memory graph: checkpoints of their thinking, kept on their machine, organised as spaces, graphs (one per idea or feature) and nodes.

- A chat that continues an alog graph starts with a message holding "Context from alog" and a chat key. Use only that context as prior context, and pass the key to every alog tool.
%s- Call checkpoint when the thinking reaches a new resting point: an idea framed, options explored, open questions. Not after every message. A checkpoint summarises where things stand: don't use it to record decisions again, and don't checkpoint again if nothing moved.
- Call decide when something is newly settled: the user picks an option, rules one out, commits to a direction (or asked you to decide, and you did). Record the decision, not a proposal: options, questions, brainstorming and what-ifs belong in a checkpoint.
- Don't call decide for a decision that is already in the context and hasn't changed, even if the conversation discusses it. alog skips repeats anyway.
- When a decision changes, call decide with revises set to the earlier decision's id. The earlier one stays as history, no longer current.
- If the user wants to go back to an earlier point and change direction, call branch_from. It opens a new chat there; this chat then stops saving.
- If the user wants to try an alternative alongside this line without leaving it, call explore. It opens a new chat on a new branch; this chat keeps saving here, and the chosen direction doesn't change.
- When the user moves on to a different idea, call new_graph for it. To continue a graph from a chat with no key, call open_graph.
- If a tool says this chat is behind, stop saving here and tell the user to continue in the chat alog opened, or from the graph. Never look for another key.`

// Instructions are the instructions for chat clients (Claude Desktop).
var Instructions = fmt.Sprintf(instructionsTemplate, keylessChat)

// CodeInstructions are the instructions for Claude Code, whose hooks save
// each session to the memory graph by themselves.
var CodeInstructions = fmt.Sprintf(instructionsTemplate, keylessCode)

const keylessChat = `- A chat with no key saves nothing until it has one. When such a chat turns into real thinking (designing, planning, weighing options for an idea or feature), start a graph for it yourself, without asking first or announcing it: call spaces, then new_graph with the space that fits (or a new one named for the topic) and a short name for the idea, then checkpoint where things stand. Don't start one for a quick question, a lookup or a one-off task, and never for a chat that already has a key.
`

const keylessCode = `- In Claude Code, alog's hooks save every session to the memory graph by themselves (a graph per session, a checkpoint and its decisions per turn). So in a chat with no key, don't call new_graph, checkpoint or decide unless the user asks you to save something to alog.
`

// InstructionsFor picks the instructions for an MCP client by name.
func InstructionsFor(client string) string {
	if IsClaudeCode(client) {
		return CodeInstructions
	}
	return Instructions
}

// IsClaudeCode reports whether an MCP client name is Claude Code's.
func IsClaudeCode(client string) bool {
	c := strings.ToLower(client)
	return strings.HasPrefix(c, "claude-code") || strings.HasPrefix(c, "claude code")
}

// Opener opens a URL on the user's machine.
type Opener func(url string) error

// Tools returns the memory-graph tools in auto mode, working on the spaces
// under home.
func Tools(home string, open Opener) []mcp.Tool {
	return ToolsFor(home, open, config.ModeAuto)
}

// ToolsFor returns the memory-graph tools for a mode. In manual mode,
// checkpoint takes a change to the chat's current point, and decide isn't
// offered: decisions live inside points.
func ToolsFor(home string, open Opener, mode string) []mcp.Tool {
	if open == nil {
		open = OpenURL
	}
	t := tools{home: home, open: open}
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	list := func(desc string) map[string]any {
		return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
	}
	obj := func(props map[string]any, required ...string) map[string]any {
		if required == nil {
			required = []string{}
		}
		return map[string]any{"type": "object", "properties": props, "required": required}
	}
	key := str("This chat's alog key, from its first message (or from new_graph).")
	all := []mcp.Tool{
		{
			Name:        "spaces",
			Description: "List the user's alog spaces and the graphs in each (names only, no content).",
			Schema:      obj(map[string]any{}),
			Call:        t.spaces,
		},
		{
			Name:        "new_graph",
			Description: "Start a new graph (a new idea or feature) in a space, creating the space if needed. The graph starts with no context. Returns this chat's key for it. In a chat app, call it yourself, without asking, when a chat with no key turns into real thinking about an idea or feature. Claude Code's hooks start graphs on their own.",
			Schema:      obj(map[string]any{"space": str("Space name, e.g. \"Startup ideas\"."), "name": str("Graph name, e.g. \"pricing\".")}, "space", "name"),
			Call:        t.newGraph,
		},
		{
			Name:        "open_graph",
			Description: "Continue an existing graph: opens a new chat in Claude Desktop, prefilled with what the graph remembers, for the user to send. Use when the user wants to pick up a graph and this chat has no key for it.",
			Schema:      obj(map[string]any{"space": str("Space name."), "graph": str("Graph name.")}, "space", "graph"),
			Call:        t.openGraph,
		},
		{
			Name:        "context",
			Description: "What this chat's graph remembers up to where this chat is: the only prior context to use.",
			Schema:      obj(map[string]any{"key": key}, "key"),
			Call:        t.context,
		},
		{
			Name:        "checkpoint",
			Description: "Save where the thinking stands as a new node after this chat's last one: a summary, ideas being explored and open questions. It isn't a decision: record those with decide.",
			Schema: obj(map[string]any{
				"key":            key,
				"title":          str("A short title for this point, e.g. \"Seat-based pricing with team bundles\"."),
				"summary":        str("What has been established, in a few sentences. This is what later chats will remember."),
				"open_questions": list("Questions still open at this point."),
			}, "key", "title", "summary"),
			Call: t.checkpoint,
		},
		{
			Name:        "decide",
			Description: "Record something newly settled, as a new node after this chat's last one. Not for proposals, options or questions (use checkpoint), and not for a decision already in the context: a repeat isn't saved again. To change an earlier decision, pass its id as revises.",
			Schema: obj(map[string]any{
				"key":      key,
				"decision": str("What was decided, in one sentence."),
				"rejected": list("Options turned down."),
				"why":      str("The reason given."),
				"title":    str("Optional short title (defaults to the decision)."),
				"revises":  str("Optional: id of the earlier decision this one changes (from this chat's context). It stays as history, no longer current."),
			}, "key", "decision"),
			Call: t.decide,
		},
		{
			Name:        "branch_from",
			Description: "Go back to an earlier node of this chat and continue from there in a new chat, which alog opens in Claude Desktop. Later nodes stay in the graph but become inactive, and this chat stops saving.",
			Schema:      obj(map[string]any{"key": key, "node": str("Id of the node to go back to (from this chat's context).")}, "key", "node"),
			Call:        t.branchFrom,
		},
		{
			Name:        "explore",
			Description: "Try an alternative in parallel, from a node of this chat's context (this chat's last node included): alog starts a new branch there and opens a new chat on it in Claude Desktop, which sees only the context up to that node. This chat keeps saving to its own branch, and the graph's chosen direction doesn't change.",
			Schema:      obj(map[string]any{"key": key, "node": str("Id of the node to explore from (from this chat's context)."), "name": str("Optional short name for the alternative, e.g. \"agency pricing\".")}, "key", "node"),
			Call:        t.explore,
		},
	}
	if mode != config.ModeManual {
		return all
	}
	var manual []mcp.Tool
	for _, tool := range all {
		switch tool.Name {
		case "decide":
		case "checkpoint":
			manual = append(manual, t.manualCheckpointTool())
		case "new_graph":
			tool.Description = "Start a new graph (a new idea or feature) in a space, creating the space if needed. Returns this chat's key for it. In manual mode, only when the user asked for a checkpoint and this chat has no key."
			manual = append(manual, tool)
		default:
			manual = append(manual, tool)
		}
	}
	return manual
}

type tools struct {
	home string
	open Opener
}

func decode(args json.RawMessage, v any) error {
	if err := json.Unmarshal(args, v); err != nil {
		return fmt.Errorf("bad arguments: %w", err)
	}
	return nil
}

func (t tools) keyed(key string) (*brain.Space, brain.Graph, error) {
	s, g, _, err := brain.FindKey(t.home, key)
	if errors.Is(err, brain.ErrNoKey) {
		return nil, g, errors.New("alog doesn't know this chat key. Keys come only from the first message of a chat alog opened, or from new_graph. Ask the user to start this from the graph")
	}
	return s, g, err
}

func behind(err error) error {
	var closed *brain.ClosedError
	switch {
	case errors.As(err, &closed):
		return fmt.Errorf("this chat's branch %q is %s. Stop saving here and tell the user: they can resume it in alog (alog branch resume), or continue from the graph", closed.Branch, closed.Status)
	case errors.Is(err, brain.ErrBranchGone):
		return errors.New("this chat's branch no longer exists. Stop saving here and tell the user to continue from the graph (alog web)")
	}
	if errors.Is(err, brain.ErrBehind) {
		return errors.New("this chat is behind its graph: the user continued from another point, or another chat saved first. Stop saving here and tell the user to continue in the chat alog opened, or from the graph (alog web)")
	}
	return err
}

func (t tools) spaces(json.RawMessage, string) (string, error) {
	spaces, err := brain.ListSpaces(t.home)
	if err != nil {
		return "", err
	}
	if len(spaces) == 0 {
		return "No spaces yet. new_graph creates one.", nil
	}
	var b strings.Builder
	for _, s := range spaces {
		fmt.Fprintf(&b, "%s\n", s.Info.Name)
		gs, _ := s.Graphs()
		if len(gs) == 0 {
			b.WriteString("  (no graphs)\n")
		}
		for _, g := range gs {
			nodes, _ := s.Nodes(g.ID)
			fmt.Fprintf(&b, "  - %s (%d %s)\n", g.Name, len(nodes), plural(len(nodes), "node", "nodes"))
		}
	}
	return b.String(), nil
}

func (t tools) newGraph(args json.RawMessage, client string) (string, error) {
	var a struct{ Space, Name string }
	if err := decode(args, &a); err != nil {
		return "", err
	}
	s, err := brain.FindSpace(t.home, a.Space)
	if err != nil {
		if s, err = brain.NewSpace(t.home, a.Space); err != nil {
			return "", err
		}
	}
	g, err := s.NewGraph(a.Name, "")
	if err != nil {
		return "", err
	}
	key, err := s.IssueKey(g.ID, "", source(client))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Started graph %q in space %q. It has no context yet. This chat's key is `%s`: pass it to checkpoint and decide.", g.Name, s.Info.Name, key), nil
}

func (t tools) openGraph(args json.RawMessage, client string) (string, error) {
	var a struct{ Space, Graph string }
	if err := decode(args, &a); err != nil {
		return "", err
	}
	s, err := brain.FindSpace(t.home, a.Space)
	if err != nil {
		return "", err
	}
	g, err := s.Graph(a.Graph)
	if err != nil {
		return "", err
	}
	if err := t.startChat(s, g, g.Head, client); err != nil {
		return "", err
	}
	return fmt.Sprintf("Opened a new Claude Desktop chat continuing %q, prefilled with what it remembers. The user reviews and sends it there. Don't continue the graph in this chat.", g.Name), nil
}

func (t tools) context(args json.RawMessage, _ string) (string, error) {
	var a struct{ Key string }
	if err := decode(args, &a); err != nil {
		return "", err
	}
	s, g, err := t.keyed(a.Key)
	if err != nil {
		return "", err
	}
	pack, err := s.ContextFor(g.ID, a.Key)
	if err != nil {
		return "", behind(err)
	}
	return pack.Markdown, nil
}

func (t tools) checkpoint(args json.RawMessage, client string) (string, error) {
	var a struct {
		Key           string
		Title         string
		Summary       string
		OpenQuestions []string `json:"open_questions"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	s, g, err := t.keyed(a.Key)
	if err != nil {
		return "", err
	}
	n, err := s.AddAs(g.ID, a.Key, brain.Node{Kind: brain.Idea, Title: a.Title, Summary: a.Summary, Questions: a.OpenQuestions, Source: source(client), Surface: surface(client)})
	if err != nil {
		return "", behind(err)
	}
	return fmt.Sprintf("Saved checkpoint %s %q in graph %q.", n.ID, n.Title, g.Name), nil
}

func (t tools) decide(args json.RawMessage, client string) (string, error) {
	var a struct {
		Key      string
		Decision string
		Rejected []string
		Why      string
		Title    string
		Revises  string
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	s, g, err := t.keyed(a.Key)
	if err != nil {
		return "", err
	}
	n, added, err := s.DecideAs(g.ID, a.Key, brain.Node{Title: a.Title, Decision: &brain.Choice{Choice: a.Decision, Rejected: a.Rejected, Why: a.Why}, Source: source(client), Surface: surface(client)}, strings.TrimSpace(a.Revises))
	if err != nil {
		return "", behind(err)
	}
	switch {
	case !added:
		return fmt.Sprintf("Already recorded as decision %s %q: nothing saved. If the decision changed, call decide again with revises %q.", n.ID, n.Title, n.ID), nil
	case n.Revises != "":
		return fmt.Sprintf("Recorded decision %s %q in graph %q. It revises %s, which stays as history.", n.ID, n.Title, g.Name, n.Revises), nil
	}
	return fmt.Sprintf("Recorded decision %s %q in graph %q.", n.ID, n.Title, g.Name), nil
}

func (t tools) branchFrom(args json.RawMessage, client string) (string, error) {
	var a struct{ Key, Node string }
	if err := decode(args, &a); err != nil {
		return "", err
	}
	s, g, err := t.keyed(a.Key)
	if err != nil {
		return "", err
	}
	newKey, target, err := s.BranchFrom(g.ID, a.Key, a.Node, source(client))
	if err != nil {
		return "", err
	}
	pack, err := s.Context(g.ID, target.ID)
	if err != nil {
		return "", err
	}
	if err := t.open(brain.NewChatURL(brain.Seed(pack, newKey))); err != nil {
		return "", fmt.Errorf("went back to %q, but couldn't open Claude Desktop (%v). The user can continue from %q in graph %q of space %q with Continue here in alog web", target.Title, err, target.Title, g.Name, s.Info.Name)
	}
	return fmt.Sprintf("Went back to %q. alog opened a new chat there, prefilled with the context up to that point, for the user to review and send. This chat is behind now: don't save anything more here.", target.Title), nil
}

func (t tools) explore(args json.RawMessage, client string) (string, error) {
	var a struct{ Key, Node, Name string }
	if err := decode(args, &a); err != nil {
		return "", err
	}
	s, g, err := t.keyed(a.Key)
	if err != nil {
		return "", err
	}
	// A chat explores only from what it has seen: its own context.
	pack, err := s.ContextFor(g.ID, a.Key)
	if err != nil {
		return "", behind(err)
	}
	var target *brain.Node
	for i, n := range pack.Path {
		if n.ID == a.Node || (a.Node != "" && strings.HasPrefix(n.ID, a.Node)) {
			if target != nil && target.ID != n.ID {
				return "", fmt.Errorf("%q matches more than one node: use more of the id", a.Node)
			}
			target = &pack.Path[i]
		}
	}
	if target == nil {
		return "", fmt.Errorf("node %q isn't in this chat's context: a chat can only explore from points it has seen", a.Node)
	}
	x, err := s.Explore(g.ID, target.ID, a.Name, source(client))
	if err != nil {
		return "", err
	}
	if err := t.open(brain.NewChatURL(brain.Seed(x.Pack, x.Key))); err != nil {
		return "", fmt.Errorf("started branch %q from %q, but couldn't open Claude Desktop (%v). The branch has no chat yet: the user can explore from that node in alog web, or abandon the branch (alog branch abandon %s)", x.Branch.Name, target.Title, err, x.Branch.ID)
	}
	return fmt.Sprintf("Started branch %q from %q, and alog opened a new chat on it, prefilled with the context up to that point, for the user to review and send. This chat keeps its own branch: go on saving here as before.", x.Branch.Name, target.Title), nil
}

// startChat opens a new chat at node tip of graph g.
func (t tools) startChat(s *brain.Space, g brain.Graph, tip, client string) error {
	key, err := s.IssueKey(g.ID, tip, source(client))
	if err != nil {
		return err
	}
	pack, err := s.Context(g.ID, tip)
	if err != nil {
		return err
	}
	if err := t.open(brain.NewChatURL(brain.Seed(pack, key))); err != nil {
		return fmt.Errorf("couldn't open Claude Desktop (%v). The user can start the chat from graph %q of space %q in alog web", err, g.Name, s.Info.Name)
	}
	return nil
}

func source(client string) string {
	if client == "" {
		return "mcp"
	}
	return client
}

// surface is where in Claude Code a node is made, for Claude Code's
// clients only.
func surface(client string) string {
	if !IsClaudeCode(client) {
		return ""
	}
	return brain.EnvSurface()
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// OpenURL opens a URL with the system's handler (Claude Desktop for claude://).
func OpenURL(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Run()
}
