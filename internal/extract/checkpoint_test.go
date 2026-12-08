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
	// The title isn't a sentence: [1] looked at, [2] charge per seat, [3] maybe bundles
	reply := `{"candidates":[
		{"kind":"decision","sentence":2,"choice":"Charge per seat","why":"teams grow","rejected":["per project"]},
		{"kind":"idea","sentence":3,"choice":"Add bundles","why":""},
		{"kind":"decision","sentence":9,"choice":"Invented","why":""},
		{"kind":"decision","sentence":2,"choice":"Duplicate","why":""},
		{"kind":"decision","sentence":1,"choice":"Look at per-project pricing","why":"","rejected":["flat fee"]}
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

// The two checkpoints of the "SaaS from scratch" graph, as recorded. Their
// suggestions included the title "Freelancer plan complete" and the pricing
// sentence cut at "incl." into two fragments.
func TestCheckpointSentencesFromTheSaaSGraph(t *testing.T) {
	got := CheckpointSentences("Freelancer plan complete",
		"Freelancer SaaS plan: solo freelancers, freemium (2 clients free) with $15/mo Pro, Next.js + Supabase + Stripe + Resend, MVP of proposals with e-sign, Stripe-paid invoices, and client portal/dashboard. Follow-up reminders deferred.",
		[]string{"Audience is about to change: which earlier decisions still hold?"})
	for _, s := range got {
		if s == "Freelancer plan complete" {
			t.Errorf("the title was given to the model as a sentence: %q", got)
		}
	}
	if len(got) != 3 {
		t.Errorf("want summary (2 sentences) and the question: %q", got)
	}

	got = CheckpointSentences("Agency plan after pivot",
		"Pivoted from solo freelancers to small agencies (5–50). Pricing now $49/mo incl. 3 seats + $12/extra seat, 14-day trial, no free tier. Stack unchanged (Next.js, Supabase, Stripe, Resend) plus org/member model with RLS. MVP: proposals + e-sign, Stripe invoices, client portal/dashboard, team seats + roles, internal proposal approvals. Auto follow-ups still deferred.",
		nil)
	want := []string{
		"Pivoted from solo freelancers to small agencies (5–50).",
		"Pricing now $49/mo incl. 3 seats + $12/extra seat, 14-day trial, no free tier.",
		"Stack unchanged (Next.js, Supabase, Stripe, Resend) plus org/member model with RLS.",
		"MVP: proposals + e-sign, Stripe invoices, client portal/dashboard, team seats + roles, internal proposal approvals.",
		"Auto follow-ups still deferred.",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("sentences:\n got %q\nwant %q", got, want)
	}
}

func TestAbbreviationsDontEndSentences(t *testing.T) {
	cases := map[string][]string{
		"Use a queue, e.g. SQS for jobs. Then ship.":         {"Use a queue, e.g. SQS for jobs.", "Then ship."},
		"Keep it simple, i.e. one binary. Done.":             {"Keep it simple, i.e. one binary.", "Done."},
		"Postgres vs. MySQL came down to cost. We chose PG.": {"Postgres vs. MySQL came down to cost.", "We chose PG."},
		"Cache tokens, keys, etc. in memory. Ship it.":       {"Cache tokens, keys, etc. in memory.", "Ship it."},
		"Cache tokens, keys, etc. Then ship it.":             {"Cache tokens, keys, etc.", "Then ship it."},
		"Plan at $49/mo incl. 3 seats. Trial is 14 days.":    {"Plan at $49/mo incl. 3 seats.", "Trial is 14 days."},
		"We use Go. It is fast!  Really? Yes.":               {"We use Go.", "It is fast!", "Really?", "Yes."},
		"Pricing now $49/mo INCL. 3 seats.":                  {"Pricing now $49/mo INCL. 3 seats."},
	}
	for in, want := range cases {
		if got := splitSentences(in); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%q:\n got %q\nwant %q", in, got, want)
		}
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
