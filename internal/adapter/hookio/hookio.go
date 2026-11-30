// Package hookio holds helpers shared by agent adapters: size caps for what a
// hook event stores, and safe edits of an agent's JSON settings files.
package hookio

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// MaxRaw caps how much of a tool's input or output is kept per event. Tool
// output can be whole files; the snapshot already holds the real content.
const MaxRaw = 4096

// Clip keeps small JSON values as they are and replaces large ones with a preview.
func Clip(raw json.RawMessage) json.RawMessage {
	if len(raw) <= MaxRaw {
		return raw
	}
	b, _ := json.Marshal(map[string]any{
		"truncated": true,
		"bytes":     len(raw),
		"preview":   Truncate(string(raw), MaxRaw/2),
	})
	return b
}

// Truncate cuts s to n bytes on a valid UTF-8 boundary, marking the cut.
func Truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

// QuoteCommand single-quotes a path for a shell command line when it needs it.
func QuoteCommand(path string) string {
	if strings.ContainsAny(path, " \t'\"$`\\") {
		return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
	}
	return path
}

// ReadJSON reads a JSON object file. A missing or blank file is an empty
// object; invalid JSON is an error, so a user's file is never clobbered.
func ReadJSON(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(data)) == "" {
		return map[string]any{}, nil
	}
	var v map[string]any
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON, not touching it: %w", path, err)
	}
	return v, nil
}

// WriteJSON writes atomically, optionally keeping the previous file as <path>.bak.
func WriteJSON(path string, v map[string]any, backup bool) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if old, err := os.ReadFile(path); err == nil && backup {
		if err := os.WriteFile(path+".bak", old, 0o644); err != nil {
			return err
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// AsList returns v as a JSON array, or nil.
func AsList(v any) []any {
	l, _ := v.([]any)
	return l
}
