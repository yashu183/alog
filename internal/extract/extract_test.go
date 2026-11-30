package extract

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"alog/internal/config"
)

// fakeOllama serves /api/tags with one model and answers /api/chat with reply.
// It records the last chat request.
func fakeOllama(t *testing.T, reply string, got *map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_, _ = io.WriteString(w, `{"models":[{"name":"qwen3:8b"}]}`)
		case "/api/chat":
			if got != nil {
				_ = json.NewDecoder(r.Body).Decode(got)
			}
			b, _ := json.Marshal(map[string]any{"message": map[string]string{"role": "assistant", "content": reply}})
			_, _ = w.Write(b)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

var sample = Input{
	Prompt: "add rate limiting to login, keep it simple",
	AgentText: "Let me look at the routes first.\n\n" +
		"I'll keep the counters in memory instead of Redis, because you asked to keep it simple.\n" +
		"The limiter is a token bucket in shared middleware so other endpoints can reuse it.\n\n" +
		"```\ngit commit -m \"I chose to use Redis instead of memory\"\n```\n" +
		"If you want stricter limits, lower the burst size.",
	Files: []string{"src/middleware/ratelimit.ts", "src/routes/auth.ts"},
}

func TestAgentSentencesSkipsCode(t *testing.T) {
	got := agentSentences(sample)
	want := []string{
		"Let me look at the routes first.",
		"I'll keep the counters in memory instead of Redis, because you asked to keep it simple.",
		"The limiter is a token bucket in shared middleware so other endpoints can reuse it.",
		"If you want stricter limits, lower the burst size.",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("sentences:\n got %q\nwant %q", got, want)
	}
}

func TestFromModelKeepsOnlyGroundedChoices(t *testing.T) {
	reply := `{"decisions":[
	 {"kind":"choice","sentence":2,"what":"In-memory counters","why":"user asked to keep it simple","rejected_option":"Redis","rejected_because":"new infra","files":["ratelimit.ts","nope.go"]},
	 {"kind":"choice","sentence":3,"what":"Token bucket middleware","why":"reusable","rejected_option":"fixed window","files":[]},
	 {"kind":"suggestion","sentence":4,"what":"Lower the burst size","why":""},
	 {"kind":"task","sentence":1,"what":"Add rate limiting","why":""},
	 {"kind":"choice","sentence":99,"what":"Made up","why":""},
	 {"kind":"choice","sentence":2,"what":"Duplicate of the first","why":""}
	]}`
	var req map[string]any
	srv := fakeOllama(t, reply, &req)
	ds, dropped, err := FromModel(context.Background(), Ollama{URL: srv.URL, Model: "qwen3:8b", Think: true}, sample)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 2 {
		t.Fatalf("kept %d: %+v", len(ds), ds)
	}
	d := ds[0]
	if d.What != "In-memory counters" || d.Source != "model:qwen3:8b" ||
		d.Evidence != "I'll keep the counters in memory instead of Redis, because you asked to keep it simple." {
		t.Errorf("first decision = %+v", d)
	}
	if len(d.Files) != 1 || d.Files[0] != "src/middleware/ratelimit.ts" {
		t.Errorf("files should be matched to changed files: %v", d.Files)
	}
	if len(d.Alternatives) != 1 || d.Alternatives[0].Option != "Redis" {
		t.Errorf("alternative stated with 'instead of' should be kept: %+v", d.Alternatives)
	}
	if len(ds[1].Alternatives) != 0 {
		t.Errorf("alternative the sentence never weighs should be dropped: %+v", ds[1].Alternatives)
	}
	if len(dropped) != 3 {
		t.Errorf("dropped = %+v, want suggestion, task and bad sentence", dropped)
	}

	// The request: schema-constrained, thinking as configured, code left out.
	if req["think"] != true || req["format"] == nil || req["stream"] != false {
		t.Errorf("request = %v", req)
	}
	msgs, _ := json.Marshal(req["messages"])
	if strings.Contains(string(msgs), "git commit") {
		t.Error("code blocks should not be sent as agent text")
	}
	if !strings.Contains(string(msgs), `[2] I'll keep the counters`) {
		t.Error("agent text should be numbered sentences")
	}
}

func TestFromModelBadJSON(t *testing.T) {
	srv := fakeOllama(t, "not json", nil)
	if _, _, err := FromModel(context.Background(), Ollama{URL: srv.URL, Model: "qwen3:8b"}, sample); err == nil {
		t.Error("want an error for a non-JSON reply")
	}
}

func TestAvailable(t *testing.T) {
	srv := fakeOllama(t, "", nil)
	ctx := context.Background()
	if err := (Ollama{URL: srv.URL, Model: "qwen3:8b"}).Available(ctx); err != nil {
		t.Errorf("pulled model: %v", err)
	}
	if err := (Ollama{URL: srv.URL, Model: "qwen3:14b"}).Available(ctx); err == nil || !strings.Contains(err.Error(), "ollama pull qwen3:14b") {
		t.Errorf("missing model error = %v", err)
	}
}

func TestRunAutoFallsBackToHeuristic(t *testing.T) {
	c := config.Default().Extract
	c.URL = "http://127.0.0.1:1" // nothing listens here
	res, err := Run(context.Background(), c, sample)
	if err != nil {
		t.Fatal(err)
	}
	if res.Extractor != HeuristicSource || res.Note == "" {
		t.Errorf("result = %+v", res)
	}

	c.Provider = config.ProviderOllama
	if _, err := Run(context.Background(), c, sample); err == nil {
		t.Error("provider ollama should fail when ollama is down")
	}
}

func TestHeuristic(t *testing.T) {
	ds := FromHeuristic(sample)
	if len(ds) != 1 {
		t.Fatalf("got %+v", ds)
	}
	d := ds[0]
	if d.What != "I'll keep the counters in memory instead of Redis" || d.Why != "because you asked to keep it simple" || d.Source != HeuristicSource {
		t.Errorf("decision = %+v", d)
	}
}

func TestMatchFiles(t *testing.T) {
	changed := []string{"cmd/alog/main.go", "internal/view/log.go", "README.md"}
	got := matchFiles([]string{"main.go", "./README.md", "internal/view/log.go", "other.go", "main.go"}, changed)
	if strings.Join(got, ",") != "cmd/alog/main.go,README.md,internal/view/log.go" {
		t.Errorf("got %v", got)
	}
}
