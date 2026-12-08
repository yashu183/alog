package brainmcp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"alog/internal/brain"
	"alog/internal/mcp"
)

// session drives the server like an MCP client: one call at a time.
type session struct {
	t      *testing.T
	srv    mcp.Server
	home   string
	opened []string
}

func newSession(t *testing.T) *session {
	s := &session{t: t, home: t.TempDir()}
	s.srv = mcp.Server{Version: "test", Instructions: Instructions, Tools: Tools(s.home, func(u string) error {
		s.opened = append(s.opened, u)
		return nil
	}, nil)}
	return s
}

// call runs one tool and returns its text and whether it failed.
func (s *session) call(tool string, args map[string]any) (string, bool) {
	s.t.Helper()
	a, _ := json.Marshal(args)
	in := `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"clientInfo":{"name":"claude-ai"}}}` + "\n" +
		fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, tool, a) + "\n"
	var out strings.Builder
	if err := s.srv.Serve(strings.NewReader(in), &out); err != nil {
		s.t.Fatal(err)
	}
	sc := bufio.NewScanner(strings.NewReader(out.String()))
	sc.Buffer(nil, 1<<20)
	var last map[string]any
	for sc.Scan() {
		_ = json.Unmarshal(sc.Bytes(), &last)
	}
	res, ok := last["result"].(map[string]any)
	if !ok {
		s.t.Fatalf("%s: %v", tool, last)
	}
	text := res["content"].([]any)[0].(map[string]any)["text"].(string)
	return text, res["isError"] == true
}

func (s *session) ok(tool string, args map[string]any) string {
	s.t.Helper()
	text, failed := s.call(tool, args)
	if failed {
		s.t.Fatalf("%s failed: %s", tool, text)
	}
	return text
}

var keyRe = regexp.MustCompile("`(ak[0-9a-f]{16})`")
var nodeRe = regexp.MustCompile(`\b(n[0-9a-f]{8})\b`)

// The user's example in Claude Desktop: a chat ideates A → B → C, the user
// asks to go back to B, alog opens a new chat there, and that chat builds D
// with no trace of C. The old chat is locked out.
func TestDesktopFlow(t *testing.T) {
	s := newSession(t)

	text := s.ok("new_graph", map[string]any{"space": "Startup ideas", "name": "pricing"})
	k1 := keyRe.FindStringSubmatch(text)[1]

	s.ok("checkpoint", map[string]any{"key": k1, "title": "Freemium", "summary": "marker-A free tier"})
	text = s.ok("decide", map[string]any{"key": k1, "decision": "Charge per seat", "rejected": []string{"usage-based"}, "why": "marker-B predictable"})
	b := nodeRe.FindStringSubmatch(text)[1]
	s.ok("checkpoint", map[string]any{"key": k1, "title": "Enterprise", "summary": "marker-C sso", "open_questions": []string{"3x?"}})

	// Go back to B: a new chat opens there, and its key never reaches this chat.
	text = s.ok("branch_from", map[string]any{"key": k1, "node": b})
	if len(s.opened) != 1 {
		t.Fatalf("expected one new chat, got %d", len(s.opened))
	}
	u, _ := url.Parse(s.opened[0])
	seed := u.Query().Get("q")
	k2 := keyRe.FindStringSubmatch(seed)[1]
	if strings.Contains(text, k2) {
		t.Fatal("the new chat's key leaked to the old chat")
	}
	if !strings.Contains(seed, "marker-A") || !strings.Contains(seed, "marker-B") || strings.Contains(seed, "marker-C") {
		t.Fatalf("seed should hold A and B only:\n%s", seed)
	}

	// The old chat can neither save nor read.
	for _, tool := range []string{"checkpoint", "context"} {
		text, failed := s.call(tool, map[string]any{"key": k1, "title": "x", "summary": "x"})
		if !failed || !strings.Contains(text, "behind") {
			t.Fatalf("old chat %s: %v %s", tool, failed, text)
		}
	}

	// The new chat continues from B.
	s.ok("checkpoint", map[string]any{"key": k2, "title": "Team bundles", "summary": "marker-D packs of five"})
	ctx := s.ok("context", map[string]any{"key": k2})
	for _, m := range []string{"marker-A", "marker-B", "marker-D"} {
		if !strings.Contains(ctx, m) {
			t.Fatalf("context missing %s", m)
		}
	}
	if strings.Contains(ctx, "marker-C") {
		t.Fatal("context of D holds C")
	}

	// Listing spaces shows names, never content.
	list := s.ok("spaces", nil)
	if !strings.Contains(list, "pricing (4 nodes)") || strings.Contains(list, "marker") {
		t.Fatalf("spaces:\n%s", list)
	}

	// open_graph starts a chat at the head without giving this chat a key.
	text = s.ok("open_graph", map[string]any{"space": "startup ideas", "graph": "pricing"})
	if len(s.opened) != 2 || keyRe.MatchString(text) {
		t.Fatalf("open_graph: %s", text)
	}
	seed2, _ := url.Parse(s.opened[1])
	if q := seed2.Query().Get("q"); !strings.Contains(q, "marker-D") || strings.Contains(q, "marker-C") {
		t.Fatalf("open_graph seed:\n%s", q)
	}

	// Made-up keys get nothing.
	if text, failed := s.call("context", map[string]any{"key": "ak0000000000000000"}); !failed || strings.Contains(text, "marker") {
		t.Fatalf("bad key: %s", text)
	}
}

func TestToolList(t *testing.T) {
	s := newSession(t)
	in := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n"
	var out strings.Builder
	_ = s.srv.Serve(strings.NewReader(in), &out)
	var resp struct {
		Result struct {
			Tools []struct {
				Name        string         `json:"name"`
				InputSchema map[string]any `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(out.String()), &resp); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range resp.Result.Tools {
		names = append(names, tool.Name)
		if tool.InputSchema["type"] != "object" {
			t.Errorf("%s schema = %v", tool.Name, tool.InputSchema)
		}
	}
	if got := strings.Join(names, " "); got != "spaces new_graph open_graph context checkpoint decide branch_from explore" {
		t.Fatalf("tools = %s", got)
	}
}

// A chat with no key starts its own graph once the thinking is real: spaces,
// then new_graph, then checkpoint. A later chat on the same topic reuses the
// space instead of making a second one.
func TestAChatWithNoKeyStartsItsOwnGraph(t *testing.T) {
	if !strings.Contains(Instructions, "without asking first") {
		t.Fatal("the instructions should tell a chat with no key to start a graph itself")
	}
	s := newSession(t)
	s.ok("spaces", nil)

	text := s.ok("new_graph", map[string]any{"space": "Backups", "name": "pgbak"})
	key := keyRe.FindStringSubmatch(text)[1]
	s.ok("checkpoint", map[string]any{"key": key, "title": "Config and errors", "summary": "TOML config, typed errors, exit codes"})

	s.ok("new_graph", map[string]any{"space": "backups", "name": "restore"})
	list := s.ok("spaces", nil)
	if strings.Count(strings.ToLower(list), "backups") != 1 || !strings.Contains(list, "pgbak") || !strings.Contains(list, "restore") {
		t.Fatalf("spaces:\n%s", list)
	}
}

// Claude Desktop is told to start graphs itself. Claude Code isn't, because
// its hooks already save every session: doing both would make two graphs.
func TestInstructionsDependOnTheClient(t *testing.T) {
	initialize := func(client string) string {
		srv := mcp.Server{Version: "test", InstructionsFor: InstructionsFor}
		in := fmt.Sprintf(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"clientInfo":{"name":%q}}}`, client) + "\n"
		var out strings.Builder
		if err := srv.Serve(strings.NewReader(in), &out); err != nil {
			t.Fatal(err)
		}
		var resp struct {
			Result struct {
				Instructions string `json:"instructions"`
			} `json:"result"`
		}
		_ = json.Unmarshal([]byte(out.String()), &resp)
		return resp.Result.Instructions
	}
	desktop, code := initialize("claude-ai"), initialize("claude-code")
	if !strings.Contains(desktop, "without asking first") || strings.Contains(desktop, "hooks save") {
		t.Fatalf("desktop instructions:\n%s", desktop)
	}
	if !strings.Contains(code, "hooks save every session") || strings.Contains(code, "without asking first") {
		t.Fatalf("code instructions:\n%s", code)
	}
	for _, s := range []string{desktop, code} {
		if strings.Contains(s, "%!") || !strings.Contains(s, "Call checkpoint when") {
			t.Fatalf("instructions didn't format:\n%s", s)
		}
	}
}

// Explore in Claude Desktop: a chat tries an alternative from its own last
// node. alog opens a new chat on a new branch; both chats then save to their
// own branch, each reading only its own line, and the chosen direction stays.
func TestDesktopExplore(t *testing.T) {
	s := newSession(t)
	text := s.ok("new_graph", map[string]any{"space": "Startup ideas", "name": "pricing"})
	k1 := keyRe.FindStringSubmatch(text)[1]
	s.ok("checkpoint", map[string]any{"key": k1, "title": "Freemium", "summary": "marker-A free tier"})
	text = s.ok("checkpoint", map[string]any{"key": k1, "title": "Seats", "summary": "marker-B per seat"})
	b := nodeRe.FindStringSubmatch(text)[1]

	// Only from nodes this chat has seen.
	if text, failed := s.call("explore", map[string]any{"key": k1, "node": "n00000000"}); !failed || !strings.Contains(text, "context") {
		t.Fatalf("explore from an unseen node: %s", text)
	}
	text = s.ok("explore", map[string]any{"key": k1, "node": b, "name": "agency pricing"})
	if len(s.opened) != 1 || !strings.Contains(text, "agency pricing") {
		t.Fatalf("explore: %s", text)
	}
	u, _ := url.Parse(s.opened[0])
	seed := u.Query().Get("q")
	kx := keyRe.FindStringSubmatch(seed)[1]
	if strings.Contains(text, kx) {
		t.Fatal("the new chat's key leaked to this chat")
	}
	if !strings.Contains(seed, "marker-B") {
		t.Fatalf("seed:\n%s", seed)
	}

	// Both save, in either order, each on its own branch.
	s.ok("checkpoint", map[string]any{"key": kx, "title": "Agencies", "summary": "marker-X agencies"})
	s.ok("checkpoint", map[string]any{"key": k1, "title": "Teams", "summary": "marker-C teams"})
	s.ok("decide", map[string]any{"key": kx, "decision": "Bill agencies per client", "why": "marker-X2"})
	s.ok("checkpoint", map[string]any{"key": k1, "title": "Annual", "summary": "marker-D annual"})

	c1 := s.ok("context", map[string]any{"key": k1})
	cx := s.ok("context", map[string]any{"key": kx})
	for _, m := range []string{"marker-A", "marker-B", "marker-C", "marker-D"} {
		if !strings.Contains(c1, m) {
			t.Fatalf("main's context lacks %s", m)
		}
	}
	if strings.Contains(c1, "marker-X") {
		t.Fatal("main's context holds the alternative")
	}
	for _, m := range []string{"marker-A", "marker-B", "marker-X", "marker-X2"} {
		if !strings.Contains(cx, m) {
			t.Fatalf("the alternative's context lacks %s", m)
		}
	}
	if strings.Contains(cx, "marker-C") || strings.Contains(cx, "marker-D") {
		t.Fatal("the alternative's context holds main's later nodes")
	}

	// Parked, the alternative's chat is told so, and saves nothing.
	sp, g, _, err := brain.FindKey(s.home, kx)
	if err != nil {
		t.Fatal(err)
	}
	xb, ok, err := sp.ChatBranch(g.ID, kx)
	if err != nil || !ok {
		t.Fatal(err)
	}
	if _, err := sp.ParkBranch(g.ID, xb.ID, ""); err != nil {
		t.Fatal(err)
	}
	if text, failed := s.call("checkpoint", map[string]any{"key": kx, "title": "x", "summary": "x"}); !failed || !strings.Contains(text, "parked") {
		t.Fatalf("a parked branch's chat: %s", text)
	}
	s.ok("checkpoint", map[string]any{"key": k1, "title": "Still main", "summary": "marker-E"})

	// open_graph still opens the chosen direction: main's head.
	s.ok("open_graph", map[string]any{"space": "Startup ideas", "graph": "pricing"})
	u, _ = url.Parse(s.opened[1])
	if q := u.Query().Get("q"); !strings.Contains(q, "marker-D") || strings.Contains(q, "marker-X") {
		t.Fatalf("open_graph seed:\n%s", q)
	}
}
