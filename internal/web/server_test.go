package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"alog/internal/engine"
	"alog/internal/event"
)

func setup(t *testing.T) (http.Handler, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	eng, err := engine.Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	send := func(kind event.Kind, payload any) {
		raw, _ := json.Marshal(payload)
		if err := eng.Handle(event.Event{Agent: "claude-code", Session: "s1", Kind: kind, Payload: raw}); err != nil {
			t.Fatal(err)
		}
	}
	send(event.Prompt, event.PromptPayload{Text: "make it <b>two</b>"})
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	send(event.Decision, event.DecisionPayload{What: "Rename to two", Why: "clearer"})
	send(event.TurnEnd, nil)

	s := &Server{Eng: eng}
	ln, err := s.Listen(0)
	if err != nil {
		t.Fatal(err)
	}
	ln.Close() // only the port is needed, for the Host check
	return s.Handler(), "127.0.0.1:" + s.port
}

func get(t *testing.T, h http.Handler, host, path string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = host
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var body map[string]any
	if strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
	}
	return rec, body
}

func TestAPI(t *testing.T) {
	h, host := setup(t)

	rec, body := get(t, h, host, "/api/log")
	if rec.Code != 200 || len(body["items"].([]any)) != 2 {
		t.Fatalf("log: %d %v", rec.Code, body)
	}
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Error("missing CSP")
	}

	rec, body = get(t, h, host, "/api/show/1")
	turn, _ := body["turn"].(map[string]any)
	if rec.Code != 200 || turn["record"].(map[string]any)["prompt"] != "make it <b>two</b>" || !strings.Contains(body["patch"].(string), "+two") {
		t.Errorf("show: %d %v", rec.Code, body)
	}
	if rec, _ := get(t, h, host, "/api/show/nope"); rec.Code != 404 {
		t.Errorf("unknown ref: %d", rec.Code)
	}

	rec, _ = get(t, h, host, "/api/patch/1")
	if rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), "diff --git a/app.go b/app.go") ||
		!strings.Contains(rec.Header().Get("Content-Disposition"), `attachment; filename="alog-`) {
		t.Errorf("patch: %d %q %q", rec.Code, rec.Header().Get("Content-Disposition"), rec.Body.String())
	}
	if rec, _ := get(t, h, host, "/api/patch/nope"); rec.Code != 404 {
		t.Errorf("unknown patch ref: %d", rec.Code)
	}

	_, body = get(t, h, host, "/api/search?q=rename")
	if hits := body["hits"].([]any); len(hits) != 1 {
		t.Errorf("search: %v", body)
	}
	_, body = get(t, h, host, "/api/search?q=")
	if hits := body["hits"].([]any); len(hits) != 0 {
		t.Errorf("empty search: %v", body)
	}

	_, body = get(t, h, host, "/api/why?spec=app.go:1")
	origins := body["origins"].([]any)
	if len(origins) != 1 || origins[0].(map[string]any)["record"].(map[string]any)["kind"] != "turn" {
		t.Errorf("why: %v", body)
	}
	if _, body = get(t, h, host, "/api/why?spec=app.go"); len(body["history"].([]any)) != 2 {
		t.Errorf("why file history: %v", body)
	}
	for _, bad := range []string{"../../etc/passwd:1", "/etc/passwd:1", ""} {
		if rec, _ := get(t, h, host, "/api/why?spec="+bad); rec.Code != 400 {
			t.Errorf("why %q: %d, want 400", bad, rec.Code)
		}
	}

	rec, _ = get(t, h, host, "/")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "app.js") {
		t.Errorf("index: %d", rec.Code)
	}
	for _, js := range []string{"/app.js", "/md.js", "/theme.js"} {
		rec, _ := get(t, h, host, js)
		if body := rec.Body.String(); rec.Code != 200 || strings.Contains(body, "innerHTML") || strings.Contains(body, "insertAdjacentHTML") || strings.Contains(body, "outerHTML") {
			t.Errorf("%s: %d (and it must never inject HTML strings)", js, rec.Code)
		}
	}
}

func TestGuard(t *testing.T) {
	h, host := setup(t)
	for _, bad := range []string{"evil.example:80", "127.0.0.1:1", "attacker.com"} {
		if rec, _ := get(t, h, bad, "/api/log"); rec.Code != http.StatusForbidden {
			t.Errorf("host %q: %d, want 403", bad, rec.Code)
		}
	}
	if rec, _ := get(t, h, strings.Replace(host, "127.0.0.1", "localhost", 1), "/api/log"); rec.Code != 200 {
		t.Errorf("localhost: %d", rec.Code)
	}
	// The timeline stays read-only: a POST without the token is refused, and
	// with it there's still no route that writes.
	req := httptest.NewRequest(http.MethodPost, "/api/log", nil)
	req.Host = host
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("POST: %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodDelete, "/api/log", nil)
	req.Host = host
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("DELETE: %d", rec.Code)
	}
}

// TestMarkdownJS runs the Node tests of the page's Markdown parser.
func TestMarkdownJS(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	if out, err := exec.Command(node, "--test", "md.test.js").CombinedOutput(); err != nil {
		t.Fatalf("md.test.js: %v\n%s", err, out)
	}
}
