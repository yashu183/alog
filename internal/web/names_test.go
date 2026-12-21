package web

import (
	"net/http"
	"os/exec"
	"path/filepath"
	"testing"

	"alog/internal/engine"
)

// The Timeline's names live in alog's home: the project keeps its folder
// name, and an empty name goes back to the default.
func TestRenameProjectAndSession(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	eng, err := engine.Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Eng: eng, Home: t.TempDir()}
	ln, err := s.Listen(0)
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	h, host, ok := s.Handler(), "127.0.0.1:"+s.port, call{token: s.token}
	root := eng.Store.Root

	if code, _ := send(t, h, host, "/api/rename", map[string]any{"root": root, "name": "  My   app "}, call{}); code == 200 {
		t.Fatal("rename without the token")
	}
	if code, _ := send(t, h, host, "/api/rename", map[string]any{"root": "/etc", "name": "x"}, ok); code != http.StatusNotFound {
		t.Fatalf("rename a folder that isn't a project: %d", code)
	}
	if code, body := send(t, h, host, "/api/rename", map[string]any{"root": root, "name": "  My   app "}, ok); code != 200 {
		t.Fatalf("rename the project: %d %v", code, body)
	}
	if code, body := send(t, h, host, "/api/rename", map[string]any{"root": root, "session": "s1", "name": "Login work"}, ok); code != 200 {
		t.Fatalf("rename a session: %d %v", code, body)
	}
	_, body := get(t, h, host, "/api/log")
	if body["name"] != "My app" {
		t.Fatalf("project name: %v", body["name"])
	}
	if ss, _ := body["sessions"].(map[string]any); ss["s1"] != "Login work" {
		t.Fatalf("session names: %v", body["sessions"])
	}
	_, body = get(t, h, host, "/api/projects")
	p := body["projects"].([]any)[0].(map[string]any)
	if p["name"] != "My app" || p["folder"] != filepath.Base(root) {
		t.Fatalf("projects: %v", p)
	}
	// Empty names go back to the defaults.
	send(t, h, host, "/api/rename", map[string]any{"root": root, "name": ""}, ok)
	send(t, h, host, "/api/rename", map[string]any{"root": root, "session": "s1", "name": ""}, ok)
	_, body = get(t, h, host, "/api/log")
	if body["name"] != filepath.Base(root) || body["sessions"] != nil {
		t.Fatalf("after reset: %v %v", body["name"], body["sessions"])
	}
}
