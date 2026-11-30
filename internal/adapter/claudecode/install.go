package claudecode

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// HookMarker identifies hook commands that alog owns, so install is idempotent
// and uninstall removes only alog's entries.
const HookMarker = "hook claude-code"

// Command is the shell command Claude Code runs for every hook.
func Command(alogPath string) string {
	if strings.ContainsAny(alogPath, " \t'\"$`\\") {
		alogPath = "'" + strings.ReplaceAll(alogPath, "'", `'\''`) + "'"
	}
	return alogPath + " " + HookMarker
}

// timeoutFor gives snapshot hooks (which run git add/commit) more time.
func timeoutFor(ev string) int {
	switch ev {
	case "UserPromptSubmit", "Stop", "SessionEnd":
		return 30
	}
	return 10
}

// Install adds alog's hooks to a Claude Code settings file, keeping every other
// setting and hook. Running it again updates alog's entries in place. With
// backup, the previous file is kept as <path>.bak.
func Install(settingsPath, command string, backup bool) error {
	settings, err := readSettings(settingsPath)
	if err != nil {
		return err
	}
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	for _, ev := range Events {
		groups := removeAlog(asList(hooks[ev]))
		group := map[string]any{
			"hooks": []any{map[string]any{
				"type":    "command",
				"command": command,
				"timeout": timeoutFor(ev),
			}},
		}
		if ToolEvents[ev] {
			group["matcher"] = "*"
		}
		hooks[ev] = append(groups, group)
	}
	settings["hooks"] = hooks
	return writeSettings(settingsPath, settings, backup)
}

// Uninstall removes alog's hooks and leaves everything else alone.
func Uninstall(settingsPath string, backup bool) error {
	settings, err := readSettings(settingsPath)
	if err != nil {
		return err
	}
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		return nil
	}
	for ev, v := range hooks {
		groups := removeAlog(asList(v))
		if len(groups) == 0 {
			delete(hooks, ev)
		} else {
			hooks[ev] = groups
		}
	}
	if len(hooks) == 0 {
		delete(settings, "hooks")
	}
	return writeSettings(settingsPath, settings, backup)
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

// removeAlog drops alog's hook commands from a list of matcher groups, and any
// group left with no hooks.
func removeAlog(groups []any) []any {
	var out []any
	for _, g := range groups {
		group, ok := g.(map[string]any)
		if !ok {
			out = append(out, g)
			continue
		}
		var kept []any
		for _, h := range asList(group["hooks"]) {
			if m, ok := h.(map[string]any); ok {
				if cmd, _ := m["command"].(string); strings.Contains(cmd, HookMarker) {
					continue
				}
			}
			kept = append(kept, h)
		}
		if len(kept) == 0 {
			continue
		}
		group["hooks"] = kept
		out = append(out, group)
	}
	return out
}

func readSettings(path string) (map[string]any, error) {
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
	var settings map[string]any
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON, not touching it: %w", path, err)
	}
	return settings, nil
}

// writeSettings writes atomically, optionally keeping the previous file as <path>.bak.
func writeSettings(path string, settings map[string]any, backup bool) error {
	data, err := json.MarshalIndent(settings, "", "  ")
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
