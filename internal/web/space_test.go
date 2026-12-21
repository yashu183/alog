package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"alog/internal/brain"
	"alog/internal/engine"
)

func TestDeleteSpace(t *testing.T) {
	s, h, host := graphServer(t)
	ok := call{token: s.token}
	sp, err := brain.NewSpace(s.Home, "SaaS from scratch")
	if err != nil {
		t.Fatal(err)
	}
	g, _ := sp.NewGraph("Scheduling SaaS", "")
	n, err := sp.Add(g.ID, brain.Node{Title: "Plan", Summary: "booking"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sp.IssueKey(g.ID, n.ID, "test"); err != nil {
		t.Fatal(err)
	}
	empty, _ := brain.NewSpace(s.Home, "Startup ideas")
	ref := filepath.Base(sp.Dir)

	// No token, or the wrong name: nothing happens.
	if code, _ := send(t, h, host, "/api/space/"+ref+"/forget", map[string]any{"name": "SaaS from scratch"}, call{}); code != http.StatusForbidden {
		t.Fatalf("without the token: %d", code)
	}
	if code, _ := send(t, h, host, "/api/space/"+ref+"/forget", map[string]any{"name": "saas"}, ok); code != http.StatusBadRequest {
		t.Fatalf("wrong name: %d", code)
	}
	if _, err := os.Stat(sp.Dir); err != nil {
		t.Fatal("the space went without its name")
	}
	// The right name deletes it with its graph, nodes and chat keys.
	if code, body := send(t, h, host, "/api/space/"+ref+"/forget", map[string]any{"name": "SaaS from scratch"}, ok); code != 200 {
		t.Fatalf("delete: %d %v", code, body)
	}
	if _, err := os.Stat(sp.Dir); !os.IsNotExist(err) {
		t.Fatal("the space's folder is still there")
	}
	// An empty space goes too, and the other one is untouched until then.
	if code, _ := send(t, h, host, "/api/space/"+filepath.Base(empty.Dir)+"/forget", map[string]any{"name": "Startup ideas"}, ok); code != 200 {
		t.Fatalf("delete the empty space: %d", code)
	}
	if left, _ := brain.ListSpaces(s.Home); len(left) != 0 {
		t.Fatalf("%d spaces left", len(left))
	}
	// A path in the ref can't reach outside the spaces folder.
	if code, _ := send(t, h, host, "/api/space/..%2F..%2Fetc/forget", map[string]any{"name": "x"}, ok); code == 200 {
		t.Fatal("a path was accepted as a space")
	}
}

// This repo's space keeps code history: it is deleted only once its graphs
// are, each through the shadow repo.
func TestDeleteRepoSpaceNeedsItsGraphsGone(t *testing.T) {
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
	sp, _ := brain.OpenRepoSpace(dir)
	g, _ := sp.NewGraph("login", "")
	if code, body := send(t, h, host, "/api/space/repo/forget", map[string]any{"name": sp.Info.Name}, ok); code != http.StatusConflict {
		t.Fatalf("repo space with a graph: %d %v", code, body)
	}
	if code, body := send(t, h, host, "/api/graph/repo/"+g.ID+"/forget", map[string]any{"name": "login"}, ok); code != 200 {
		t.Fatalf("forget the graph: %d %v", code, body)
	}
	if code, body := send(t, h, host, "/api/space/repo/forget", map[string]any{"name": sp.Info.Name}, ok); code != 200 {
		t.Fatalf("empty repo space: %d %v", code, body)
	}
	if _, err := os.Stat(brain.RepoDir(dir)); !os.IsNotExist(err) {
		t.Fatal("the repo space is still there")
	}
}

// The app's paths serve the page itself, so a link like /g/chats/g1 works
// when opened or reloaded. Static files and unknown paths are unchanged.
func TestAppPathsServeThePage(t *testing.T) {
	h := (&Server{}).Handler()
	get := func(path string) (int, string) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec.Code, rec.Body.String()
	}
	for _, p := range []string{"/", "/memory", "/memory/chats/g7e13f410", "/timeline", "/g", "/g/chats/g7e13f410", "/g/chats/g7e13f410/n1234abcd", "/s/abc", "/q/pricing", "/why/app.go%3A2"} {
		if code, body := get(p); code != 200 || !strings.Contains(body, `<script src="/app.js"`) {
			t.Errorf("%s: %d %.80q", p, code, body)
		}
	}
	if code, body := get("/app.js"); code != 200 || strings.Contains(body, "<html") {
		t.Errorf("/app.js: %d", code)
	}
	if code, _ := get("/nope.txt"); code != 404 {
		t.Errorf("/nope.txt: %d", code)
	}
}

func TestTimelineProjects(t *testing.T) {
	s, h, host := graphServer(t)
	_ = s
	rec, body := get(t, h, host, "/api/projects")
	if rec.Code != 200 || body["projects"] == nil {
		t.Fatalf("projects: %d %v", rec.Code, body)
	}
	// ?p= only names a project alog knows: never any other path.
	if rec, _ := get(t, h, host, "/api/log?p=%2Fetc"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown project: %d", rec.Code)
	}
	if rec, _ := get(t, h, host, "/timeline"); rec.Code != 200 {
		t.Errorf("/timeline: %d", rec.Code)
	}
}
