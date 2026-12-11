package extract

import (
	"strings"
	"testing"
)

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
