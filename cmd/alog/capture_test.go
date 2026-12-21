package main

import (
	"strings"
	"testing"

	"alog/internal/config"
)

func TestSavedWithAlog(t *testing.T) {
	for tools, want := range map[string]bool{
		"":                                       false,
		"Bash,Read":                              false,
		"mcp__alog__context":                     false,
		"mcp__alog__log_decision":                false,
		"Bash,mcp__alog__checkpoint":             true,
		"mcp__alog__decide":                      true,
		"mcp__alog__new_graph,mcp__alog__decide": true,
	} {
		var list []string
		if tools != "" {
			list = strings.Split(tools, ",")
		}
		if got := savedWithAlog(list); got != want {
			t.Errorf("savedWithAlog(%q) = %v", tools, got)
		}
	}
}

// alog mode shows the mode, sets it in alog's home config, asks for
// restarts on a change, and refuses anything but auto or manual.
func TestModeCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ALOG_HOME", home)
	out := captureStdout(t, func() {
		if err := cmdMode(nil); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "mode: auto") {
		t.Fatalf("default: %q", out)
	}
	out = captureStdout(t, func() {
		if err := cmdMode([]string{"manual"}); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "mode: manual (was auto)") || !strings.Contains(out, "Restart Claude Desktop") {
		t.Fatalf("set manual: %q", out)
	}
	if cfg, err := config.Load(home); err != nil || cfg.Mode != config.ModeManual {
		t.Fatalf("saved mode: %+v %v", cfg, err)
	}
	out = captureStdout(t, func() {
		if err := cmdMode([]string{"manual"}); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "already manual") || strings.Contains(out, "Restart") {
		t.Fatalf("no change: %q", out)
	}
	if err := cmdMode([]string{"sometimes"}); err == nil {
		t.Fatal("bad mode accepted")
	}
	if err := cmdMode([]string{"auto", "manual"}); err == nil {
		t.Fatal("two modes accepted")
	}
}
