package main

import (
	"testing"
	"time"

	"alog/internal/engine"
	"alog/internal/event"
)

func TestPickSession(t *testing.T) {
	eng, err := engine.Init(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pickSession(eng.Store, ""); err == nil {
		t.Error("no sessions: want an error")
	}
	send := func(session string, kind event.Kind, at time.Time) {
		t.Helper()
		if err := eng.Handle(event.Event{Agent: "a", Session: session, Kind: kind, TS: at}); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	send("stale-open", event.Prompt, now.Add(-5*time.Hour)) // open but long idle
	send("done", event.Prompt, now.Add(-time.Hour))
	send("done", event.TurnEnd, now.Add(-time.Hour))

	s, err := pickSession(eng.Store, "")
	if err != nil || s.Session != "done" {
		t.Errorf("with no active open turn, want the most recent session: %+v %v", s.Session, err)
	}
	send("live", event.Prompt, now.Add(-time.Minute))
	if s, _ := pickSession(eng.Store, ""); s.Session != "live" || !s.Open {
		t.Errorf("want the active open session, got %+v", s.Session)
	}
	if s, _ := pickSession(eng.Store, "stale-open"); s.Session != "stale-open" {
		t.Errorf("ALOG_SESSION should win, got %+v", s.Session)
	}
	if _, err := pickSession(eng.Store, "nope"); err == nil {
		t.Error("unknown ALOG_SESSION should fail")
	}
}
