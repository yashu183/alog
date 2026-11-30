// Package redact hides secrets (API keys, tokens, passwords, private keys)
// before alog writes text to its event log or notes.
//
// It works on plain text and on raw JSON alike: every replacement is plain
// ASCII with no quotes or backslashes, so valid JSON stays valid.
package redact

import (
	"encoding/json"
	"regexp"
	"strings"
)

type rule struct {
	name string
	re   *regexp.Regexp
	// keep is a replacement template that keeps parts of the match (for example
	// the "password=" before the value), with {tag} where the placeholder goes.
	// Empty replaces the whole match.
	keep string
}

var rules = []rule{
	{name: "private-key", re: regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`)},
	{name: "aws-key", re: regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{name: "github-token", re: regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{50,})`)},
	{name: "api-key", re: regexp.MustCompile(`\bsk-(?:ant-|proj-)?[A-Za-z0-9_-]{20,}`)},
	{name: "slack-token", re: regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`)},
	{name: "google-key", re: regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`)},
	{name: "stripe-key", re: regexp.MustCompile(`\b[rs]k_(?:live|test)_[A-Za-z0-9]{16,}`)},
	{name: "jwt", re: regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`)},
	{name: "bearer", re: regexp.MustCompile(`(?i)\b(bearer\s+)[A-Za-z0-9._~+/=-]{16,}`), keep: "${1}{tag}"},
	// user:password@ in URLs, e.g. postgres://app:hunter2@db/app
	{name: "url-password", re: regexp.MustCompile(`(://[^/\s:@"\\]+:)[^/\s@"\\]+@`), keep: "${1}{tag}@"},
	// password = "...", "api_key": "...", TOKEN=..., also inside JSON (\" quotes)
	{name: "secret", re: regexp.MustCompile(`(?i)((?:password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key|auth[_-]?key|client[_-]?secret)[A-Za-z0-9_-]*(?:\\?["'])?\s*[:=]\s*(?:\\?["'])?)([^\s"'\\,;}{\[][^\s"'\\,;}{]{5,})`), keep: "${1}{tag}"},
}

// String returns s with secrets replaced by [REDACTED:<kind>].
func String(s string) string {
	for _, r := range rules {
		tag := "[REDACTED:" + r.name + "]"
		if r.keep == "" {
			s = r.re.ReplaceAllLiteralString(s, tag)
		} else {
			s = r.re.ReplaceAllString(s, strings.Replace(r.keep, "{tag}", tag, 1))
		}
	}
	return s
}

// JSON redacts a raw JSON value. If the result were somehow no longer valid
// JSON, it returns a marker object rather than the unredacted original.
func JSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	out := String(string(raw))
	if out == string(raw) {
		return raw
	}
	if !json.Valid([]byte(out)) {
		return json.RawMessage(`{"redacted":true}`)
	}
	return json.RawMessage(out)
}
