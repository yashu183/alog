package brain

import (
	"strings"
	"testing"
)

// saasGraph rebuilds the "SaaS from scratch" graph from Claude Desktop
// testing: four freelancer decisions, a checkpoint, the pivot to agencies,
// three revised decisions, and a checkpoint at the head.
func saasGraph(t *testing.T) (s *Space, gid string, freelancerPlan, agencyPlan Node) {
	t.Helper()
	s = newSpace(t)
	g, err := s.NewGraph("SaaS from scratch", "")
	if err != nil {
		t.Fatal(err)
	}
	parent := ""
	decide := func(title, choice string, rejected ...string) {
		n, err := s.Add(g.ID, Node{Parent: parent, Kind: Decision, Title: title, Decision: &Choice{Choice: choice, Rejected: rejected}})
		if err != nil {
			t.Fatal(err)
		}
		parent = n.ID
	}
	checkpoint := func(title, summary string) Node {
		n, err := s.Add(g.ID, Node{Parent: parent, Kind: Idea, Title: title, Summary: summary})
		if err != nil {
			t.Fatal(err)
		}
		parent = n.ID
		return n
	}
	decide("Audience: freelancers", "Target solo freelancers (designers, devs, consultants) first, solving proposals, invoicing and client follow-ups.")
	decide("Pricing: freemium + $15 Pro", "Free tier up to 2 active clients, Pro at $15/mo ($144/yr) with unlimited clients.")
	decide("Stack: Next.js + Supabase", "Build on Next.js (TypeScript) on Vercel, Supabase for Postgres/auth/storage, Stripe Billing, Resend for email.")
	decide("MVP: proposals, invoices, portal", "MVP ships proposals with e-sign, invoices paid via Stripe Connect with PDF export, and a client portal plus outstanding-money dashboard.",
		"Automatic follow-up reminder emails in v1")
	freelancerPlan = checkpoint("Freelancer plan complete", "Freelancer SaaS plan: solo freelancers, freemium (2 clients free) with $15/mo Pro, Next.js + Supabase + Stripe + Resend, MVP of proposals with e-sign, Stripe-paid invoices, and client portal/dashboard. Follow-up reminders deferred.")
	decide("Audience pivot: small agencies", "Switch the target audience from solo freelancers to small agencies of 5–50 people.", "Staying with solo freelancers")
	decide("Pricing revised: $49 + $12/seat", "Replace freemium with $49/mo base including 3 seats, $12 per extra seat, and a 14-day trial.", "Keep freemium + $15/mo")
	decide("Stack kept, add orgs", "Keep Next.js + Supabase + Stripe + Resend and add an organizations/members model with per-org row-level security.")
	decide("MVP revised for agencies", "MVP keeps proposals + e-sign, invoices, and client portal/dashboard, and adds team seats with roles and internal proposal approvals.",
		"Bring back auto follow-ups in v1")
	agencyPlan = checkpoint("Agency plan after pivot", "Pivoted from solo freelancers to small agencies (5–50). Pricing now $49/mo incl. 3 seats + $12/extra seat, 14-day trial, no free tier. Stack unchanged (Next.js, Supabase, Stripe, Resend) plus org/member model with RLS. MVP: proposals + e-sign, Stripe invoices, client portal/dashboard, team seats + roles, internal proposal approvals. Auto follow-ups still deferred.")
	return s, g.ID, freelancerPlan, agencyPlan
}

func choices(list []Suggestion) []string {
	var out []string
	for _, x := range list {
		out = append(out, x.Choice.Choice)
	}
	return out
}

// The six suggestions the local model made on that graph, and what happens
// to each now.
func TestSuggestionsThatRepeatThePathAreDropped(t *testing.T) {
	s, gid, freelancerPlan, agencyPlan := saasGraph(t)

	got, err := s.Suggest(gid, agencyPlan.ID, []Suggestion{
		// Repeats "Audience pivot: small agencies" in other words.
		{Choice: Choice{Choice: "Pivoted from solo freelancers to small agencies (5–50)."}},
		// The pricing sentence, whole now that "incl." doesn't split it. It
		// repeats "Pricing revised" but says "no free tier" where the decision
		// says "Replace freemium": a negation the decision doesn't have, so it
		// is kept (erring towards keeping) for the user to dismiss.
		{Choice: Choice{Choice: "Pricing now $49/mo incl. 3 seats + $12/extra seat, 14-day trial, no free tier."}},
		// The same price without the negation: a repeat.
		{Choice: Choice{Choice: "$49/mo incl. 3 seats + $12/extra seat, 14-day trial."}},
		// Repeats "Stack kept, add orgs".
		{Choice: Choice{Choice: "Stack unchanged (Next.js, Supabase, Stripe, Resend) plus org/member model with RLS."}},
		// New: a different price is a new decision, not a repeat.
		{Choice: Choice{Choice: "Pricing now $59/mo incl. 3 seats + $12/extra seat, 14-day trial."}},
		// New: brings back an option an earlier decision rejected.
		{Choice: Choice{Choice: "Bring back auto follow-ups in v1."}},
		// New: nothing on the path says it.
		{Choice: Choice{Choice: "Name the product Ledgerly."}},
		// New: reverses the free tier, sharing few words with the pricing decision.
		{Choice: Choice{Choice: "Offer a free tier for agencies under 5 people."}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Pricing now $49/mo incl. 3 seats + $12/extra seat, 14-day trial, no free tier.",
		"Pricing now $59/mo incl. 3 seats + $12/extra seat, 14-day trial.",
		"Bring back auto follow-ups in v1.",
		"Name the product Ledgerly.",
		"Offer a free tier for agencies under 5 people.",
	}
	if strings.Join(choices(got), "|") != strings.Join(want, "|") {
		t.Fatalf("kept:\n got %q\nwant %q", choices(got), want)
	}

	// From the freelancer checkpoint, which is on the active path: decisions up
	// to the head count, so the later pivot's repeat is dropped as well.
	got, err = s.Suggest(gid, freelancerPlan.ID, []Suggestion{
		{Choice: Choice{Choice: "Switch the audience from solo freelancers to small agencies of 5–50 people."}},
		// "Follow-up reminders deferred" matches only an option an earlier
		// decision rejected. Rejected options aren't compared (that would also
		// drop a suggestion that brings one back), so it stays for the user.
		{Choice: Choice{Choice: "Follow-up reminders deferred"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(choices(got), "|") != "Follow-up reminders deferred" {
		t.Fatalf("kept from the freelancer checkpoint: %q", choices(got))
	}
}

func TestRepeatsNeedsMostWordsAndEveryNumber(t *testing.T) {
	known := []Node{{ID: "n1", Kind: Decision, Title: "Pricing revised: $49 + $12/seat",
		Decision: &Choice{Choice: "Replace freemium with $49/mo base including 3 seats, $12 per extra seat, and a 14-day trial."}}}
	for choice, want := range map[string]bool{
		"$49/mo with 3 seats and $12 per extra seat": true,
		"$49/mo with 4 seats and $12 per extra seat": false, // a number changed
		"Use usage-based pricing":                    false,
		"Pricing":                                    false, // one word says nothing
		"No 14-day trial":                            false, // "no" counts: a reversal isn't a repeat
	} {
		if got := Repeats(choice, known) != nil; got != want {
			t.Errorf("Repeats(%q) = %v, want %v", choice, got, want)
		}
	}
}

// The header tells the model that a later decision replacing an earlier one
// is the current one. The fingerprint comes from the nodes only, so this
// wording didn't change any.
func TestContextSaysLaterDecisionsOverride(t *testing.T) {
	s, gid, _, _ := saasGraph(t)
	p, err := s.Context(gid, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Later decisions override earlier ones they explicitly replace or change.",
		"no longer current",
		"Earlier decisions that nothing later replaces still hold.",
		"## 1. Audience: freelancers", // history is still there
		"## 7. Pricing revised: $49 + $12/seat",
	} {
		if !strings.Contains(p.Markdown, want) {
			t.Errorf("context lacks %q", want)
		}
	}
	if p.Fingerprint != Fingerprint(p.Path) {
		t.Error("the fingerprint isn't the path's")
	}
	empty, _ := s.NewGraph("empty", "")
	if p, _ := s.Context(empty.ID, ""); strings.Contains(p.Markdown, "override") {
		t.Error("a new graph has nothing to override")
	}
}

// Pins the fingerprint of a fixed path, so a change to what it covers shows up.
func TestFingerprintIsUnchanged(t *testing.T) {
	path := []Node{
		{ID: "n1", Kind: Decision, Title: "Pricing", Decision: &Choice{Choice: "Charge per seat", Rejected: []string{"flat fee"}, Why: "teams grow"}},
		{ID: "n2", Parent: "n1", Kind: Idea, Title: "Plan", Summary: "Seats it is.", Questions: []string{"Bundles?"}},
	}
	if got := Fingerprint(path); got != "cb49b75bcdaa5964" {
		t.Errorf("fingerprint %s", got)
	}
}
