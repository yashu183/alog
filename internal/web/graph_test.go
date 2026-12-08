package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"alog/internal/brain"
)

// graphServer is a web view with no project: memory graphs only.
func graphServer(t *testing.T, suggest func(ctx context.Context, s *brain.Space, gid, nid string) ([]brain.Suggestion, error)) (*Server, http.Handler, string) {
	t.Helper()
	s := &Server{Home: t.TempDir(), Suggest: suggest}
	ln, err := s.Listen(0)
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	return s, s.Handler(), "127.0.0.1:" + s.port
}

type call struct {
	token, origin, ctype string
}

func send(t *testing.T, h http.Handler, host, path string, body any, c call) (int, map[string]any) {
	t.Helper()
	data, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(data))
	req.Host = host
	if c.ctype == "" {
		c.ctype = "application/json"
	}
	req.Header.Set("Content-Type", c.ctype)
	if c.token != "" {
		req.Header.Set("X-Alog-Token", c.token)
	}
	if c.origin != "" {
		req.Header.Set("Origin", c.origin)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestGraphWritesNeedTheToken(t *testing.T) {
	s, h, host := graphServer(t, nil)
	ok := call{token: s.token}
	for name, c := range map[string]call{
		"no token":     {},
		"wrong token":  {token: strings.Repeat("0", len(s.token))},
		"other origin": {token: s.token, origin: "http://evil.example"},
		"form post":    {token: s.token, ctype: "application/x-www-form-urlencoded"},
	} {
		if code, body := send(t, h, host, "/api/space", map[string]string{"name": "x"}, c); code != http.StatusForbidden {
			t.Errorf("%s: %d %v", name, code, body)
		}
	}
	// A foreign Host is refused before the token is even looked at.
	if code, _ := send(t, h, "evil.example", "/api/space", map[string]string{"name": "x"}, ok); code != http.StatusForbidden {
		t.Errorf("foreign host: %d", code)
	}
	if code, body := send(t, h, host, "/api/space", map[string]string{"name": "Startup ideas"}, call{token: s.token, origin: "http://" + host}); code != 200 || body["ref"] != "startup-ideas" {
		t.Fatalf("create space: %d %v", code, body)
	}
	// Unknown fields are refused, not ignored.
	if code, _ := send(t, h, host, "/api/space", map[string]string{"name": "y", "dir": "/tmp"}, ok); code != http.StatusBadRequest {
		t.Errorf("unknown field: %d", code)
	}

	// The session tells the page there's no timeline, and the timeline API says why.
	_, body := get(t, h, host, "/api/session")
	if body["token"] != s.token || body["timeline"] != false {
		t.Errorf("session: %v", body)
	}
	if rec, _ := get(t, h, host, "/api/log"); rec.Code != http.StatusNotFound {
		t.Errorf("log without a project: %d", rec.Code)
	}
	// Space references can't name paths. (The mux itself redirects a bare "..".)
	for _, bad := range []string{"..", "..%2F..%2Fetc", "repo", "Startup%20ideas"} {
		if rec, _ := get(t, h, host, "/api/graph/"+bad+"/x"); rec.Code != http.StatusNotFound && rec.Code != http.StatusTemporaryRedirect {
			t.Errorf("space %q: %d", bad, rec.Code)
		}
	}
	rec, _ := get(t, h, host, "/graph.js")
	if js := rec.Body.String(); rec.Code != 200 || strings.Contains(js, "innerHTML") || strings.Contains(js, "insertAdjacentHTML") || strings.Contains(js, "outerHTML") {
		t.Errorf("graph.js: %d (and it must never inject HTML strings)", rec.Code)
	}
}

// The user's example through the page: A → B → C, Continue from B, a chat
// writes D. What it remembers, the seed and Forget all follow the paths.
func TestGraphContinueEditForget(t *testing.T) {
	s, h, host := graphServer(t, nil)
	ok := call{token: s.token}
	sp, _ := brain.NewSpace(s.Home, "ideas")
	g, _ := sp.NewGraph("pricing", "")
	a, _ := sp.Add(g.ID, brain.Node{Title: "A", Summary: "marker-A"})
	b, _ := sp.Add(g.ID, brain.Node{Parent: a.ID, Title: "B", Summary: "marker-B"})
	c, _ := sp.Add(g.ID, brain.Node{Parent: b.ID, Title: "C", Summary: "marker-C"})
	base := "/api/node/ideas/" + g.ID + "/"

	_, body := get(t, h, host, "/api/spaces")
	spaces := body["spaces"].([]any)
	if len(spaces) != 1 || spaces[0].(map[string]any)["graphs"].([]any)[0].(map[string]any)["nodes"].(float64) != 3 {
		t.Fatalf("spaces: %v", body)
	}

	code, body := send(t, h, host, base+b.ID+"/continue", nil, ok)
	if code != 200 || body["prev_head"] != c.ID || body["head"] != b.ID || body["remembered"].(float64) != 2 {
		t.Fatalf("continue: %d %v", code, body)
	}
	seed := body["seed"].(string)
	if !strings.Contains(seed, "marker-B") || strings.Contains(seed, "marker-C") || !strings.Contains(seed, "ak") {
		t.Fatalf("seed:\n%s", seed)
	}
	link, _ := url.Parse(body["link"].(string))
	if link.Scheme != "claude" || link.Query().Get("q") != seed {
		t.Fatalf("link: %v", body["link"])
	}

	// The new chat writes D with the key from its seed.
	i := strings.Index(seed, "`ak")
	key := seed[i+1 : i+1+strings.Index(seed[i+1:], "`")]
	d, err := sp.AddAs(g.ID, key, brain.Node{Title: "D", Summary: "marker-D"})
	if err != nil || d.Parent != b.ID {
		t.Fatalf("chat writes D: %v %+v", err, d)
	}

	_, body = get(t, h, host, "/api/graph/ideas/"+g.ID)
	if body["graph"].(map[string]any)["head"] != d.ID || len(body["active"].([]any)) != 3 || len(body["nodes"].([]any)) != 4 {
		t.Fatalf("graph: %v", body)
	}
	// What C would remember, shown to the user, has C and not D.
	_, body = get(t, h, host, base+c.ID[:6])
	md := body["remembers"].(map[string]any)["markdown"].(string)
	if body["status"] != "inactive" || !strings.Contains(md, "marker-C") || strings.Contains(md, "marker-D") {
		t.Fatalf("node C: %v", body)
	}

	// Edit B: the old text is gone, and D's path fingerprint changes.
	_, before := get(t, h, host, base+d.ID)
	if code, body := send(t, h, host, base+b.ID+"/edit", map[string]any{"title": "B2", "summary": "marker-B2"}, ok); code != 200 || body["node"].(map[string]any)["title"] != "B2" {
		t.Fatalf("edit: %d %v", code, body)
	}
	_, after := get(t, h, host, base+d.ID)
	if before["remembers"].(map[string]any)["fingerprint"] == after["remembers"].(map[string]any)["fingerprint"] ||
		strings.Contains(after["remembers"].(map[string]any)["markdown"].(string), "marker-B\n") {
		t.Fatal("edit didn't change what D remembers")
	}

	// A note added from a page that saw an older head is refused.
	if code, _ := send(t, h, host, "/api/graph/ideas/"+g.ID+"/add", map[string]any{"kind": "note", "title": "late", "parent": c.ID}, ok); code != http.StatusConflict {
		t.Fatalf("stale add: %d", code)
	}
	if code, body := send(t, h, host, "/api/graph/ideas/"+g.ID+"/add", map[string]any{"kind": "decision", "parent": d.ID, "decision": map[string]any{"choice": "Seats", "rejected": []string{"flat"}}}, ok); code != 200 || body["node"].(map[string]any)["title"] != "Seats" {
		t.Fatalf("add decision: %d %v", code, body)
	}

	// Forget B: only with exactly the ids the user was shown.
	if code, _ := send(t, h, host, base+b.ID+"/forget", map[string]any{"ids": []string{b.ID, c.ID, d.ID}}, ok); code != http.StatusConflict {
		t.Fatalf("forget with an outdated list: %d", code)
	}
	_, body = get(t, h, host, base+b.ID)
	var ids []string
	for _, x := range body["subtree"].([]any) {
		ids = append(ids, x.(map[string]any)["id"].(string))
	}
	if code, body := send(t, h, host, base+b.ID+"/forget", map[string]any{"ids": ids}, ok); code != 200 || body["forgotten"].(float64) != 4 || body["head"] != a.ID {
		t.Fatalf("forget: %d %v", code, body)
	}
	if _, err := sp.ContextFor(g.ID, key); err == nil {
		t.Fatal("the chat at a forgotten node kept its key")
	}

	// Forget the graph: only with its name typed.
	if code, _ := send(t, h, host, "/api/graph/ideas/"+g.ID+"/forget", map[string]any{"name": "Pricing"}, ok); code != http.StatusBadRequest {
		t.Fatalf("forget graph with the wrong name: %d", code)
	}
	if code, _ := send(t, h, host, "/api/graph/ideas/"+g.ID+"/forget", map[string]any{"name": "pricing"}, ok); code != 200 {
		t.Fatalf("forget graph: %d", code)
	}
	if rec, _ := get(t, h, host, "/api/graph/ideas/"+g.ID); rec.Code != http.StatusNotFound {
		t.Fatalf("graph after forget: %d", rec.Code)
	}
}

func TestGraphSuggestions(t *testing.T) {
	fake := func(ctx context.Context, sp *brain.Space, gid, nid string) ([]brain.Suggestion, error) {
		return sp.Suggest(gid, nid, []brain.Suggestion{{Choice: brain.Choice{Choice: "Charge per seat"}, Evidence: "We chose seats.", Source: "model:fake"}})
	}
	s, h, host := graphServer(t, fake)
	ok := call{token: s.token}
	sp, _ := brain.NewSpace(s.Home, "ideas")
	g, _ := sp.NewGraph("pricing", "")
	a, _ := sp.Add(g.ID, brain.Node{Title: "A", Summary: "We chose seats."})
	b, _ := sp.Add(g.ID, brain.Node{Parent: a.ID, Title: "B", Summary: "marker-B"})

	code, body := send(t, h, host, "/api/node/ideas/"+g.ID+"/"+a.ID+"/suggest", nil, ok)
	if code != 200 || len(body["suggestions"].([]any)) != 1 {
		t.Fatalf("suggest: %d %v", code, body)
	}
	sid := body["suggestions"].([]any)[0].(map[string]any)["id"].(string)
	code, body = send(t, h, host, "/api/suggestion/ideas/"+g.ID+"/"+sid+"/confirm", map[string]any{"decision": map[string]any{"choice": "Charge per seat, bundles later"}}, ok)
	if code != 200 || body["node"].(map[string]any)["parent"] != b.ID || body["node"].(map[string]any)["title"] != "Charge per seat, bundles later" {
		t.Fatalf("confirm: %d %v", code, body)
	}
	if code, _ := send(t, h, host, "/api/suggestion/ideas/"+g.ID+"/"+sid+"/dismiss", nil, ok); code != http.StatusNotFound {
		t.Fatalf("dismiss a confirmed suggestion: %d", code)
	}

	// Without a suggester, the action says it's unavailable.
	s2, h2, host2 := graphServer(t, nil)
	sp2, _ := brain.NewSpace(s2.Home, "ideas")
	g2, _ := sp2.NewGraph("x", "")
	n2, _ := sp2.Add(g2.ID, brain.Node{Title: "A", Summary: "s"})
	if code, _ := send(t, h2, host2, "/api/node/ideas/"+g2.ID+"/"+n2.ID+"/suggest", nil, call{token: s2.token}); code != http.StatusNotImplemented {
		t.Fatalf("suggest without a model: %d", code)
	}
}

// Explore from here: a new live branch and a chat bound to it. The head and
// the chat already at the head stay; the new chat writes to its branch.
func TestGraphExplore(t *testing.T) {
	s, h, host := graphServer(t, nil)
	ok := call{token: s.token}
	sp, _ := brain.NewSpace(s.Home, "ideas")
	g, _ := sp.NewGraph("pricing", "")
	a, _ := sp.Add(g.ID, brain.Node{Title: "A", Summary: "marker-A"})
	b, _ := sp.Add(g.ID, brain.Node{Parent: a.ID, Title: "B", Summary: "marker-B"})
	k1, _ := sp.IssueKey(g.ID, b.ID, "test")
	base := "/api/node/ideas/" + g.ID + "/"

	code, body := send(t, h, host, base+b.ID+"/explore", map[string]string{"name": "agencies"}, ok)
	if code != 200 || body["head"] != b.ID || body["prev_head"] != b.ID || body["branch"].(map[string]any)["name"] != "agencies" {
		t.Fatalf("explore: %d %v", code, body)
	}
	if body["app"] != "desktop" || !strings.HasPrefix(body["link"].(string), "claude://claude.ai/new?q=") {
		t.Fatalf("a Desktop graph explores in Claude Desktop: %v", body["link"])
	}
	seed := body["seed"].(string)
	i := strings.Index(seed, "`ak")
	kx := seed[i+1 : i+1+strings.Index(seed[i+1:], "`")]
	x, err := sp.AddAs(g.ID, kx, brain.Node{Title: "X", Summary: "marker-X"})
	if err != nil || x.Parent != b.ID {
		t.Fatalf("the explored chat: %v", err)
	}
	m, err := sp.AddAs(g.ID, k1, brain.Node{Title: "M"})
	if err != nil || m.Parent != b.ID {
		t.Fatalf("the head's chat: %v", err)
	}
	_, body = get(t, h, host, "/api/graph/ideas/"+g.ID)
	if body["graph"].(map[string]any)["head"] != m.ID {
		t.Fatalf("head: %v", body["graph"])
	}
	lines := body["lines"].(map[string]any)
	if lines[x.ID] != "live" || lines[m.ID] != "selected" {
		t.Fatalf("lines: %v", lines)
	}
	// Unknown fields are refused, as everywhere.
	if code, _ := send(t, h, host, base+b.ID+"/explore", map[string]string{"dir": "x"}, ok); code != http.StatusBadRequest {
		t.Fatalf("unknown field: %d", code)
	}

	// A graph captured from Claude Code explores in a Claude Code session,
	// whose seed carries the new branch's key for the hooks.
	cg, _ := sp.NewGraph("captured", "")
	c, _ := sp.Add(cg.ID, brain.Node{Title: "C"})
	if _, err := sp.IssueKey(cg.ID, c.ID, "claude-code"); err != nil {
		t.Fatal(err)
	}
	code, body = send(t, h, host, "/api/node/ideas/"+cg.ID+"/"+c.ID+"/explore", map[string]string{}, ok)
	if code != 200 || body["app"] != "code" || !strings.HasPrefix(body["link"].(string), "claude://code/new?q=") ||
		!strings.Contains(body["seed"].(string), "alog's hooks record each of your turns") {
		t.Fatalf("captured explore: %d %v", code, body)
	}
}
