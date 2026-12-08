package extract

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// chatOllama answers every chat with content, keeping what it was sent.
func chatOllama(t *testing.T, content string, got *string) Ollama {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if *got == "" {
			*got = req.Messages[1].Content // the distill input, asked first
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": content}})
	}))
	t.Cleanup(srv.Close)
	return Ollama{URL: srv.URL, Model: "test"}
}

// The model's answer is checked against the text: a decision is the person's
// only when its sentence is in their message, and a sentence that isn't in
// the text isn't shown as one.
func TestDistillChecksTheModel(t *testing.T) {
	answer := `{"graph_name":"Postgres to S3 backup CLI","title":"Config and error-handling design","summary":"TOML config.",
	"decisions":[
	 {"topic":"Config format","choice":"TOML","why":"strict","by":"agent","evidence":"I'd use **TOML** for the config."},
	 {"topic":"Region","choice":"ap-south-1","why":"","by":"user","evidence":"Backups must stay in ap-south-1"},
	 {"topic":"Retries","choice":"SDK retries only","why":"","by":"user","evidence":"Leave retries to the SDK."},
	 {"topic":"Config format","choice":"YAML","why":"","by":"agent","evidence":""},
	 {"topic":"Logging","choice":"slog","why":"The assistant's recommendation.","by":"agent","evidence":"Something never said."},
	 {"topic":"Pricing","choice":"$15/month or $14,400/year","why":"","by":"user","evidence":"Pro at $15/month or $144/year."},
	 {"topic":"Audience","choice":"Designers and branding studios","why":"","by":"user","evidence":"Help me design the config."},
	 {"topic":"Hosting","choice":"Vercel","why":"to maintain consistency with the initial plan","by":"user","evidence":"Host it on Vercel."}],
	"accepted":[
	 {"proposal":1,"evidence":"The exit codes look right."},
	 {"proposal":2,"evidence":"Sounds good overall."},
	 {"proposal":3,"evidence":"Start with the US."},
	 {"proposal":7,"evidence":"The exit codes look right."}],"questions":[]}`
	var sent string
	o := chatOllama(t, answer, &sent)
	d, err := Distill(context.Background(), o, TurnInput{
		Prompt:     "Help me design the config. Backups must stay in ap-south-1. The exit codes look right. Sounds good overall. Pro at $15/month or $144/year. Host it on Vercel.",
		Reply:      "I'd use TOML for the config. Leave retries to the SDK.",
		Candidates: []Candidate{{"Exit codes: 0/1/2/3", "agent"}, {"Free plan: up to 2 clients", "agent"}, {"Geography: US, UK and Canada", "agent"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sent, "[1] Exit codes: 0/1/2/3 (proposed by the assistant)") || !strings.Contains(sent, "## PERSON'S MESSAGE") {
		t.Fatalf("model input:\n%s", sent)
	}
	if _, ok := byTopic(d)["Pricing"]; ok {
		t.Fatal("a made-up number ($14,400) was kept")
	}
	if x := byTopic(d)["Audience"]; x.By != "agent" || x.Evidence != "" {
		t.Fatalf("a choice its sentence doesn't support was credited to the person: %+v", x)
	}
	if x := byTopic(d)["Hosting"]; x.By != "user" || x.Why != "" {
		t.Fatalf("the person gave no reason, so none should be kept: %+v", x)
	}
	if len(d.Decisions) != 6 {
		t.Fatalf("one decision per topic: %+v", d.Decisions)
	}
	byTopic := byTopic(d)
	if x := byTopic["Config format"]; x.Choice != "TOML" || x.By != "agent" || x.Evidence == "" || x.Statement() != "Config format: TOML" {
		t.Fatalf("config: %+v", x)
	}
	if x := byTopic["Region"]; x.By != "user" {
		t.Fatalf("the person said the region: %+v", x)
	}
	if x := byTopic["Retries"]; x.By != "agent" {
		t.Fatalf("the reply said retries, not the person: %+v", x)
	}
	if x := byTopic["Logging"]; x.Evidence != "" || x.Why != "" {
		t.Fatalf("made-up evidence kept: %+v", x)
	}
	// Only the exit codes were accepted: "sounds good" names nothing, and
	// "Start with the US" isn't in the person's message.
	if len(d.Accepted) != 1 || d.Accepted[0].Proposal != 0 || d.Accepted[0].Evidence != "The exit codes look right." {
		t.Fatalf("accepted: %+v", d.Accepted)
	}
}

func byTopic(d Distilled) map[string]TurnDecision {
	m := map[string]TurnDecision{}
	for _, x := range d.Decisions {
		m[x.Topic] = x
	}
	return m
}

// fakeModel answers the distill call with answer, and "which decisions does
// this sentence refer to" with refers (numbers from 1).
func fakeModel(t *testing.T, answer string, refers func(sentence string, decisions []string) []int) Ollama {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		content := answer
		if req.Messages[0].Content == refersPrompt {
			body := req.Messages[1].Content
			sentence, list, _ := strings.Cut(strings.TrimPrefix(body, "## SENTENCE\n"), "\n\n## DECISIONS\n")
			var ds []string
			for _, l := range strings.Split(strings.TrimSpace(list), "\n") {
				_, d, _ := strings.Cut(l, "] ")
				ds = append(ds, d)
			}
			var got []int
			if refers != nil {
				got = refers(sentence, ds)
			}
			b, _ := json.Marshal(map[string]any{"refers": got})
			content = string(b)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": content}})
	}))
	t.Cleanup(srv.Close)
	return Ollama{URL: srv.URL, Model: "test"}
}

// The SaaS session the comparison used: turn 1 set out the person's plan,
// Claude answered with its own proposals, and turn 2 is the person's reply.
var (
	saasEarlier = []string{"I want to build a SaaS product for solo freelancers, particularly designers, developers and consultants. " +
		"I am considering the following starting direction: Free plan for up to 2 clients. Pro plan at $15/month or $144/year. " +
		"Next.js, Vercel, Supabase, Stripe Billing and Resend. Automatic reminder emails can wait until later."}
	saasCandidates = []Candidate{
		{"Target audience: Designers, developers and consultants", "user"},      // [1]
		{"Free plan: Up to 2 clients", "user"},                                  // [2]
		{"Free plan: Branded free plan", "agent"},                               // [3]
		{"Technology stack: Next.js, Vercel, Supabase, Stripe, Resend", "user"}, // [4]
		{"Geography: US, UK and Canada", "agent"},                               // [5]
		{"MVP scope: Cut the client portal, add reminders", "agent"},            // [6]
	}
	saasPrompt = "After discussing the options, let's proceed with the freelancer-focused product. I am happy with the free plan and $15 Pro pricing. " +
		"Keep the proposed technology stack. Defer automatic reminder emails."
	saasReply = "Recorded. I lean toward the branded free plan because it costs you nearly nothing and spreads the product. " +
		"Low price is a weak wedge, so keep room to go to $19 later. " +
		"Pick design and branding freelancers first, not developers, because many developers barely write proposals."
)

// The exact failures of the comparison, as the model made them, must not
// reach the graph.
func TestDistillRegressions(t *testing.T) {
	answer := `{"graph_name":"Freelancer SaaS","title":"MVP scope and pricing","summary":"Pricing and stack are settled.",
	"decisions":[
	 {"topic":"Free plan","evidence":"I am happy with the free plan and $15 Pro pricing.","why":"User explicitly accepts the free plan proposal","choice":"Branded free plan for up to 2 clients","rejected":[],"by":"user"},
	 {"topic":"Pricing","evidence":"I am happy with the free plan and $15 Pro pricing.","why":"User explicitly accepts the pricing decision","choice":"$15/month Pro","rejected":["$19: low price is a weak wedge"],"by":"user"},
	 {"topic":"Pro price","evidence":"I am happy with the free plan and $15 Pro pricing.","why":"Low price is a weak wedge","choice":"$15 Pro","rejected":[],"by":"user"},
	 {"topic":"Option","evidence":"","why":"","choice":"designers","rejected":[],"by":"user"},
	 {"topic":"Audience focus","evidence":"Pick design and branding freelancers first, not developers, because many developers barely write proposals.","why":"many developers barely write proposals","choice":"Design and branding freelancers","rejected":["option: developers: many developers barely write proposals","option: accountants","option: designers"],"by":"agent"},
	 {"topic":"Audience","evidence":"Pick design and branding freelancers first, not developers, because many developers barely write proposals.","why":"","choice":"option: designers","rejected":[],"by":"agent"},
	 {"topic":"Developers","evidence":"Pick design and branding freelancers first, not developers, because many developers barely write proposals.","why":"","choice":"Developers","rejected":[],"by":"agent"},
	 {"topic":"Free plan type","evidence":"I lean toward the branded free plan because it costs you nearly nothing and spreads the product.","why":"The assistant suggests it since it costs nearly nothing","choice":"Branded free plan","rejected":[],"by":"agent"},
	 {"topic":"Product focus","evidence":"After discussing the options, let's proceed with the freelancer-focused product.","why":"","choice":"Solo freelancers","rejected":[],"by":"user"},
	 {"topic":"Reminder emails","evidence":"Defer automatic reminder emails.","why":"","choice":"Deferred to after the MVP","rejected":[],"by":"user"}],
	"accepted":[
	 {"proposal":3,"evidence":"I am happy with the free plan and $15 Pro pricing."},
	 {"proposal":4,"evidence":"Keep the proposed technology stack."},
	 {"proposal":5,"evidence":"Keep the proposed technology stack."},
	 {"proposal":6,"evidence":"Keep the proposed technology stack."}],
	"questions":[]}`
	// Asked about a paraphrase, the model sees it states the decision.
	refers := func(sentence string, ds []string) []int {
		if len(ds) == 1 && (strings.Contains(sentence, "freelancer-focused") && strings.Contains(ds[0], "freelancers") ||
			strings.HasPrefix(sentence, "Defer") && strings.Contains(ds[0], "Deferred")) {
			return []int{1}
		}
		return nil
	}
	d, err := Distill(context.Background(), fakeModel(t, answer, refers), TurnInput{
		Prompt: saasPrompt, Reply: saasReply, Earlier: saasEarlier, Candidates: saasCandidates,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := byTopic(d)

	// "Branded free plan" isn't the person's: they only said "the free plan".
	if x, ok := got["Free plan"]; ok {
		t.Fatalf("Claude's branded plan was credited to the person: %+v", x)
	}
	// "User explicitly accepts the pricing decision" isn't a reason.
	if x := got["Pricing"]; x.By != "user" || x.Why != "" {
		t.Fatalf("narration kept as the person's reason: %+v", x)
	}
	// Claude's reasoning is never the person's, nor is a rejection only Claude made.
	if x := got["Pro price"]; x.Why != "" {
		t.Fatalf("Claude's reason credited to the person: %+v", x)
	}
	if x := got["Pricing"]; len(x.Rejected) != 0 {
		t.Fatalf("the person rejected nothing on pricing: %+v", x.Rejected)
	}
	// "Option: designers" is no decision, and a rejected option doesn't
	// become one.
	for _, x := range d.Decisions {
		if strings.Contains(strings.ToLower(x.Choice), "option") || x.Topic == "Option" || x.Choice == "Developers" {
			t.Fatalf("a schema slot or a rejected option became a decision: %+v", x)
		}
	}
	// Rejected options are checked one by one: the one the reply turns down
	// stays with its reason, invented ones go, and the choice itself isn't
	// its own alternative.
	if x := got["Audience focus"]; x.By != "agent" || strings.Join(x.Rejected, "|") != "developers: many developers barely write proposals" {
		t.Fatalf("rejected options: %+v", x.Rejected)
	}
	// The assistant's narrated reason goes. Its sentence states a reason
	// explicitly, which is kept in its own words. Its proposal stays its own.
	if x := got["Free plan type"]; x.By != "agent" || x.Why != "it costs you nearly nothing and spreads the product" {
		t.Fatalf("Claude's proposal: %+v", x)
	}
	// A paraphrase still counts when its meaning is supported.
	if x := got["Product focus"]; x.By != "user" || x.Evidence == "" {
		t.Fatalf("the paraphrased decision was lost: %+v", x)
	}
	if x := got["Reminder emails"]; x.By != "user" {
		t.Fatalf("reminders: %+v", x)
	}
	// Acceptances: "the free plan" is the person's own 2-client plan, not
	// Claude's branded one. "Keep the proposed technology stack" keeps the
	// stack, and only the stack: not the other proposals of that reply.
	var acc []string
	for _, a := range d.Accepted {
		acc = append(acc, saasCandidates[a.Proposal].Statement)
	}
	if want := "Free plan: Up to 2 clients|Technology stack: Next.js, Vercel, Supabase, Stripe, Resend"; strings.Join(acc, "|") != want {
		t.Fatalf("accepted %q, want %q", acc, want)
	}
}

// A sentence that fits two proposals equally is not guessed.
func TestAnAmbiguousAcceptanceIsntGuessed(t *testing.T) {
	answer := `{"graph_name":"x","title":"x","summary":"x","decisions":[],"questions":[],
	 "accepted":[{"proposal":1,"evidence":"Let's go with the free plan."}]}`
	in := TurnInput{
		Prompt: "Let's go with the free plan.",
		Reply:  "Noted.",
		Candidates: []Candidate{
			{"Free plan: Branded free plan", "agent"},
			{"Free plan: 3 documents a month", "agent"},
		},
	}
	d, err := Distill(context.Background(), fakeModel(t, answer, nil), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Accepted) != 0 {
		t.Fatalf("an ambiguous acceptance was guessed: %+v", d.Accepted)
	}
	// Naming what sets one apart resolves it.
	in.Prompt = "Let's go with the free plan capped at 3 documents."
	answer = strings.Replace(answer, "Let's go with the free plan.", in.Prompt, 1)
	if d, _ = Distill(context.Background(), fakeModel(t, answer, nil), in); len(d.Accepted) != 1 || d.Accepted[0].Proposal != 1 {
		t.Fatalf("a named proposal wasn't resolved: %+v", d.Accepted)
	}
}

// A paraphrase or a reference with no shared word accepts a proposal when the
// model names that one alone, and a broad approval accepts none of them.
func TestAcceptingOneProposalByReference(t *testing.T) {
	cands := []Candidate{{"Geography: US, UK and Canada", "agent"}, {"Free plan: Branded free plan", "agent"}, {"E-signing: typed name with audit trail", "agent"}}
	refers := func(sentence string, ds []string) []int {
		switch {
		case strings.Contains(sentence, "launch countries"):
			return []int{1}
		case strings.Contains(sentence, "all of that"):
			return []int{1, 2, 3}
		}
		return nil
	}
	answer := `{"graph_name":"x","title":"x","summary":"x","decisions":[],"questions":[],
	 "accepted":[{"proposal":1,"evidence":"What you said about launch countries works for me."},
	             {"proposal":2,"evidence":"Honestly all of that works."},
	             {"proposal":3,"evidence":"Honestly all of that works."}]}`
	d, err := Distill(context.Background(), fakeModel(t, answer, refers), TurnInput{
		Prompt: "What you said about launch countries works for me. Honestly all of that works.", Reply: "Noted.", Candidates: cands,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Accepted) != 1 || d.Accepted[0].Proposal != 0 {
		t.Fatalf("accepted %+v, want only the geography", d.Accepted)
	}
}

// A reason needs explicit causal wording in the speaker's own sentence
// about the decision, and is kept in their words. Narration, neighbouring
// sentences and shared vocabulary give no reason.
func TestReasonsNeedExplicitCause(t *testing.T) {
	for _, c := range []struct{ text, subject, why, evidence, want string }{
		// A genuine explicit causal reason, kept in the source's own words.
		{"I chose Postgres because it is cheaper.", "Database: Postgres", "lower cost", "", ""},
		{"I chose Postgres because it is cheaper.", "Database: Postgres", "it is cheaper", "", "it is cheaper"},
		{"I chose Postgres because it is cheaper.", "Database: Postgres", "", "I chose Postgres because it is cheaper.", "it is cheaper"},
		{"Keep the free plan, since most of my clients are tiny.", "Free plan: up to 2 clients", "most clients are tiny", "", "most of my clients are tiny"},
		{"Postgres is boring and reliable, which is why I chose Postgres.", "Database: Postgres", "boring and reliable", "", "Postgres is boring and reliable"},
		// No explicit reason: adjacent sentences don't make one.
		{"I chose this plan. Reminders can come later.", "MVP: proposals and invoices", "reminders added later", "I chose this plan.", ""},
		{"Retain proposals, invoices and PDF export. Defer automatic reminder emails.", "MVP features: proposals, invoices, PDF export", "To focus on core functionality first, with reminders added later.", "Retain proposals, invoices and PDF export.", ""},
		// Narration is never a reason, wherever it starts.
		{"I am happy with the $15 Pro pricing.", "Pricing: $15", "User explicitly accepts the pricing decision", "", ""},
		{"Use YAML because it is readable.", "Config: YAML", "Accepted explicitly in the message", "", ""},
		// A causal sentence about something else isn't this decision's reason.
		{"Use YAML. Skip retries because the SDK retries.", "Config: YAML", "the SDK retries", "Use YAML.", ""},
	} {
		if got := reasonIn(c.text, c.subject, c.why, c.evidence); got != c.want {
			t.Errorf("reasonIn(%q, why %q) = %q, want %q", c.text, c.why, got, c.want)
		}
	}
}

// The person's reasons come only from their message, the assistant's only
// from its text: Claude's reason never ends up on the person's decision.
func TestReasonsStayWithTheirSpeaker(t *testing.T) {
	answer := `{"graph_name":"x","title":"x","summary":"",
	"decisions":[
	 {"topic":"Pricing","evidence":"I want the Pro plan at $15/month.","why":"low price is a weak wedge","choice":"$15/month Pro","rejected":[],"by":"user"},
	 {"topic":"Free plan","evidence":"I lean toward the branded free plan because it costs you nearly nothing.","why":"costs nearly nothing","choice":"Branded free plan","rejected":[],"by":"agent"}],
	"accepted":[],"questions":[]}`
	d, err := Distill(context.Background(), fakeModel(t, answer, nil), TurnInput{
		Prompt: "I want the Pro plan at $15/month.",
		Reply:  "Pricing low is risky because low price is a weak wedge. I lean toward the branded free plan because it costs you nearly nothing.",
	})
	if err != nil {
		t.Fatal(err)
	}
	got := byTopic(d)
	if x := got["Pricing"]; x.By != "user" || x.Why != "" {
		t.Fatalf("Claude's reason ended up on the person's decision: %+v", x)
	}
	if x := got["Free plan"]; x.By != "agent" || x.Why != "it costs you nearly nothing" {
		t.Fatalf("the assistant's stated reason, in its words: %+v", x)
	}
}

// The SaaS candidates as qwen3:8b left them after turn 1.
var eightBCandidates = []Candidate{
	{"Target audience: Designers and consultants", "user"},                // [1]
	{"Pricing: $15/month or $144/year", "user"},                           // [2]
	{"Free plan: Free plan for up to 2 clients", "user"},                  // [3]
	{"Pricing strategy: 20% annual discount", "agent"},                    // [4]
	{"Free plan alternative: 14-day trial instead of free plan", "agent"}, // [5]
	{"Free plan type: Branded free plan", "agent"},                        // [6]
	{"MVP scope: Cut the client portal, add reminders", "agent"},          // [7]
}

func acceptedStatements(d Distilled, cands []Candidate) []string {
	var out []string
	for _, a := range d.Accepted {
		out = append(out, cands[a.Proposal].Statement+" <- "+a.Evidence)
	}
	return out
}

// One sentence accepting two distinct decisions records both, each citing
// that sentence. The branded plan, the 14-day trial and the 20% discount
// are not accepted, and "retain the portal" doesn't accept "cut the portal".
func TestOneSentenceAcceptsTwoDecisions(t *testing.T) {
	happy := "I am happy with the free plan and $15 Pro pricing."
	retain := "For the MVP, retain proposals, invoices, PDF export and the client portal."
	answer := `{"graph_name":"x","title":"x","summary":"",
	 "decisions":[],"questions":[],
	 "accepted":[{"proposal":6,"evidence":"` + happy + `"},{"proposal":7,"evidence":"` + retain + `"}]}`
	d, err := Distill(context.Background(), fakeModel(t, answer, nil), TurnInput{
		Prompt:     happy + " " + retain,
		Reply:      "I lean toward the branded free plan. A 14-day trial is an alternative.",
		Earlier:    saasEarlier,
		Candidates: eightBCandidates,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Free plan: Free plan for up to 2 clients <- " + happy,
		"Pricing: $15/month or $144/year <- " + happy,
	}
	if got := acceptedStatements(d, eightBCandidates); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("accepted:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// When one part of a sentence is clear and another is ambiguous, the clear
// one is accepted and the ambiguous one is left unresolved.
func TestOneAcceptedOneAmbiguous(t *testing.T) {
	cands := []Candidate{
		{"Free plan: Up to 2 clients", "user"},
		{"Free plan: Branded free plan", "agent"},
		{"Annual price: $120/year", "agent"},
		{"Annual price: $150/year", "agent"},
	}
	sentence := "I am happy with the free plan and the annual price."
	answer := `{"graph_name":"x","title":"x","summary":"","decisions":[],"questions":[],
	 "accepted":[{"proposal":1,"evidence":"` + sentence + `"},{"proposal":3,"evidence":"` + sentence + `"}]}`
	d, err := Distill(context.Background(), fakeModel(t, answer, nil), TurnInput{
		Prompt: sentence, Reply: "I'd pick the branded free plan.", Earlier: []string{"Free plan for up to 2 clients."}, Candidates: cands,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := acceptedStatements(d, cands); len(got) != 1 || got[0] != "Free plan: Up to 2 clients <- "+sentence {
		t.Fatalf("accepted %q, want only the person's free plan", got)
	}
}

// Every accepted decision keeps the person's original sentence as its
// evidence, word for word, and so does every decision they stated.
func TestAcceptedDecisionsKeepTheirEvidence(t *testing.T) {
	keep := "Keep the proposed technology stack."
	happy := "I am happy with the free plan and $15 Pro pricing."
	answer := `{"graph_name":"x","title":"x","summary":"","questions":[],
	 "decisions":[{"topic":"Reminder emails","evidence":"Defer automatic reminder emails.","why":"","choice":"Deferred reminder emails","rejected":[],"by":"user"}],
	 "accepted":[{"proposal":1,"evidence":"` + keep + `"},{"proposal":2,"evidence":"` + happy + `"}]}`
	cands := append([]Candidate{{"Technology stack: Next.js, Vercel, Supabase, Stripe, Resend", "user"}}, eightBCandidates...)
	d, err := Distill(context.Background(), fakeModel(t, answer, nil), TurnInput{
		Prompt: happy + " " + keep + " Defer automatic reminder emails.", Reply: "Noted.", Earlier: saasEarlier, Candidates: cands,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, a := range d.Accepted {
		got[cands[a.Proposal].Statement] = a.Evidence
	}
	for statement, ev := range map[string]string{
		"Technology stack: Next.js, Vercel, Supabase, Stripe, Resend": keep,
		"Free plan: Free plan for up to 2 clients":                    happy,
		"Pricing: $15/month or $144/year":                             happy,
	} {
		if got[statement] != ev {
			t.Errorf("%s: evidence %q, want %q", statement, got[statement], ev)
		}
	}
	if len(got) != 3 {
		t.Errorf("accepted %v", got)
	}
	if x := byTopic(d)["Reminder emails"]; x.By != "user" || x.Evidence != "Defer automatic reminder emails." {
		t.Errorf("stated decision lost its sentence: %+v", x)
	}
}

// The summary is built from the validated records: a model summary that
// credits Claude's branded free plan to the person, or contradicts a
// decision, doesn't survive.
func TestSummariesFollowTheRecords(t *testing.T) {
	happy := "I am happy with the free plan and $15 Pro pricing."
	answer := `{"graph_name":"x","title":"x",
	 "summary":"The person chose a branded free plan and $19/month pricing. Pricing is now settled at $19. Launch timing is still open.",
	 "decisions":[{"topic":"Free plan","evidence":"` + happy + `","why":"","choice":"Branded free plan","rejected":[],"by":"user"}],
	 "accepted":[],"questions":[]}`
	d, err := Distill(context.Background(), fakeModel(t, answer, nil), TurnInput{
		Prompt: happy, Reply: "I lean toward the branded free plan. Consider $19/month later.", Earlier: saasEarlier, Candidates: eightBCandidates,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"branded", "Branded", "$19", "chose"} {
		if strings.Contains(d.Summary, bad) {
			t.Fatalf("the summary keeps an unsupported claim (%q): %s", bad, d.Summary)
		}
	}
	for _, want := range []string{
		"Free plan — Free plan for up to 2 clients (you confirmed).",
		"Pricing — $15/month or $144/year (you confirmed).",
	} {
		if !strings.Contains(d.Summary, want) {
			t.Fatalf("the summary misses %q: %s", want, d.Summary)
		}
	}
	if !strings.Contains(d.Summary, "Launch timing is still open.") {
		t.Fatalf("neutral context was dropped: %s", d.Summary)
	}
}

// Restatements in other words are the same decision. A different number or
// a different choice word is a genuine change.
func TestSameDecision(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{
		// Equivalent restatements.
		{"Pricing: $15/month, $144/year", "Pricing: $15/month or $144/year", true},
		{"Free plan limit: 2 clients", "Free plan: Free plan for up to 2 clients", true},
		{"Hosting: Vercel", "Deploy target: Vercel", true},
		{"Technology stack: Next.js, Vercel, Supabase, Stripe Billing, Resend", "Technology stack: Next.js, Vercel, Supabase, Stripe Billing and Resend", true},
		// Genuine changes.
		{"Pricing: $15/month", "Pricing: $19/month", false},
		{"Pricing: $15/month", "Pricing: $15/month or $144/year", false},
		{"Pricing: $15/month, $144/year", "Pricing: $15/month, $150/year", false},
		{"MVP features: Proposals with e-signing, invoices, PDF export, client portal", "MVP features: Proposals, invoices, PDF export, client portal", false},
		{"Config format: TOML", "Config format: YAML", false},
		{"Region: US", "Region: EU", false},
		{"Free plan: 2 clients", "Free plan: no free plan", false},
		{"Free plan: Up to 2 clients", "Free plan: Branded free plan", false},
	} {
		if got := SameDecision(c.a, c.b); got != c.same {
			t.Errorf("SameDecision(%q, %q) = %v, want %v", c.a, c.b, got, c.same)
		}
		if got := SameDecision(c.b, c.a); got != c.same {
			t.Errorf("SameDecision(%q, %q) = %v (reversed), want %v", c.b, c.a, got, c.same)
		}
	}
}

// Restating an earlier decision in other words while accepting it keeps the
// acceptance. Stating a genuinely different choice on the topic drops it.
func TestARestatementKeepsTheAcceptance(t *testing.T) {
	happy := "I am happy with the $15 Pro pricing."
	cands := []Candidate{{"Pricing: $15/month, $144/year", "user"}}
	for _, c := range []struct {
		choice, evidence string
		accepted         bool
	}{
		{"$15/month or $144/year", happy, true},
		{"$19/month or $144/year", "Make it $19/month.", false},
	} {
		answer := `{"graph_name":"x","title":"x","summary":"","questions":[],
		 "decisions":[{"topic":"Pricing","evidence":"` + c.evidence + `","why":"","choice":"` + c.choice + `","rejected":[],"by":"user"}],
		 "accepted":[{"proposal":1,"evidence":"` + happy + `"}]}`
		prompt := happy
		if !c.accepted {
			prompt += " Make it $19/month."
		}
		d, err := Distill(context.Background(), fakeModel(t, answer, nil), TurnInput{Prompt: prompt, Reply: "Noted.", Earlier: []string{"Pro plan at $15/month or $144/year."}, Candidates: cands})
		if err != nil {
			t.Fatal(err)
		}
		if got := len(d.Accepted) == 1; got != c.accepted {
			t.Errorf("stated %q: accepted %v, want %v", c.choice, d.Accepted, c.accepted)
		}
	}
}
