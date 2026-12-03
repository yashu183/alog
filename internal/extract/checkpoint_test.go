package extract

import (
	"context"
	"errors"
	"strings"
	"testing"

	"alog/internal/config"
)

func TestFromCheckpoint(t *testing.T) {
	title := "Seat pricing"
	summary := "We looked at per-project pricing. We'll charge per seat instead of per project, because teams grow. Maybe add bundles later."
	// [1] title, [2] looked at, [3] charge per seat, [4] maybe bundles
	reply := `{"candidates":[
		{"kind":"decision","sentence":3,"choice":"Charge per seat","why":"teams grow","rejected":["per project"]},
		{"kind":"idea","sentence":4,"choice":"Add bundles","why":""},
		{"kind":"decision","sentence":9,"choice":"Invented","why":""},
		{"kind":"decision","sentence":3,"choice":"Duplicate","why":""},
		{"kind":"decision","sentence":2,"choice":"Look at per-project pricing","why":"","rejected":["flat fee"]}
	]}`
	srv := fakeOllama(t, reply, nil)
	got, err := FromCheckpoint(context.Background(), Ollama{URL: srv.URL, Model: "qwen3:8b"}, title, summary, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("want the 2 grounded decisions, got %+v", got)
	}
	if got[0].Choice != "Charge per seat" || got[0].Why != "teams grow" || len(got[0].Rejected) != 1 || !strings.Contains(got[0].Evidence, "per seat instead") {
		t.Errorf("first: %+v", got[0])
	}
	// Its sentence doesn't weigh two options, so "flat fee" is the model's invention.
	if len(got[1].Rejected) != 0 {
		t.Errorf("rejected kept without a contrast in the evidence: %+v", got[1])
	}
}

func TestRunCheckpointNeedsTheModel(t *testing.T) {
	c := config.Default().Extract
	c.Provider = config.ProviderHeuristic
	if _, _, err := RunCheckpoint(context.Background(), c, "t", "s", nil); !errors.Is(err, ErrNoModel) {
		t.Fatalf("heuristic provider: %v", err)
	}
	c = config.Default().Extract
	c.URL = "http://127.0.0.1:1" // nothing listens there
	if _, _, err := RunCheckpoint(context.Background(), c, "t", "s", nil); !errors.Is(err, ErrNoModel) {
		t.Fatalf("model down: %v", err)
	}
	srv := fakeOllama(t, `{"candidates":[]}`, nil)
	c.URL = srv.URL
	if got, src, err := RunCheckpoint(context.Background(), c, "t", "We chose seats.", nil); err != nil || len(got) != 0 || src != "model:qwen3:8b" {
		t.Fatalf("run: %v %v %q", got, err, src)
	}
}
