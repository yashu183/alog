package capture

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"

	"alog/internal/brain"
	"alog/internal/event"
	"alog/internal/extract"
)

const scratch = "/Users/me/Library/Application Support/Claude/scratch-workspaces/a/b/scratch-2026-12-07-8fb23a"

var long = strings.Repeat("Use TOML, keep secrets out of the file, tag errors by stage. ", 10)

// model is a fake local model: it answers each turn with the next reply, and
// keeps what it was asked.
type model struct {
	replies []extract.Distilled
	err     error
	asked   []extract.TurnInput
}

func (m *model) distill(ctx context.Context, in extract.TurnInput) (extract.Distilled, string, error) {
	m.asked = append(m.asked, in)
	if m.err != nil {
		return extract.Distilled{}, "", m.err
	}
	if len(m.replies) == 0 {
		return extract.Distilled{}, "", errors.New("no reply set")
	}
	d := m.replies[0]
	m.replies = m.replies[1:]
	return d, "model:test", nil
}

type sess struct {
	t    *testing.T
	home string
	id   Session
	cwd  string
	m    *model
}

func newSess(t *testing.T, home, cwd string) *sess {
	return &sess{t: t, home: home, id: Session{"claude-code", "s-" + t.Name() + cwd}, cwd: cwd, m: &model{}}
}

func (s *sess) send(kind event.Kind, payload any) bool {
	s.t.Helper()
	b, _ := json.Marshal(payload)
	queued, err := Handle(s.home, event.Event{Agent: s.id.Agent, Session: s.id.ID, Cwd: s.cwd, Kind: kind, Payload: b})
	if err != nil {
		s.t.Fatal(err)
	}
	return queued
}

// turn runs one turn through the hooks and the worker, with the model
// answering d.
func (s *sess) turn(prompt, reply string, d ...extract.Distilled) {
	s.t.Helper()
	s.m.replies = append(s.m.replies, d...)
	s.send(event.Prompt, event.PromptPayload{Text: prompt})
	if s.send(event.TurnEnd, event.TurnEndPayload{Summary: reply}) {
		if err := Work(context.Background(), s.home, s.id, s.m.distill, nil, nil); err != nil {
			s.t.Fatal(err)
		}
	}
}

// graph returns the space's only graph and its active path, oldest first.
func graph(t *testing.T, home, space string) (*brain.Space, brain.Graph, []brain.Node) {
	t.Helper()
	s, err := brain.FindSpace(home, space)
	if err != nil {
		t.Fatal(err)
	}
	gs, _ := s.Graphs()
	if len(gs) != 1 {
		t.Fatalf("graphs: %+v", gs)
	}
	path, err := s.ActivePath(gs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	return s, gs[0], path
}

var design = extract.Distilled{
	GraphName: "Postgres to S3 backup CLI",
	Title:     "Config and error-handling design",
	Summary:   "Config is a strict TOML file with no secrets. Errors are tagged by stage.",
	Context:   "The tool backs up Postgres to S3.",
	Decisions: []extract.TurnDecision{
		{Topic: "Config format", Choice: "TOML", Why: "strict parsing catches typos", Rejected: []string{"YAML: loose typing"}, By: "agent", Evidence: "Use TOML."},
		{Topic: "Error handling", Choice: "errors tagged by stage", Why: "says where the backup broke", By: "agent"},
	},
	Questions: []string{"Retry pg_dump?"},
}

// The case that started this: a design chat in Claude Desktop's Code tab with
// no folder. It becomes a graph with a meaningful name, a checkpoint with a
// heading and a short summary (never a copy of the reply), and one decision
// per topic saying who made it and why.
func TestADesignTurnBecomesMemory(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("<system-reminder>\nThe user started this session without choosing a project folder.\n</system-reminder>\n\nI'm building a Go CLI to back up Postgres to S3. Help me design the config.", long, design)

	if got := s.m.asked[0].Prompt; got != "I'm building a Go CLI to back up Postgres to S3. Help me design the config." {
		t.Fatalf("the model was given %q", got)
	}
	_, g, path := graph(t, home, ScratchSpace)
	if g.Name != "Postgres to S3 backup CLI" || len(path) != 3 {
		t.Fatalf("graph %q, path %+v", g.Name, path)
	}
	idea, cfg, errs := path[0], path[1], path[2]
	wantSummary := "The tool backs up Postgres to S3. Config format — TOML (the assistant proposed). Error handling — errors tagged by stage (the assistant proposed)."
	if idea.Kind != brain.Idea || idea.Title != "Config and error-handling design" || idea.Summary != wantSummary || len(idea.Questions) != 1 {
		t.Fatalf("checkpoint: %+v", idea)
	}
	if strings.Contains(idea.Summary, "Use TOML, keep secrets") {
		t.Fatal("the checkpoint copies the reply")
	}
	d := cfg.Decision
	if cfg.Kind != brain.Decision || cfg.Title != "Config format: TOML" || d.By != brain.ByAgent || d.Why != "strict parsing catches typos" ||
		len(d.Rejected) != 1 || d.Evidence != "Use TOML." || !strings.Contains(cfg.Source, "model:test") {
		t.Fatalf("config decision: %+v %+v", cfg, d)
	}
	if errs.Title != "Error handling: errors tagged by stage" {
		t.Fatalf("error decision: %+v", errs)
	}
}

// The person accepting the agent's proposal makes it theirs, in place: no
// second node, nothing "replaced". Changing one makes a new decision of
// theirs that replaces the proposal.
func TestThePersonAcceptsOrChangesAProposal(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("Help me design the config", long, design)
	s.turn("ok, go with TOML. But errors should be tagged by database, not stage.", "Done.", extract.Distilled{
		Title:     "Config settled",
		Summary:   "TOML it is. Errors carry the database name.",
		Accepted:  []extract.Acceptance{{Proposal: 0, Evidence: "ok, go with TOML."}},
		Decisions: []extract.TurnDecision{{Topic: "Error handling", Choice: "errors tagged by database", Why: "one database fails at a time", By: "user"}},
	})
	if got := s.m.asked[1].Candidates; len(got) != 2 || got[0] != (extract.Candidate{Statement: "Config format: TOML", By: "agent"}) || got[1].Statement != "Error handling: errors tagged by stage" {
		t.Fatalf("the model wasn't shown the current decisions: %+v", got)
	}
	_, _, path := graph(t, home, ScratchSpace)
	if len(path) != 5 { // checkpoint, 2 proposals, checkpoint, the new error-handling choice
		t.Fatalf("path: %d nodes", len(path))
	}
	cfg := path[1]
	if d := cfg.Decision; cfg.Title != "Config format: TOML" || d.By != brain.ByUser || d.ProposedBy != brain.ByAgent || d.Accepted != "ok, go with TOML." {
		t.Fatalf("the proposal should be accepted in place: %+v %+v", cfg, d)
	}
	current := brain.CurrentDecisions(path)
	if len(current) != 2 || current[0].ID != cfg.ID {
		t.Fatalf("current decisions: %+v", current)
	}
	if current[1].Title != "Error handling: errors tagged by database" || current[1].Revises != path[2].ID {
		t.Fatalf("the change should replace the proposal: %+v", current[1])
	}
}

// The person keeping their own earlier choice ("keep the proposed stack")
// confirms it in place: it stays theirs, with no "proposed by", and records
// the sentence. Accepting one proposal of a reply leaves the others proposals.
func TestThePersonKeepsTheirOwnChoiceAndOneProposal(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("Build it with Next.js, Vercel, Supabase, Stripe and Resend. Help me evaluate this.", long, extract.Distilled{
		GraphName: "Freelancer SaaS", Title: "Direction review", Summary: "The stack holds. Claude suggests a branded free plan and a US-first launch.",
		Decisions: []extract.TurnDecision{
			{Topic: "Technology stack", Choice: "Next.js, Vercel, Supabase, Stripe, Resend", By: "user", Evidence: "Build it with Next.js, Vercel, Supabase, Stripe and Resend."},
			{Topic: "Free plan", Choice: "Branded free plan", By: "agent"},
			{Topic: "Geography", Choice: "US, UK and Canada", By: "agent"},
		},
	})
	s.turn("Keep the proposed technology stack. Start in the US, UK and Canada.", "Noted.", extract.Distilled{
		Title: "Stack and launch", Summary: "Stack kept. Launch in the US, UK and Canada.",
		Accepted: []extract.Acceptance{
			{Proposal: 0, Evidence: "Keep the proposed technology stack."},
			{Proposal: 2, Evidence: "Start in the US, UK and Canada."},
		},
	})
	if got := s.m.asked[1].Candidates; len(got) != 3 || got[0].By != "user" || got[1].By != "agent" {
		t.Fatalf("the model wasn't shown both sides' decisions: %+v", got)
	}
	_, _, path := graph(t, home, ScratchSpace)
	if len(path) != 5 { // checkpoint, 3 decisions, checkpoint: nothing duplicated
		t.Fatalf("path: %d nodes", len(path))
	}
	stack, free, geo := path[1].Decision, path[2].Decision, path[3].Decision
	if stack.By != brain.ByUser || stack.ProposedBy != "" || stack.Accepted != "Keep the proposed technology stack." {
		t.Fatalf("the person's own stack should be confirmed in place: %+v", stack)
	}
	if geo.By != brain.ByUser || geo.ProposedBy != brain.ByAgent || geo.Accepted != "Start in the US, UK and Canada." {
		t.Fatalf("the accepted proposal: %+v", geo)
	}
	if free.By != brain.ByAgent || free.Accepted != "" {
		t.Fatalf("a proposal the person didn't mention was accepted: %+v", free)
	}
}

// Restating the same choice while accepting it is a confirmation: the
// decision records the sentence, and no second node is made.
func TestRestatingTheSameChoiceConfirmsIt(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("Free plan for up to 2 clients. Help me evaluate this.", long, extract.Distilled{
		GraphName: "Freelancer SaaS", Title: "Direction review", Summary: "Free plan reviewed.",
		Decisions: []extract.TurnDecision{{Topic: "Free plan", Choice: "Up to 2 clients", By: "user", Evidence: "Free plan for up to 2 clients."}},
	})
	s.turn("I am happy with the free plan.", "Noted.", extract.Distilled{
		Title: "Free plan kept", Summary: "Free plan — Up to 2 clients (you confirmed).",
		Decisions: []extract.TurnDecision{{Topic: "Free plan", Choice: "Up to 2 clients", By: "user", Evidence: "I am happy with the free plan."}},
		Accepted:  []extract.Acceptance{{Proposal: 0, Evidence: "I am happy with the free plan."}},
	})
	_, _, path := graph(t, home, ScratchSpace)
	if len(path) != 3 {
		t.Fatalf("path: %d nodes", len(path))
	}
	if d := path[1].Decision; d.By != brain.ByUser || d.ProposedBy != "" || d.Accepted != "I am happy with the free plan." || d.Evidence != "Free plan for up to 2 clients." {
		t.Fatalf("the confirmation should be recorded in place, keeping the original sentence: %+v", d)
	}
}

// Graph v3's second turn, replayed. Restating the free plan and the pricing
// in other words confirms the original nodes in place: no new node, no
// "replaced". Dropping e-signing is a genuine change and replaces the MVP.
// The summary states what was saved, with no repeat described as new.
func TestEquivalentRestatementsConfirmTheOriginal(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("Free plan for up to 2 clients. Pro plan at $15/month or $144/year. MVP includes proposals with e-signing, invoices, PDF export and a client portal.", long, extract.Distilled{
		GraphName: "Freelancer SaaS", Title: "Direction review",
		Decisions: []extract.TurnDecision{
			{Topic: "Free plan limit", Choice: "2 clients", By: "user", Evidence: "Free plan for up to 2 clients."},
			{Topic: "Pricing", Choice: "$15/month, $144/year", By: "user", Evidence: "Pro plan at $15/month or $144/year."},
			{Topic: "MVP features", Choice: "Proposals with e-signing, invoices, PDF export, client portal", By: "user", Evidence: "MVP includes proposals with e-signing, invoices, PDF export and a client portal."},
		},
	})
	happy := "I am happy with the free plan and $15 Pro pricing."
	retain := "For the MVP, retain proposals, invoices, PDF export and the client portal."
	s.turn(happy+" "+retain, "Recorded.", extract.Distilled{
		Title:   "MVP and feature prioritization",
		Context: "Launch timing is still open.",
		Decisions: []extract.TurnDecision{
			{Topic: "MVP features", Choice: "Proposals, invoices, PDF export, client portal", By: "user", Evidence: retain},
			{Topic: "Free plan", Choice: "Free plan for up to 2 clients", By: "user", Evidence: happy},
			{Topic: "Pricing", Choice: "$15/month or $144/year", By: "user", Evidence: happy},
		},
		Accepted: []extract.Acceptance{{Proposal: 0, Evidence: happy}},
	})
	_, _, path := graph(t, home, ScratchSpace)
	var titles []string
	for _, n := range path {
		titles = append(titles, n.Title)
	}
	want := []string{
		"Direction review", "Free plan limit: 2 clients", "Pricing: $15/month, $144/year",
		"MVP features: Proposals with e-signing, invoices, PDF export, client portal",
		"MVP and feature prioritization", "MVP features: Proposals, invoices, PDF export, client portal",
	}
	if strings.Join(titles, " | ") != strings.Join(want, " | ") {
		t.Fatalf("path:\n%s\nwant:\n%s", strings.Join(titles, "\n"), strings.Join(want, "\n"))
	}
	// The originals keep their wording and sentence, and gain the confirmation.
	free, pricing, mvp, newMVP := path[1], path[2], path[3], path[5]
	if d := free.Decision; d.By != brain.ByUser || d.Evidence != "Free plan for up to 2 clients." || d.Accepted != happy {
		t.Fatalf("free plan should be confirmed in place: %+v", d)
	}
	if d := pricing.Decision; d.Choice != "Pricing: $15/month, $144/year" || d.Evidence != "Pro plan at $15/month or $144/year." || d.Accepted != happy {
		t.Fatalf("pricing should be confirmed in place: %+v", d)
	}
	cur := brain.CurrentDecisions(path)
	for _, n := range cur {
		if n.ID == mvp.ID {
			t.Fatal("the e-signing MVP should be replaced")
		}
		if n.Revises == pricing.ID || n.Revises == free.ID {
			t.Fatalf("a restatement replaced an original: %+v", n)
		}
	}
	if newMVP.Revises != mvp.ID {
		t.Fatalf("the MVP change should replace the old MVP: %+v", newMVP)
	}
	// The summary: what was saved, who made it, nothing skipped described as new.
	sum := path[4].Summary
	wantSum := "Launch timing is still open. " +
		"MVP features — Proposals, invoices, PDF export, client portal (you decided, replacing an earlier choice). " +
		"Free plan limit — 2 clients (you confirmed). " +
		"Pricing — $15/month, $144/year (you confirmed)."
	if sum != wantSum {
		t.Fatalf("summary:\n%s\nwant:\n%s", sum, wantSum)
	}
}

// A confirmation from a turn is anchored on that turn's checkpoint: the
// decision's file isn't edited, and a line continued from before the
// confirming turn doesn't see it.
func TestCapturedConfirmationsStayOnTheirLine(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("Pro plan at $15/month or $144/year.", long, extract.Distilled{GraphName: "Freelancer SaaS", Title: "Pricing",
		Decisions: []extract.TurnDecision{{Topic: "Pricing", Choice: "$15/month, $144/year", By: "user", Evidence: "Pro plan at $15/month or $144/year."}}})
	happy := "I am happy with the $15 Pro pricing."
	s.turn(happy, "Recorded.", extract.Distilled{Title: "Pricing settled",
		Decisions: []extract.TurnDecision{{Topic: "Pricing", Choice: "$15/month or $144/year", By: "user", Evidence: happy}}})
	sp, g, path := graph(t, home, ScratchSpace)
	pricing := path[1]
	if pricing.Decision.Accepted != happy {
		t.Fatalf("confirmed on its line: %+v", pricing.Decision)
	}
	if raw, _ := sp.Node(g.ID, pricing.ID); raw.Decision.Accepted != "" {
		t.Fatalf("the decision's file was edited: %+v", raw.Decision)
	}
	// Continue from the pricing decision itself: a line without the confirming turn.
	if _, err := sp.Activate(g.ID, pricing.ID); err != nil {
		t.Fatal(err)
	}
	other, _ := sp.ActivePath(g.ID)
	if d := other[len(other)-1].Decision; d.Accepted != "" {
		t.Fatalf("the confirmation reached a line without its turn: %+v", d)
	}
}

// A genuine pricing change replaces the old decision and is described as a
// change. The old decision isn't marked confirmed.
func TestAGenuinePricingChangeReplaces(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("Pro plan at $15/month.", long, extract.Distilled{GraphName: "Freelancer SaaS", Title: "Pricing",
		Decisions: []extract.TurnDecision{{Topic: "Pricing", Choice: "$15/month", By: "user", Evidence: "Pro plan at $15/month."}}})
	s.turn("Make it $19/month.", "Done.", extract.Distilled{Title: "Pricing change",
		Decisions: []extract.TurnDecision{{Topic: "Pricing", Choice: "$19/month", By: "user", Evidence: "Make it $19/month."}}})
	_, _, path := graph(t, home, ScratchSpace)
	if len(path) != 4 {
		t.Fatalf("path: %d nodes", len(path))
	}
	old, next := path[1], path[3]
	if next.Title != "Pricing: $19/month" || next.Revises != old.ID || old.Decision.Accepted != "" {
		t.Fatalf("the change should replace the old pricing: old %+v, new %+v", old.Decision, next)
	}
	if want := "Pricing — $19/month (you decided, replacing an earlier choice)."; path[2].Summary != want {
		t.Fatalf("summary %q, want %q", path[2].Summary, want)
	}
}

// The person restating the agent's proposal in other words accepts it in
// place. The agent restating a decision adds nothing, and the summary
// doesn't mention it.
func TestRestatingAProposalAcceptsIt(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("Help me host it.", long, extract.Distilled{GraphName: "Freelancer SaaS", Title: "Hosting",
		Decisions: []extract.TurnDecision{{Topic: "Hosting", Choice: "Vercel", By: "agent", Evidence: "Host it on Vercel."}}})
	s.turn("Deploy it on Vercel.", "Sure, Vercel it is.", extract.Distilled{Title: "Hosting settled",
		Decisions: []extract.TurnDecision{
			{Topic: "Deploy target", Choice: "Vercel", By: "user", Evidence: "Deploy it on Vercel."},
			{Topic: "Hosting platform", Choice: "Vercel", By: "agent", Evidence: "Sure, Vercel it is."},
		}})
	_, _, path := graph(t, home, ScratchSpace)
	if len(path) != 3 {
		t.Fatalf("path: %d nodes", len(path))
	}
	if d := path[1].Decision; d.By != brain.ByUser || d.ProposedBy != brain.ByAgent || d.Accepted != "Deploy it on Vercel." || d.Evidence != "Host it on Vercel." {
		t.Fatalf("the proposal should be accepted in place, keeping its sentence: %+v", d)
	}
	if want := "Hosting — Vercel (you accepted the assistant's proposal)."; path[2].Summary != want {
		t.Fatalf("summary %q, want %q", path[2].Summary, want)
	}
}

// When the person states their own choice on a topic, an acceptance of the
// agent's proposal on it in the same message doesn't count.
func TestAStatedChoiceBeatsAnAcceptance(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("Help me design the config", long, design)
	s.turn("Config: let's go with YAML after all.", "Done.", extract.Distilled{
		Title:     "Config",
		Summary:   "YAML.",
		Accepted:  []extract.Acceptance{{Proposal: 0, Evidence: "Config: let's go with YAML after all."}},
		Decisions: []extract.TurnDecision{{Topic: "Config format", Choice: "YAML", By: "user"}},
	})
	_, _, path := graph(t, home, ScratchSpace)
	if d := path[1].Decision; d.By != brain.ByAgent || d.Accepted != "" {
		t.Fatalf("the TOML proposal shouldn't be accepted: %+v", d)
	}
	cur := brain.CurrentDecisions(path)
	if last := cur[len(cur)-1]; last.Title != "Config format: YAML" || last.Revises != path[1].ID {
		t.Fatalf("YAML should replace the proposal: %+v", last)
	}
}

// The agent can't overrule what the person decided: its different choice is
// kept beside theirs, as a proposal. When the person then changes their mind,
// their new choice replaces their old one.
func TestTheAgentCantOverruleThePerson(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("Use YAML for the config", long, extract.Distilled{Title: "Config", Summary: "YAML.",
		Decisions: []extract.TurnDecision{{Topic: "Config format", Choice: "YAML", By: "user"}}})
	s.turn("What next?", long, extract.Distilled{Title: "Next", Summary: "TOML would be stricter.",
		Decisions: []extract.TurnDecision{{Topic: "Config format", Choice: "TOML", By: "agent"}}})
	_, _, path := graph(t, home, ScratchSpace)
	cur := brain.CurrentDecisions(path)
	if len(cur) != 2 || cur[0].Title != "Config format: YAML" || cur[0].Decision.By != brain.ByUser ||
		cur[1].Title != "Config format: TOML" || cur[1].Decision.By != brain.ByAgent || cur[1].Revises != "" {
		t.Fatalf("both should stand, the person's untouched: %+v", cur)
	}
	s.turn("Fine, use JSON instead", long, extract.Distilled{Title: "Config again", Summary: "JSON.",
		Decisions: []extract.TurnDecision{{Topic: "Config format", Choice: "JSON", By: "user"}}})
	_, _, path = graph(t, home, ScratchSpace)
	cur = brain.CurrentDecisions(path)
	if len(cur) != 2 || cur[1].Title != "Config format: JSON" || cur[1].Revises != path[1].ID {
		t.Fatalf("the person's new choice should replace their old one: %+v", cur)
	}
}

// Pasted text comes wrapped in tags: the prompt is what's inside.
func TestPastedPromptsAreUnwrapped(t *testing.T) {
	if got := CleanPrompt("<pasted_content id=\"647c\">\nBuild a SaaS.\n</pasted_content id=\"647c\">"); got != "Build a SaaS." {
		t.Fatalf("got %q", got)
	}
}

// Without the model, the checkpoint still has a heading and a short summary:
// the reply's opening paragraph, not the whole reply. No decisions are made up.
func TestWithoutAModelTheCheckpointIsShort(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.m.err = extract.ErrNoModel
	s.turn("Help me design the config", "Use a strict TOML file.\n\n"+long)
	_, g, path := graph(t, home, ScratchSpace)
	if g.Name != "Help me design the config" || len(path) != 1 || path[0].Summary != "Use a strict TOML file." {
		t.Fatalf("graph %q: %+v", g.Name, path)
	}
}

// Quick questions don't make a graph. Once a session has one, every turn is
// saved, short or not.
func TestAQuickQuestionMakesNoGraph(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("what's 2+2?", "4")
	if spaces, _ := brain.ListSpaces(home); len(spaces) != 0 || len(s.m.asked) != 0 {
		t.Fatal("a quick question was saved")
	}
	s.turn("Now help me plan a pricing model", long, extract.Distilled{Title: "Pricing", Summary: "Per seat."})
	s.turn("and annual?", "Two months free.", extract.Distilled{Title: "Annual plan", Summary: "Two months free."})
	if _, _, path := graph(t, home, ScratchSpace); len(path) != 2 {
		t.Fatalf("path: %+v", path)
	}
}

// Sessions in a folder go to a space named after it. Two sessions about the
// same thing get two graphs.
func TestFolderSpacesAndNameClashes(t *testing.T) {
	home := t.TempDir()
	for _, cwd := range []string{"/Users/me/code/pgbak", "/Users/me/code/pgbak/"} {
		s := newSess(t, home, cwd)
		s.turn("Design the config", long, extract.Distilled{GraphName: "pgbak config", Title: "Config", Summary: "TOML."})
	}
	s, _ := brain.FindSpace(home, "pgbak")
	gs, _ := s.Graphs()
	var names []string
	for _, g := range gs {
		names = append(names, g.Name)
	}
	if strings.Join(names, ",") != "pgbak config,pgbak config (2)" {
		t.Fatalf("graphs = %v", names)
	}
}

// Notifications from background tasks aren't the user's prompts.
func TestNotificationsAreNotPrompts(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.m.replies = []extract.Distilled{{Title: "Migration plan", Summary: "Two steps."}}
	s.send(event.Prompt, event.PromptPayload{Text: "Plan the migration"})
	s.send(event.Prompt, event.PromptPayload{Text: "<task-notification>build done</task-notification>"})
	s.send(event.TurnEnd, event.TurnEndPayload{Summary: long})
	if err := Work(context.Background(), home, s.id, s.m.distill, nil, nil); err != nil {
		t.Fatal(err)
	}
	if s.m.asked[0].Prompt != "Plan the migration" {
		t.Fatalf("asked %q", s.m.asked[0].Prompt)
	}
}

// When the user continues the graph from an earlier node, the session is
// behind: it stops saving rather than writing into the new branch.
func TestABehindSessionStopsSaving(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("Design the config", long, extract.Distilled{Title: "Config", Summary: "TOML."})
	s.turn("And errors?", long, extract.Distilled{Title: "Errors", Summary: "By stage."})
	sp, g, path := graph(t, home, ScratchSpace)
	if _, err := sp.Activate(g.ID, path[0].ID); err != nil {
		t.Fatal(err)
	}
	s.turn("And retention?", long, extract.Distilled{Title: "Retention", Summary: "30 days."})
	s.turn("And logging?", long, extract.Distilled{Title: "Logging", Summary: "slog."})
	if nodes, _ := sp.Nodes(g.ID); len(nodes) != 2 {
		t.Fatalf("a behind session saved: %d nodes", len(nodes))
	}
}

// A forgotten graph isn't brought back by the session that made it.
func TestAForgottenGraphStaysForgotten(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("Design the config", long, extract.Distilled{Title: "Config", Summary: "TOML."})
	sp, g, _ := graph(t, home, ScratchSpace)
	if err := sp.ForgetGraph(g.ID); err != nil {
		t.Fatal(err)
	}
	s.turn("And errors?", long, extract.Distilled{Title: "Errors", Summary: "By stage."})
	if gs, _ := sp.Graphs(); len(gs) != 0 {
		t.Fatalf("graphs = %v", gs)
	}
}

// Importing a past session queues its turns like the hooks would have.
func TestImportingASession(t *testing.T) {
	home := t.TempDir()
	id := Session{"claude-code", "import-x"}
	err := Enqueue(home, id, "", []Turn{
		{Prompt: "<system-reminder>x</system-reminder>Design the config", Reply: long},
		{Prompt: "<task-notification>done</task-notification>", Reply: "ok"},
	})
	if err != nil {
		t.Fatal(err)
	}
	m := &model{replies: []extract.Distilled{design}}
	if err := Work(context.Background(), home, id, m.distill, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, g, path := graph(t, home, ScratchSpace); g.Name != design.GraphName || len(path) != 3 || len(m.asked) != 1 {
		t.Fatalf("graph %q, %d nodes, asked %d", g.Name, len(path), len(m.asked))
	}
}

func TestSpaceName(t *testing.T) {
	for cwd, want := range map[string]string{
		scratch:                    ScratchSpace,
		"":                         ScratchSpace,
		"/":                        ScratchSpace,
		"/Users/me/code/pgbak":     "pgbak",
		"/Users/me/code/pgbak/cmd": "cmd",
	} {
		if got := SpaceName(cwd); got != want {
			t.Errorf("SpaceName(%q) = %q, want %q", cwd, got, want)
		}
	}
}

// A captured Claude Code session on a graph someone explores from: the
// session goes on saving to its own branch, never to the explored one. When
// another branch is selected it keeps its branch (now live) and the head
// stays put. Parked, it stops saving, like a behind session, and nothing is
// written.
func TestACapturedSessionKeepsItsBranch(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("Design the config", long, extract.Distilled{GraphName: "Backup CLI", Title: "Config", Summary: "TOML."})
	sp, g, path := graph(t, home, ScratchSpace)
	at := path[len(path)-1]

	x, err := sp.Explore(g.ID, at.ID, "YAML instead", "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sp.AddAs(g.ID, x.Key, brain.Node{Title: "YAML", Summary: "marker-yaml"}); err != nil {
		t.Fatal(err)
	}
	s.turn("And errors?", long, extract.Distilled{Title: "Errors", Summary: "By stage."})
	_, _, path = graph(t, home, ScratchSpace)
	if last := path[len(path)-1]; last.Title != "Errors" || last.Parent != at.ID {
		t.Fatalf("the session's turn went to %+v", last)
	}
	info, _ := sp.Branches(g.ID)
	for _, b := range info.Branches {
		if b.ID == x.Branch.ID && b.Tip == at.ID {
			t.Fatal("the explored branch didn't get its own write")
		}
	}

	// The alternative is selected: the session's branch is live and takes its
	// next turn, without moving the head.
	if _, err := sp.SelectBranch(g.ID, x.Branch.ID, ""); err != nil {
		t.Fatal(err)
	}
	head, _ := sp.Graph(g.ID)
	s.turn("And retention?", long, extract.Distilled{Title: "Retention", Summary: "30 days."})
	now, _ := sp.Graph(g.ID)
	if now.Head != head.Head {
		t.Fatal("a live branch's capture moved the head")
	}
	nodes, _ := sp.Nodes(g.ID)
	count := len(nodes)

	// Parked: the session stops, and saves nothing more.
	main := ""
	info, _ = sp.Branches(g.ID)
	for _, b := range info.Branches {
		if b.Status == brain.Live && b.ID != x.Branch.ID {
			main = b.ID
		}
	}
	if _, err := sp.ParkBranch(g.ID, main, ""); err != nil {
		t.Fatal(err)
	}
	s.turn("And logging?", long, extract.Distilled{Title: "Logging", Summary: "slog."})
	if _, err := sp.ResumeBranch(g.ID, main); err != nil {
		t.Fatal(err)
	}
	s.turn("And metrics?", long, extract.Distilled{Title: "Metrics", Summary: "none."})
	if nodes, _ := sp.Nodes(g.ID); len(nodes) != count {
		t.Fatalf("a stopped session saved: %d nodes, was %d", len(nodes), count)
	}
}

// "Explore from here" on a captured graph opens a Claude Code session whose
// first message carries the new branch's chat key. The hooks adopt the key:
// the session saves on the explored branch of the same graph, never in a
// graph of its own, and the head stays where it was.
func TestAnExploredSessionSavesOnItsBranch(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("Design the config", long, extract.Distilled{GraphName: "Backup CLI", Title: "Config", Summary: "TOML."})
	s.turn("And errors?", long, extract.Distilled{Title: "Errors", Summary: "By stage."})
	sp, g, path := graph(t, home, ScratchSpace)
	fork := path[0]

	x, err := sp.Explore(g.ID, fork.ID, "YAML instead", "web")
	if err != nil {
		t.Fatal(err)
	}
	seed, link, app := ExploreChat(home, sp, g.ID, x)
	if app != "code" || !strings.HasPrefix(link, "claude://code/new?q=") || strings.Contains(link, "folder=") {
		t.Fatalf("app %q, link %q", app, link) // a scratch session's folder is gone: no folder
	}
	if !strings.Contains(seed, x.Key) || !strings.Contains(seed, "don't call alog's checkpoint") {
		t.Fatalf("seed: %s", seed)
	}

	e := newSess(t, home, scratch+"-2")
	e.turn(`<pasted_content id="a1">`+seed+`</pasted_content>`, long, extract.Distilled{GraphName: "Backup CLI", Title: "YAML config", Summary: "marker-yaml"})
	e.turn("And comments?", long, extract.Distilled{Title: "Comments", Summary: "marker-comments"})

	_, g2, _ := graph(t, home, ScratchSpace) // still one graph
	if g2.Head != g.Head {
		t.Fatalf("the explored session moved the head: %s → %s", g.Head, g2.Head)
	}
	info, _ := sp.Branches(g.ID)
	var tip string
	for _, b := range info.Branches {
		if b.ID == x.Branch.ID {
			tip = b.Tip
		}
	}
	p, err := sp.Path(g.ID, tip)
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, n := range p {
		titles = append(titles, n.Title)
	}
	if got := strings.Join(titles, " > "); got != "Config > YAML config > Comments" {
		t.Fatalf("explored branch: %s", got)
	}

	// The original session keeps saving on main.
	s.turn("And retention?", long, extract.Distilled{Title: "Retention", Summary: "30 days."})
	if _, _, path := graph(t, home, ScratchSpace); path[len(path)-1].Title != "Retention" || path[len(path)-2].Title != "Errors" {
		t.Fatalf("main: %+v", path[len(path)-1])
	}
}

// A seed with a key alog doesn't know is ordinary text: the session gets its
// own graph as before.
func TestAnUnknownSeedKeyIsIgnored(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	s.turn("Its chat key is `ak0000000000000000`. Design the config", long, extract.Distilled{GraphName: "Backup CLI", Title: "Config", Summary: "TOML."})
	if _, g, path := graph(t, home, ScratchSpace); g.Name != "Backup CLI" || len(path) != 1 {
		t.Fatalf("graph %q, %d nodes", g.Name, len(path))
	}
}

// A turn the agent already saved with alog's own tools isn't saved again by
// the hooks, with or without a key.
func TestATurnSavedWithAlogToolsIsNotSavedTwice(t *testing.T) {
	home := t.TempDir()
	s := newSess(t, home, scratch)
	saved := false
	read := func(Turn) Reading { return Reading{Saved: saved} }
	run := func(prompt string, d extract.Distilled) {
		t.Helper()
		if !saved {
			s.m.replies = append(s.m.replies, d)
		}
		s.send(event.Prompt, event.PromptPayload{Text: prompt})
		if s.send(event.TurnEnd, event.TurnEndPayload{Summary: long}) {
			if err := Work(context.Background(), home, s.id, s.m.distill, read, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	saved = true
	run("Design the config", extract.Distilled{GraphName: "Backup CLI", Title: "Config", Summary: "TOML."})
	if sp, err := brain.FindSpace(home, ScratchSpace); err == nil {
		if gs, _ := sp.Graphs(); len(gs) != 0 {
			t.Fatalf("a tool-saved turn made a graph: %v", gs)
		}
	}
	saved = false
	run("And errors?", extract.Distilled{GraphName: "Backup CLI", Title: "Errors", Summary: "By stage."})
	saved = true
	run("And retention?", extract.Distilled{Title: "Retention", Summary: "30 days."})
	if _, _, path := graph(t, home, ScratchSpace); len(path) != 1 || path[0].Title != "Errors" || len(s.m.asked) != 1 {
		t.Fatalf("path: %+v, model asked %d times", path, len(s.m.asked))
	}
}

// A graph made in Claude Desktop (no captured session) still explores in a
// Claude Desktop chat.
func TestExploringADesktopGraphOpensDesktop(t *testing.T) {
	home := t.TempDir()
	sp, _ := brain.NewSpace(home, "ideas")
	g, _ := sp.NewGraph("pricing", "")
	a, _ := sp.Add(g.ID, brain.Node{Title: "A"})
	if _, err := sp.IssueKey(g.ID, a.ID, "mcp"); err != nil {
		t.Fatal(err)
	}
	x, err := sp.Explore(g.ID, a.ID, "", "web")
	if err != nil {
		t.Fatal(err)
	}
	if seed, link, app := ExploreChat(home, sp, g.ID, x); app != "desktop" || !strings.HasPrefix(link, "claude://claude.ai/new?q=") || !strings.Contains(seed, x.Key) {
		t.Fatalf("app %q, link %q", app, link)
	}
}

// A captured session in a real folder explores in that folder.
func TestAnExploredSessionOpensInItsFolder(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	s := newSess(t, home, dir)
	s.turn("Design the config", long, extract.Distilled{GraphName: "Backup CLI", Title: "Config", Summary: "TOML."})
	sp, g, path := graph(t, home, SpaceName(dir))
	x, err := sp.Explore(g.ID, path[0].ID, "", "web")
	if err != nil {
		t.Fatal(err)
	}
	if _, link, app := ExploreChat(home, sp, g.ID, x); app != "code" || !strings.HasSuffix(link, "&folder="+strings.ReplaceAll(url.QueryEscape(dir), "+", "%20")) {
		t.Fatalf("app %q, link %q", app, link)
	}
}
