package mcp

import (
	"bufio"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"alog/internal/event"
)

func run(t *testing.T, input string, log LogFunc) []map[string]any {
	t.Helper()
	var out strings.Builder
	if err := Serve(strings.NewReader(input), &out, "test", log); err != nil {
		t.Fatal(err)
	}
	var resps []map[string]any
	sc := bufio.NewScanner(strings.NewReader(out.String()))
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("bad response line %q: %v", sc.Text(), err)
		}
		resps = append(resps, m)
	}
	return resps
}

func TestSession(t *testing.T) {
	var got []event.DecisionPayload
	log := func(d event.DecisionPayload) (string, error) {
		if d.What == "fail" {
			return "", errors.New("boom")
		}
		got = append(got, d)
		return "recorded", nil
	}
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"log_decision","arguments":{"what":"Use SQLite","why":"single user","alternatives":[{"option":"Postgres","rejected_because":"needs a server"}],"reversible":true,"source":"model:spoof"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"log_decision","arguments":{"why":"no what"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"log_decision","arguments":{"what":"fail"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"other","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":"seven","method":"resources/list"}`,
		`not json`,
		`{"jsonrpc":"2.0","id":8,"method":"ping"}`,
	}, "\n")
	r := run(t, input, log)
	if len(r) != 9 { // every request except the notification
		t.Fatalf("got %d responses: %v", len(r), r)
	}

	init := r[0]["result"].(map[string]any)
	if init["protocolVersion"] != "2025-03-26" || init["capabilities"].(map[string]any)["tools"] == nil {
		t.Errorf("initialize = %v", init)
	}
	tools := r[1]["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != ToolName {
		t.Errorf("tools/list = %v", tools)
	}

	ok := r[2]["result"].(map[string]any)
	if ok["isError"] != false || len(got) != 1 {
		t.Fatalf("log_decision = %v, got %v", ok, got)
	}
	d := got[0]
	if d.What != "Use SQLite" || d.Alternatives[0].Option != "Postgres" || d.Reversible == nil || !*d.Reversible || d.Source != "" {
		t.Errorf("decision = %+v (source must be cleared)", d)
	}

	for i, want := range []bool{true, true} { // missing "what", logging failed
		if res := r[3+i]["result"].(map[string]any); res["isError"] != want {
			t.Errorf("response %d = %v", 4+i, res)
		}
	}
	if r[5]["error"] == nil || r[6]["error"] == nil || r[6]["id"] != "seven" {
		t.Errorf("unknown tool / method should be JSON-RPC errors: %v %v", r[5], r[6])
	}
	if r[7]["error"].(map[string]any)["code"].(float64) != -32700 {
		t.Errorf("parse error = %v", r[7])
	}
	if r[8]["result"] == nil {
		t.Errorf("ping = %v", r[8])
	}

	// Unknown protocol versions get the latest one.
	r = run(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`, log)
	if r[0]["result"].(map[string]any)["protocolVersion"] != LatestVersion {
		t.Errorf("fallback version = %v", r[0])
	}
}
