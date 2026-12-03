package brainmcp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"alog/internal/mcp"
)

// session drives the server like an MCP client: one call at a time.
type session struct {
	t      *testing.T
	srv    mcp.Server
	opened []string
}

func newSession(t *testing.T) *session {
	s := &session{t: t}
	s.srv = mcp.Server{Version: "test", Instructions: Instructions, Tools: Tools(t.TempDir(), func(u string) error {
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
	if got := strings.Join(names, " "); got != "spaces new_graph open_graph context checkpoint decide branch_from" {
		t.Fatalf("tools = %s", got)
	}
}
