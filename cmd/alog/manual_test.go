package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"alog/internal/brain"
	"alog/internal/capture"
	"alog/internal/config"
	"alog/internal/engine"
	"alog/internal/mcp"
)

// End to end, manual mode: Claude Code's hook payloads go through cmdHook as
// Claude Code sends them, and Claude's tool calls go through the MCP server
// as JSON-RPC, introduced as the real client.

func manualHome(t *testing.T, mode string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("ALOG_HOME", home)
	if err := config.SetMode(home, mode); err != nil {
		t.Fatal(err)
	}
	return home
}

// hook runs `alog hook claude-code` with payload on stdin and returns stdout.
func hook(t *testing.T, payload map[string]any) string {
	t.Helper()
	raw, _ := json.Marshal(payload)
	f := filepath.Join(t.TempDir(), "in.json")
	if err := os.WriteFile(f, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	in, _ := os.Open(f)
	defer in.Close()
	old := os.Stdin
	os.Stdin = in
	defer func() { os.Stdin = old }()
	return captureStdout(t, func() {
		if err := cmdHook([]string{"claude-code", "--strict"}); err != nil {
			t.Fatalf("hook %v: %v", payload["hook_event_name"], err)
		}
	})
}

// seedFolder makes a folder's decision graph, as its first checkpoint would,
// so that sessions starting there get their key at once.
func seedFolder(t *testing.T, home, folder string) {
	t.Helper()
	if _, _, err := capture.FolderGraph(home, folder); err != nil {
		t.Fatal(err)
	}
}

// sessionStart runs the SessionStart hook and returns the context Claude Code
// adds to the session.
func sessionStart(t *testing.T, session, cwd, source string) string {
	t.Helper()
	out := hook(t, map[string]any{"hook_event_name": "SessionStart", "session_id": session, "cwd": cwd, "source": source})
	var res struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.HookSpecificOutput.HookEventName != "SessionStart" {
		t.Fatalf("SessionStart output %q: %v", out, err)
	}
	return res.HookSpecificOutput.AdditionalContext
}

var (
	ctxKeyRe   = regexp.MustCompile("alog key is `(ak[0-9a-f]+)`")
	newKeyRe   = regexp.MustCompile("key is `(ak[0-9a-f]+)`")
	savedRe    = regexp.MustCompile(`[Ss]aved (?:the first )?point (n[0-9a-f]{8})`)
	decisionRe = func(topic string) *regexp.Regexp {
		return regexp.MustCompile("`(d[0-9a-f]{8})` \\*\\*" + regexp.QuoteMeta(topic) + ":\\*\\*")
	}
)

// client is Claude talking to alog's MCP server.
type client struct {
	t    *testing.T
	srv  mcp.Server
	name string
}

// rpc sends initialize, then one request, and returns the request's result.
func (c client) rpc(method string, params any) map[string]any {
	c.t.Helper()
	p, _ := json.Marshal(params)
	in := fmt.Sprintf(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-03-26","clientInfo":{"name":%q,"version":"1"}}}`, c.name) + "\n" +
		fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q,"params":%s}`, method, p) + "\n"
	var out strings.Builder
	if err := c.srv.Serve(strings.NewReader(in), &out); err != nil {
		c.t.Fatal(err)
	}
	sc := bufio.NewScanner(strings.NewReader(out.String()))
	sc.Buffer(nil, 4<<20)
	var resps []map[string]any
	for sc.Scan() {
		var m map[string]any
		_ = json.Unmarshal(sc.Bytes(), &m)
		resps = append(resps, m)
	}
	if method == "initialize" {
		return resps[0]["result"].(map[string]any)
	}
	res, ok := resps[len(resps)-1]["result"].(map[string]any)
	if !ok {
		c.t.Fatalf("%s: %v", method, resps[len(resps)-1])
	}
	return res
}

func (c client) instructions() string {
	return c.rpc("initialize", map[string]any{})["instructions"].(string)
}

func (c client) tools() map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, x := range c.rpc("tools/list", map[string]any{})["tools"].([]any) {
		m := x.(map[string]any)
		out[m["name"].(string)] = m
	}
	return out
}

// call runs a tool and returns its text and whether it failed.
func (c client) call(tool string, args map[string]any) (string, bool) {
	c.t.Helper()
	res := c.rpc("tools/call", map[string]any{"name": tool, "arguments": args})
	return res["content"].([]any)[0].(map[string]any)["text"].(string), res["isError"] == true
}

func (c client) ok(tool string, args map[string]any) string {
	c.t.Helper()
	text, failed := c.call(tool, args)
	if failed {
		c.t.Fatalf("%s failed: %s", tool, text)
	}
	return text
}

func (c client) fails(tool string, args map[string]any, want string) string {
	c.t.Helper()
	text, failed := c.call(tool, args)
	if !failed || !strings.Contains(text, want) {
		c.t.Fatalf("%s: want a failure with %q, got (failed %v) %s", tool, want, failed, text)
	}
	return text
}

// saved is the id of the point a checkpoint saved.
func saved(t *testing.T, text string) string {
	t.Helper()
	m := savedRe.FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("no point saved: %s", text)
	}
	return m[1]
}

func decisionID(t *testing.T, context, topic string) string {
	t.Helper()
	m := decisionRe(topic).FindStringSubmatch(context)
	if m == nil {
		t.Fatalf("no decision %q in context:\n%s", topic, context)
	}
	return m[1]
}

func addDecision(topic, choice string) map[string]any {
	return map[string]any{"topic": topic, "choice": choice}
}

// chatOf is the chat's branch and tip, and the graph's head and selected
// branch.
func chatOf(t *testing.T, home, key string) (branch, tip, head, selected string) {
	t.Helper()
	s, g, c, err := brain.FindKey(home, key)
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := s.ChatBranch(g.ID, key)
	if err != nil {
		t.Fatal(err)
	}
	info, err := s.Branches(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range info.Branches {
		if x.Status == brain.Selected {
			selected = x.ID
		}
	}
	return b.ID, c.Tip, g.Head, selected
}

// Claude Code in a terminal, in a folder: the session gets its key at start,
// turns aren't saved, checkpoints are, an alternative the user asks for moves
// the chat onto a new branch, and its next checkpoint lands there. A resumed session
// keeps its key; a new one starts on the original direction, and both
// directions stay usable on their own.
func TestManualClaudeCodeTerminal(t *testing.T) {
	home := manualHome(t, config.ModeManual)
	folder := filepath.Join(t.TempDir(), "freelancer-saas")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}

	seedFolder(t, home, folder)
	start := sessionStart(t, "s1", folder, "startup")
	m := ctxKeyRe.FindStringSubmatch(start)
	if m == nil || !strings.Contains(start, `"Decisions" in space "freelancer-saas"`) || !strings.Contains(start, "This graph is new") {
		t.Fatalf("session start context:\n%s", start)
	}
	key := m[1]

	// An ordinary turn: nothing captured, nothing distilled, nothing saved.
	// The prompt only gets the reminder to offer a checkpoint.
	var remind struct {
		HookSpecificOutput struct{ HookEventName, AdditionalContext string }
	}
	out := hook(t, map[string]any{"hook_event_name": "UserPromptSubmit", "session_id": "s1", "cwd": folder, "prompt": "Let's pick the audience and the price"})
	if err := json.Unmarshal([]byte(out), &remind); err != nil || remind.HookSpecificOutput.HookEventName != "UserPromptSubmit" ||
		!strings.Contains(remind.HookSpecificOutput.AdditionalContext, `options "Checkpoint" and "Skip"`) {
		t.Fatalf("prompt hook printed %q", out)
	}
	hook(t, map[string]any{"hook_event_name": "Stop", "session_id": "s1", "cwd": folder, "last_assistant_message": strings.Repeat("Solo freelancers at $15 a month. ", 40)})
	if entries, _ := os.ReadDir(filepath.Join(home, "capture")); len(entries) != 0 {
		t.Fatalf("manual mode queued turns: %v", entries)
	}
	s, g, _, _ := brain.FindKey(home, key)
	if nodes, _ := s.Nodes(g.ID); len(nodes) != 0 {
		t.Fatalf("a turn was saved: %d nodes", len(nodes))
	}

	c := client{t: t, srv: mcpServer(home, folder, config.ModeManual), name: "claude-code"}
	ins := c.instructions()
	for _, want := range []string{"AskUserQuestion", `question "alog: save a checkpoint?"`, `header "alog"`, `"Checkpoint"`, `"Skip"`, "Always offer a checkpoint", "manual mode", `"alternative"`, "Never infer it", "is just a change"} {
		if !strings.Contains(ins, want) {
			t.Errorf("Claude Code instructions lack %q", want)
		}
	}
	tools := c.tools()
	if tools["decide"] != nil || tools["log_decision"] != nil {
		t.Fatal("manual mode offers decide or log_decision")
	}
	if props := tools["checkpoint"]["inputSchema"].(map[string]any)["properties"].(map[string]any); props["add"] == nil || props["intent"] == nil || props["open_questions"] != nil {
		t.Fatalf("checkpoint schema: %v", props)
	}

	// CP1, then additions: a child.
	text := c.ok("checkpoint", map[string]any{"key": key, "title": "Audience and price", "add": []any{
		addDecision("Audience", "solo freelancers"), addDecision("Price", "$15/month"),
	}, "add_questions": []string{"Usage-based trial?"}})
	p1 := saved(t, text)
	if !strings.Contains(text, "first point") || !strings.Contains(text, "Audience = d") {
		t.Fatalf("first: %s", text)
	}
	p2 := saved(t, c.ok("checkpoint", map[string]any{"key": key, "base": p1, "title": "Free plan", "add": []any{addDecision("Free plan", "2 clients")}}))

	// $15 → $29 (set in CP1): a copy of CP1 merging CP2, on the same branch.
	ctx := c.ok("context", map[string]any{"key": key})
	text = c.ok("checkpoint", map[string]any{"key": key, "base": p2, "title": "Price raised",
		"modify": []any{map[string]any{"id": decisionID(t, ctx, "Price"), "choice": "$29/month", "rejected": []string{"$15/month"}}}})
	p3 := saved(t, text)
	if !strings.Contains(text, "a copy of point "+p1+" with the change, merging point "+p2) {
		t.Fatalf("price change: %s", text)
	}
	main, _, head, selected := chatOf(t, home, key)
	if head != p3 || selected != main {
		t.Fatalf("head %s selected %s main %s", head, selected, main)
	}

	// Solo freelancers → agencies, kept as an alternative: a new branch at
	// the current point, the chat moves.
	ctx = c.ok("context", map[string]any{"key": key})
	text = c.ok("checkpoint", map[string]any{"key": key, "base": p3, "title": "Agencies", "intent": "alternative",
		"modify": []any{map[string]any{"id": decisionID(t, ctx, "Audience"), "choice": "small agencies (5-50)"}}})
	p4 := saved(t, text)
	for _, want := range []string{"As the user asked", `"Audience: small agencies (5-50)"`, "at point " + p3, "moved this chat onto it", "original line is unchanged", "base is " + p4} {
		if !strings.Contains(text, want) {
			t.Fatalf("alternative message lacks %q: %s", want, text)
		}
	}
	alt, tip, head, sel := chatOf(t, home, key)
	if alt == main || tip != p4 || head != p3 || sel != main {
		t.Fatalf("after the alternative: branch %s (main %s), tip %s, head %s, selected %s", alt, main, tip, head, sel)
	}

	// The same chat's next checkpoint lands on the new branch.
	p5 := saved(t, c.ok("checkpoint", map[string]any{"key": key, "base": p4, "title": "Seats", "add": []any{addDecision("Seats", "$12 per extra seat")}}))
	if b, tip, head, _ := chatOf(t, home, key); b != alt || tip != p5 || head != p3 {
		t.Fatalf("next checkpoint: branch %s tip %s head %s", b, tip, head)
	}
	ctx = c.ok("context", map[string]any{"key": key})
	if !strings.Contains(ctx, "**Current point:** "+p5) || !strings.Contains(ctx, "small agencies") || !strings.Contains(ctx, p3) {
		t.Fatalf("new branch context:\n%s", ctx)
	}

	// Resumed: same key, on the new branch.
	if again := sessionStart(t, "s1", folder, "resume"); !strings.Contains(again, "`"+key+"`") || !strings.Contains(again, "**Current point:** "+p5) {
		t.Fatalf("resume:\n%s", again)
	}

	// A new session: a new key on the original direction, which works on its
	// own and never sees the agency line (nor does that line see it).
	start2 := sessionStart(t, "s2", folder, "startup")
	key2 := ctxKeyRe.FindStringSubmatch(start2)[1]
	if key2 == key || !strings.Contains(start2, "**Current point:** "+p3) || strings.Contains(start2, "agencies") {
		t.Fatalf("second session:\n%s", start2)
	}
	p6 := saved(t, c.ok("checkpoint", map[string]any{"key": key2, "base": p3, "title": "Trial", "add": []any{addDecision("Trial", "14 days")}}))
	if b, _, head, _ := chatOf(t, home, key2); b != main || head != p6 {
		t.Fatalf("original direction: branch %s head %s", b, head)
	}
	if strings.Contains(c.ok("context", map[string]any{"key": key}), "Trial") {
		t.Fatal("the agency line sees the original direction's decision")
	}
	if _, tip, _, _ := chatOf(t, home, key); tip != p5 {
		t.Fatal("the agency line moved")
	}
}

// Claude Desktop's Code tab is Claude Code with a scratch folder when no
// folder was picked: no graph until the user confirms a checkpoint, which
// starts one in the Chats space. With a folder it works like the terminal.
func TestManualDesktopCodeTab(t *testing.T) {
	home := manualHome(t, config.ModeManual)
	scratch := filepath.Join(t.TempDir(), "scratch-workspaces", "x1")
	_ = os.MkdirAll(scratch, 0o755)
	start := sessionStart(t, "tab1", scratch, "startup")
	if ctxKeyRe.MatchString(start) || !strings.Contains(start, "no project folder") || !strings.Contains(start, "checkpoint with no key") {
		t.Fatalf("scratch session:\n%s", start)
	}
	if _, err := os.Stat(filepath.Join(home, "spaces")); err == nil {
		if spaces, _ := brain.ListSpaces(home); len(spaces) != 0 {
			t.Fatal("a scratch session made a space")
		}
	}
	c := client{t: t, srv: mcpServer(home, scratch, config.ModeManual), name: "claude-code"}
	// The first checkpoint has no key: it needs a graph name, then starts it.
	c.fails("checkpoint", map[string]any{"add": []any{addDecision("Audience", "solo freelancers")}}, "graph set to a short name")
	first := c.ok("checkpoint", map[string]any{"graph": "Pricing", "title": "Audience", "add": []any{addDecision("Audience", "solo freelancers")}})
	p1 := saved(t, first)
	key := ctxKeyRe.FindStringSubmatch(first)[1]
	if ks, kg, _, err := brain.FindKey(home, key); err != nil || ks.Info.Name != "Chats" || kg.Name != "Pricing" || kg.Head != p1 {
		t.Fatalf("keyless checkpoint: %v %q %+v\n%s", err, ks.Info.Name, kg, first)
	}
	ctx := c.ok("context", map[string]any{"key": key})
	text := c.ok("checkpoint", map[string]any{"key": key, "base": p1, "title": "Agencies", "intent": "alternative",
		"modify": []any{map[string]any{"id": decisionID(t, ctx, "Audience"), "choice": "agencies"}}})
	p2 := saved(t, text)
	if !strings.Contains(text, "As the user asked") {
		t.Fatalf("alternative: %s", text)
	}
	if _, tip, head, _ := chatOf(t, home, key); tip != p2 || head != p1 {
		t.Fatalf("tip %s head %s", tip, head)
	}
	saved(t, c.ok("checkpoint", map[string]any{"key": key, "base": p2, "title": "Seats", "add": []any{addDecision("Seats", "$12")}}))

	// A folder: the same graph for every session in it.
	folder := filepath.Join(t.TempDir(), "agency-crm")
	_ = os.MkdirAll(folder, 0o755)
	seedFolder(t, home, folder)
	a := ctxKeyRe.FindStringSubmatch(sessionStart(t, "tab2", folder, "startup"))[1]
	b := ctxKeyRe.FindStringSubmatch(sessionStart(t, "tab3", folder, "startup"))[1]
	_, ga, _, _ := brain.FindKey(home, a)
	_, gb, _, _ := brain.FindKey(home, b)
	if a == b || ga.ID != gb.ID {
		t.Fatalf("two sessions in one folder: keys %s %s, graphs %s %s", a, b, ga.ID, gb.ID)
	}
}

// Claude Desktop chat: no hooks. The instructions offer a checkpoint in
// words, a keyless chat starts a graph only when the user asks, and every
// way a checkpoint can go wrong saves nothing and says what to do.
func TestManualDesktopChat(t *testing.T) {
	home := manualHome(t, config.ModeManual)
	c := client{t: t, srv: mcpServer(home, t.TempDir(), config.ModeManual), name: "claude-ai"}
	ins := c.instructions()
	if !strings.Contains(ins, `"alog: Checkpoint · Skip"`) || !strings.Contains(ins, "Always offer a checkpoint") || strings.Contains(ins, "AskUserQuestion") || !strings.Contains(ins, "manual mode") {
		t.Fatalf("Desktop instructions:\n%s", ins)
	}
	if c.tools()["decide"] != nil {
		t.Fatal("decide offered in manual mode")
	}
	key := newKeyRe.FindStringSubmatch(c.ok("new_graph", map[string]any{"space": "Startup ideas", "name": "Freelancer SaaS"}))[1]

	c.fails("checkpoint", map[string]any{"key": key, "title": "Empty"}, "nothing to checkpoint")
	p1 := saved(t, c.ok("checkpoint", map[string]any{"key": key, "title": "Audience", "add": []any{addDecision("Audience", "solo freelancers"), addDecision("Price", "$15")}}))
	ctx := c.ok("context", map[string]any{"key": key})
	price := decisionID(t, ctx, "Price")

	// No change, repeated, or the same decision again: nothing saved.
	for _, args := range []map[string]any{
		{"key": key, "base": p1, "title": "Same"},
		{"key": key, "base": p1, "title": "Same", "add": []any{addDecision("price", "$15")}},
		{"key": key, "base": p1, "title": "Same", "modify": []any{map[string]any{"id": price, "choice": "$15"}}},
	} {
		if text := c.ok("checkpoint", args); !strings.Contains(text, "Nothing changed") || savedRe.MatchString(text) {
			t.Fatalf("no change: %s", text)
		}
	}
	// Invalid: an unknown id refuses everything.
	c.fails("checkpoint", map[string]any{"key": key, "base": p1, "title": "Bad",
		"add": []any{addDecision("Trial", "14 days")}, "remove": []string{"dffffffff"}}, "nothing saved")
	if strings.Contains(c.ok("context", map[string]any{"key": key}), "Trial") {
		t.Fatal("a refused checkpoint saved part of itself")
	}
	// Stale: against a point that's no longer current.
	p2 := saved(t, c.ok("checkpoint", map[string]any{"key": key, "base": p1, "title": "Trial", "add": []any{addDecision("Trial", "14 days")}}))
	c.fails("checkpoint", map[string]any{"key": key, "base": p1, "title": "Late", "add": []any{addDecision("Launch", "US")}}, "Call context")
	// The same save retried: nothing new.
	if text := c.ok("checkpoint", map[string]any{"key": key, "base": p1, "title": "Trial", "add": []any{addDecision("Trial", "14 days")}}); !strings.Contains(text, "Nothing changed") {
		t.Fatalf("retry: %s", text)
	}

	// "replace", from older clients, is a plain change; alternative starts
	// a branch for a small change.
	text := c.ok("checkpoint", map[string]any{"key": key, "base": p2, "title": "Agencies instead", "intent": "replace",
		"modify": []any{map[string]any{"id": decisionID(t, ctx, "Audience"), "choice": "agencies"}}})
	p3 := saved(t, text)
	if !strings.Contains(text, "a copy of point "+p1+" with the change, merging point "+p2) {
		t.Fatalf("replace: %s", text)
	}
	text = c.ok("checkpoint", map[string]any{"key": key, "base": p3, "title": "Agency pricing", "intent": "alternative", "branch_name": "agency pricing",
		"modify": []any{map[string]any{"id": price, "choice": "$49"}}})
	if !strings.Contains(text, "As the user asked") || !strings.Contains(text, `"agency pricing"`) {
		t.Fatalf("alternative: %s", text)
	}
	if _, _, head, _ := chatOf(t, home, key); head != p3 {
		t.Fatal("the alternative moved the head")
	}
	c.fails("checkpoint", map[string]any{"key": key, "base": saved(t, text), "title": "x", "intent": "fork", "add": []any{addDecision("Launch", "US")}}, "intent")
}

// Existing graphs: a chat on a graph from before branch records saves its
// first point on the head's line; a chat whose branch was parked or abandoned
// is refused, and nothing resumes it.
func TestManualExistingGraphsAndClosedBranches(t *testing.T) {
	home := manualHome(t, config.ModeManual)
	c := client{t: t, srv: mcpServer(home, t.TempDir(), config.ModeManual), name: "claude-ai"}

	s, err := brain.NewSpace(home, "Old ideas")
	if err != nil {
		t.Fatal(err)
	}
	g, _ := s.NewGraph("pricing", "")
	idea, _ := s.Add(g.ID, brain.Node{Title: "Seat pricing", Summary: "from auto mode"})
	legacy, _ := s.IssueKey(g.ID, idea.ID, "claude-ai")
	text := c.ok("checkpoint", map[string]any{"key": legacy, "title": "Audience", "add": []any{addDecision("Audience", "agencies")}})
	p1 := saved(t, text)
	if n, _ := s.Node(g.ID, p1); n.Parent != idea.ID {
		t.Fatalf("legacy chat's point under %s", n.Parent)
	}

	ctx := c.ok("context", map[string]any{"key": legacy})
	text = c.ok("checkpoint", map[string]any{"key": legacy, "base": p1, "title": "Enterprises", "intent": "alternative",
		"modify": []any{map[string]any{"id": decisionID(t, ctx, "Audience"), "choice": "enterprises"}}})
	p2 := saved(t, text)
	alt, _, _, _ := chatOf(t, home, legacy)
	for _, op := range []string{"parked", "abandoned"} {
		var err error
		if op == "parked" {
			_, err = s.ParkBranch(g.ID, alt, "later")
		} else {
			_, err = s.AbandonBranch(g.ID, alt, "no")
		}
		if err != nil {
			t.Fatal(err)
		}
		c.fails("checkpoint", map[string]any{"key": legacy, "base": p2, "title": "x", "add": []any{addDecision("Seats", "$12")}}, "is "+op)
		info, _ := s.Branches(g.ID)
		for _, b := range info.Branches {
			if b.ID == alt && (b.Status != op || b.Tip != p2) {
				t.Fatalf("branch after a refused save: %+v", b)
			}
		}
	}
	c.fails("checkpoint", map[string]any{"key": "akffffffffffffffff", "title": "x"}, "doesn't know this chat key")
}

// A project: code snapshots go on as before, no decisions are distilled from
// turns, and the decision graph lives outside the project's code graphs, so
// git branches never touch it.
func TestManualProjectKeepsSnapshots(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	home := manualHome(t, config.ModeManual)
	dir := filepath.Join(t.TempDir(), "crm")
	_ = os.MkdirAll(dir, 0o755)
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	_ = os.WriteFile(filepath.Join(dir, "app.go"), []byte("a\n"), 0o644)
	git("init", "-q", "-b", "main")
	git("add", ".")
	git("commit", "-qm", "init")
	eng, err := engine.Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	configure(eng)
	if eng.OnTurnEnd != nil {
		t.Fatal("manual mode distills decisions from turns")
	}

	seedFolder(t, home, dir)
	start := sessionStart(t, "p1", dir, "startup")
	key := ctxKeyRe.FindStringSubmatch(start)[1]
	ds, dg, _, _ := brain.FindKey(home, key)
	if dg.Branch != "" || strings.HasPrefix(ds.Dir, dir) {
		t.Fatalf("decision graph in the project's code space: %s %+v", ds.Dir, dg)
	}

	turn := func(session, content string) {
		hook(t, map[string]any{"hook_event_name": "UserPromptSubmit", "session_id": session, "cwd": dir, "prompt": "change it"})
		_ = os.WriteFile(filepath.Join(dir, "app.go"), []byte(content), 0o644)
		hook(t, map[string]any{"hook_event_name": "Stop", "session_id": session, "cwd": dir, "last_assistant_message": "changed"})
	}
	turn("p1", "b\n")
	sessions, _ := eng.Store.Sessions()
	if len(sessions) != 1 || sessions[0].Turn != 1 {
		t.Fatalf("code turn not recorded: %+v", sessions)
	}
	code, _ := brain.OpenRepoSpace(dir)
	gs, _ := code.Graphs()
	for _, g := range gs {
		if g.Name == "Decisions" {
			t.Fatal("a decision graph in the code space")
		}
	}

	c := client{t: t, srv: mcpServer(home, dir, config.ModeManual), name: "claude-code"}
	if c.tools()["log_decision"] != nil {
		t.Fatal("log_decision offered in manual mode")
	}
	p1 := saved(t, c.ok("checkpoint", map[string]any{"key": key, "title": "CRM", "add": []any{addDecision("Audience", "agencies")}}))

	// A git feature branch and a turn on it: the decision graph is untouched.
	git("checkout", "-qb", "feature/import")
	turn("p1", "c\n")
	if _, tip, head, _ := chatOf(t, home, key); tip != p1 || head != p1 {
		t.Fatalf("a git branch moved the decision graph: tip %s head %s", tip, head)
	}
	if nodes, _ := ds.Nodes(dg.ID); len(nodes) != 1 {
		t.Fatalf("decision graph has %d nodes", len(nodes))
	}
}

// Auto mode is as before: decide and the summary checkpoint are offered, a
// session start prints nothing, and turns are queued for capture.
func TestAutoModeUnchanged(t *testing.T) {
	home := manualHome(t, config.ModeAuto)
	folder := filepath.Join(t.TempDir(), "notes")
	_ = os.MkdirAll(folder, 0o755)
	if out := hook(t, map[string]any{"hook_event_name": "SessionStart", "session_id": "a1", "cwd": folder, "source": "startup"}); out != "" {
		t.Fatalf("auto SessionStart printed %q", out)
	}
	c := client{t: t, srv: mcpServer(home, folder, config.ModeAuto), name: "claude-code"}
	tools := c.tools()
	if tools["decide"] == nil || tools["checkpoint"]["inputSchema"].(map[string]any)["properties"].(map[string]any)["summary"] == nil {
		t.Fatal("auto tools changed")
	}
	if strings.Contains(c.instructions(), "manual mode") {
		t.Fatal("auto instructions mention manual mode")
	}
}

// Two Claude Code sessions in one folder, end to end: the one that saves
// second is told another session saved first, gets the latest context, and
// nothing of its change is saved until it sends it against the latest point.
func TestManualTwoSessionsCatchUp(t *testing.T) {
	home := manualHome(t, config.ModeManual)
	folder := filepath.Join(t.TempDir(), "freelancer-saas")
	_ = os.MkdirAll(folder, 0o755)
	seedFolder(t, home, folder)
	k1 := ctxKeyRe.FindStringSubmatch(sessionStart(t, "s1", folder, "startup"))[1]
	k2 := ctxKeyRe.FindStringSubmatch(sessionStart(t, "s2", folder, "startup"))[1]
	c := client{t: t, srv: mcpServer(home, folder, config.ModeManual), name: "claude-code"}

	p1 := saved(t, c.ok("checkpoint", map[string]any{"key": k1, "title": "Audience", "add": []any{addDecision("Audience", "solo freelancers"), addDecision("Price", "$15")}}))
	late := map[string]any{"key": k2, "title": "Pricing", "add": []any{addDecision("Price", "$19")}}
	text := c.fails("checkpoint", late, "another session saved first")
	if !strings.Contains(text, "**Current point:** "+p1) || !strings.Contains(text, "base "+p1) || !strings.Contains(text, "$15") {
		t.Fatalf("catch-up response:\n%s", text)
	}
	// The same call again: refused (Price is already decided), nothing saved.
	c.fails("checkpoint", late, "nothing saved")
	// A change sent against the old start: stale.
	c.fails("checkpoint", map[string]any{"key": k2, "title": "x", "add": []any{addDecision("Trial", "none")}}, "Call context")
	// Against the latest point: Price exists, so it's a change, made by id.
	ctx := c.ok("context", map[string]any{"key": k2})
	p2 := saved(t, c.ok("checkpoint", map[string]any{"key": k2, "base": p1, "title": "Pricing",
		"modify": []any{map[string]any{"id": decisionID(t, ctx, "Price"), "choice": "$19"}}}))

	// Session 1, now behind a replacement, can't bring $15 back.
	text = c.fails("checkpoint", map[string]any{"key": k1, "base": p1, "title": "Trial", "add": []any{addDecision("Trial", "14 days")}}, "another session saved first")
	if !strings.Contains(text, "**Current point:** "+p2) || strings.Contains(text, "**Price:** $15") {
		t.Fatalf("catch-up after a replacement:\n%s", text)
	}
	p3 := saved(t, c.ok("checkpoint", map[string]any{"key": k1, "base": p2, "title": "Trial", "add": []any{addDecision("Trial", "14 days")}}))
	s, g, _, _ := brain.FindKey(home, k1)
	n, _ := s.Node(g.ID, p3)
	var got []string
	for _, d := range n.Decisions {
		got = append(got, d.Topic+"="+d.Choice)
	}
	if strings.Join(got, ", ") != "Audience=solo freelancers, Price=$19, Trial=14 days" {
		t.Fatalf("final point: %v", got)
	}
	if nodes, _ := s.Nodes(g.ID); len(nodes) != 3 {
		t.Fatalf("%d points, want 3", len(nodes))
	}
}

// A side topic and options over MCP, as Claude Desktop would send them: the
// aside and the options stand beside the point, the context lists the
// options with ids, and a pick moves the chat onto the chosen one.
func TestManualAsideAndOptions(t *testing.T) {
	home := manualHome(t, config.ModeManual)
	c := client{t: t, srv: mcpServer(home, t.TempDir(), config.ModeManual), name: "claude-ai"}
	if ins := c.instructions(); !strings.Contains(ins, `intent "aside"`) || !strings.Contains(ins, "send pick with its id") {
		t.Fatalf("instructions lack asides or options:\n%s", ins)
	}
	key := newKeyRe.FindStringSubmatch(c.ok("new_graph", map[string]any{"space": "Platform", "name": "multi-tenant"}))[1]
	p1 := saved(t, c.ok("checkpoint", map[string]any{"key": key, "title": "Tenancy", "add": []any{addDecision("Tenancy", "database per tenant")}}))

	text := c.ok("checkpoint", map[string]any{"key": key, "base": p1, "intent": "aside", "title": "Vertical slicing", "summary": "Code organised by feature, not by layer."})
	if !strings.Contains(text, "side topic") || !strings.Contains(text, "base is still "+p1) {
		t.Fatalf("aside: %s", text)
	}

	text = c.ok("checkpoint", map[string]any{"key": key, "base": p1, "options": []any{
		map[string]any{"title": "Row-level security", "summary": "One database", "add": []any{addDecision("Isolation", "RLS")}},
		map[string]any{"title": "Schema per tenant", "summary": "Middle ground", "add": []any{addDecision("Isolation", "schemas")}},
	}})
	if !strings.Contains(text, "Saved 2 options beside point "+p1) {
		t.Fatalf("options: %s", text)
	}
	ctx := c.ok("context", map[string]any{"key": key})
	m := regexp.MustCompile("`(n[0-9a-f]{8})` \\*\\*Schema per tenant\\*\\*").FindStringSubmatch(ctx)
	if m == nil || !strings.Contains(ctx, "Vertical slicing") {
		t.Fatalf("context:\n%s", ctx)
	}
	text = c.ok("checkpoint", map[string]any{"key": key, "base": p1, "pick": m[1]})
	if !strings.Contains(text, "picked option "+m[1]) || !strings.Contains(text, "base is "+m[1]) {
		t.Fatalf("pick: %s", text)
	}
	if _, tip, head, _ := chatOf(t, home, key); tip != m[1] || head != m[1] {
		t.Fatalf("after the pick: tip %s head %s", tip, head)
	}
	c.fails("checkpoint", map[string]any{"key": key, "base": m[1], "intent": "aside", "title": "x"}, "summary")
}

// A Claude Code session in a folder makes nothing until the user's first
// checkpoint: that checkpoint names the folder and session alog gave at the
// start, makes the folder's graph, and gives the session its key, which a
// resume keeps. Later sessions get their key at the start.
func TestManualFolderGraphAtFirstCheckpoint(t *testing.T) {
	home := manualHome(t, config.ModeManual)
	folder := filepath.Join(t.TempDir(), "bind_tools_poc")
	_ = os.MkdirAll(folder, 0o755)

	start := sessionStart(t, "s1", folder, "startup")
	if ctxKeyRe.MatchString(start) || !strings.Contains(start, "has no decision graph yet") {
		t.Fatalf("session start:\n%s", start)
	}
	hook(t, map[string]any{"hook_event_name": "UserPromptSubmit", "session_id": "s1", "cwd": folder, "prompt": "what is bind_tools?"})
	hook(t, map[string]any{"hook_event_name": "Stop", "session_id": "s1", "cwd": folder, "last_assistant_message": "It binds tools."})
	if spaces, _ := brain.ListSpaces(home); len(spaces) != 0 {
		t.Fatalf("a session without a checkpoint made %d spaces", len(spaces))
	}
	m := regexp.MustCompile(`folder set to ("[^"]+") and session set to ("[^"]+")`).FindStringSubmatch(start)
	if m == nil {
		t.Fatalf("no folder and session to send:\n%s", start)
	}
	var dir, session string
	_ = json.Unmarshal([]byte(m[1]), &dir)
	_ = json.Unmarshal([]byte(m[2]), &session)

	c := client{t: t, srv: mcpServer(home, folder, config.ModeManual), name: "claude-code"}
	c.fails("checkpoint", map[string]any{"folder": dir, "session": "", "title": "Tools", "add": []any{addDecision("Tools", "bind_tools")}}, "isn't the one alog named")
	c.fails("checkpoint", map[string]any{"folder": filepath.Join(dir, "nope"), "session": session, "title": "Tools", "add": []any{addDecision("Tools", "bind_tools")}}, "isn't a folder")
	if spaces, _ := brain.ListSpaces(home); len(spaces) != 0 {
		t.Fatal("a refused first checkpoint made a space")
	}
	first := c.ok("checkpoint", map[string]any{"folder": dir, "session": session, "title": "Tools", "add": []any{addDecision("Tools", "bind_tools")}})
	p1 := saved(t, first)
	key := ctxKeyRe.FindStringSubmatch(first)[1]
	ks, kg, _, err := brain.FindKey(home, key)
	if err != nil || ks.Info.Name != "bind_tools_poc" || kg.Name != "Decisions" || kg.Head != p1 {
		t.Fatalf("first checkpoint: %v %q %+v\n%s", err, ks.Info.Name, kg, first)
	}
	if again := sessionStart(t, "s1", folder, "resume"); !strings.Contains(again, "`"+key+"`") || !strings.Contains(again, "**Current point:** "+p1) {
		t.Fatalf("resume:\n%s", again)
	}
	if s2 := sessionStart(t, "s2", folder, "startup"); !ctxKeyRe.MatchString(s2) || strings.Contains(s2, "`"+key+"`") {
		t.Fatalf("second session:\n%s", s2)
	}
}
