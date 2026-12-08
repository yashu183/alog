package main

import (
	"strings"
	"testing"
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
