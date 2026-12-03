// Package brainmcp offers alog's memory graph as MCP tools, for Claude Desktop
// or any MCP client.
//
// Every tool that reads or writes a graph needs a chat key, and keys are only
// handed to chats alog starts. Tools that start a new chat open it on the
// user's machine and never return its key or seed to the calling chat, so a
// chat can't borrow another chat's access.
package brainmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"alog/internal/brain"
	"alog/internal/mcp"
)

// Instructions tell the model how to use the tools.
const Instructions = `alog is the user's memory graph: checkpoints of their thinking, kept on their machine, organised as spaces, graphs (one per idea or feature) and nodes.

- A chat that continues an alog graph starts with a message holding "Context from alog" and a chat key. Use only that context as prior context, and pass the key to every alog tool.
- Call checkpoint when the thinking reaches a new resting point: an idea framed, an option explored, a conclusion reached. Not after every message.
- Call decide whenever the user decides something: picks an option, rules one out, commits to a direction. Record their decision, not your suggestion.
- If the user wants to go back to an earlier point, call branch_from. It opens a new chat there; this chat then stops saving.
- To start a new idea, call new_graph. To continue a graph from a chat with no key, call open_graph.
- If a tool says this chat is behind, stop saving here and tell the user to continue in the chat alog opened, or from the graph. Never look for another key.`

// Opener opens a URL on the user's machine.
type Opener func(url string) error

// Tools returns the memory-graph tools, working on the spaces under home.
// After each checkpoint, suggest (when not nil) runs in the background to
// propose the decisions in it, which the user confirms in the graph view.
func Tools(home string, open Opener, suggest Suggester) []mcp.Tool {
	if open == nil {
		open = OpenURL
	}
	t := tools{home: home, open: open, suggest: suggest}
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
	return []mcp.Tool{
		{
			Name:        "spaces",
			Description: "List the user's alog spaces and the graphs in each (names only, no content).",
			Schema:      obj(map[string]any{}),
			Call:        t.spaces,
		},
		{
			Name:        "new_graph",
			Description: "Start a new graph (a new idea or feature) in a space, creating the space if needed. The graph starts with no context. Returns this chat's key for it.",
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
			Description: "Save where the thinking stands as a new node after this chat's last one.",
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
			Description: "Record a decision the user made, as a new node after this chat's last one.",
			Schema: obj(map[string]any{
				"key":      key,
				"decision": str("What the user decided, in one sentence."),
				"rejected": list("Options the user turned down."),
				"why":      str("The user's reason."),
				"title":    str("Optional short title (defaults to the decision)."),
			}, "key", "decision"),
			Call: t.decide,
		},
		{
			Name:        "branch_from",
			Description: "Go back to an earlier node of this chat and continue from there in a new chat, which alog opens in Claude Desktop. Later nodes stay in the graph but become inactive, and this chat stops saving.",
			Schema:      obj(map[string]any{"key": key, "node": str("Id of the node to go back to (from this chat's context).")}, "key", "node"),
			Call:        t.branchFrom,
		},
	}
}

type tools struct {
	home    string
	open    Opener
	suggest Suggester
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
	if errors.Is(err, brain.ErrBehind) {
		return errors.New("this chat is behind its graph: the user continued from another point, or another chat saved first. Stop saving here and tell the user to continue in the chat alog opened, or from the graph (alog web, or alog open)")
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
	n, err := s.AddAs(g.ID, a.Key, brain.Node{Kind: brain.Idea, Title: a.Title, Summary: a.Summary, Questions: a.OpenQuestions, Source: source(client)})
	if err != nil {
		return "", behind(err)
	}
	if t.suggest != nil && n.Summary != "" {
		// Best effort: without the local model there are simply no suggestions.
		go func() { _, _ = t.suggest(context.Background(), s, g.ID, n.ID) }()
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
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	s, g, err := t.keyed(a.Key)
	if err != nil {
		return "", err
	}
	n, err := s.AddAs(g.ID, a.Key, brain.Node{Kind: brain.Decision, Title: a.Title, Decision: &brain.Choice{Choice: a.Decision, Rejected: a.Rejected, Why: a.Why}, Source: source(client)})
	if err != nil {
		return "", behind(err)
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
		return "", fmt.Errorf("went back to %q, but couldn't open Claude Desktop (%v). The user can run: alog open --space %q --graph %q", target.Title, err, s.Info.Name, g.Name)
	}
	return fmt.Sprintf("Went back to %q. alog opened a new chat there, prefilled with the context up to that point, for the user to review and send. This chat is behind now: don't save anything more here.", target.Title), nil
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
		return fmt.Errorf("couldn't open Claude Desktop (%v). The user can run: alog open --space %q --graph %q", err, s.Info.Name, g.Name)
	}
	return nil
}

func source(client string) string {
	if client == "" {
		return "mcp"
	}
	return client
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
