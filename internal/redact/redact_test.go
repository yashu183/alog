package redact

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestString(t *testing.T) {
	cases := []struct{ in, want string }{
		{"key AKIAIOSFODNN7EXAMPLE here", "key [REDACTED:aws-key] here"},
		{"export ANTHROPIC_API_KEY=sk-ant-api03-abcdefghijklmnopqrstuvwxyz", "export ANTHROPIC_API_KEY=[REDACTED:api-key]"},
		{"token ghp_" + strings.Repeat("a", 36), "token [REDACTED:github-token]"},
		{"Authorization: Bearer abcdefghijklmnopqrstuvwx", "Authorization: Bearer [REDACTED:bearer]"},
		{"postgres://app:hunter22@db:5432/app", "postgres://app:[REDACTED:url-password]@db:5432/app"},
		{`password = "hunter22"`, `password = "[REDACTED:secret]"`},
		{"DB_PASSWORD=correcthorse", "DB_PASSWORD=[REDACTED:secret]"},
		{"-----BEGIN RSA PRIVATE KEY-----\nMIIE\nabc\n-----END RSA PRIVATE KEY-----", "[REDACTED:private-key]"},
		// Not secrets.
		{"max_tokens=4096", "max_tokens=4096"},
		{"use a token bucket for rate limiting", "use a token bucket for rate limiting"},
		{"see https://example.com/a:b", "see https://example.com/a:b"},
	}
	for _, c := range cases {
		if got := String(c.in); got != c.want {
			t.Errorf("String(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

func TestJSONStaysValid(t *testing.T) {
	in := map[string]any{
		"command": "curl -H 'Authorization: Bearer abcdefghijklmnopqrstuvwx' https://api",
		"content": "api_key: \"sk-proj-abcdefghijklmnopqrstuvwxyz\"\npassword=\"hunter22\"\n",
		"env":     map[string]string{"GITHUB_TOKEN": "ghp_" + strings.Repeat("b", 36), "secret": "s3cr3t-value"},
	}
	raw, _ := json.Marshal(in)
	out := JSON(raw)
	if !json.Valid(out) {
		t.Fatalf("invalid JSON: %s", out)
	}
	for _, leak := range []string{"abcdefghijklmnopqrstuvwx", "hunter22", "bbbbbbbb", "s3cr3t-value"} {
		if strings.Contains(string(out), leak) {
			t.Errorf("leaked %q in %s", leak, out)
		}
	}
	clean := json.RawMessage(`{"command":"go test ./..."}`)
	if got := JSON(clean); string(got) != string(clean) {
		t.Errorf("clean input changed: %s", got)
	}
}
