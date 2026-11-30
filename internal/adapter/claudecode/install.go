package claudecode

import (
	"strings"

	"alog/internal/adapter/hookio"
)

// HookMarker identifies hook commands that alog owns, so install is idempotent
// and uninstall removes only alog's entries.
const HookMarker = "hook claude-code"

// Command is the shell command Claude Code runs for every hook.
func Command(alogPath string) string {
	return hookio.QuoteCommand(alogPath) + " " + HookMarker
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
	settings, err := hookio.ReadJSON(settingsPath)
	if err != nil {
		return err
	}
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	for _, ev := range Events {
		groups := removeAlog(hookio.AsList(hooks[ev]))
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
	return hookio.WriteJSON(settingsPath, settings, backup)
}

// Uninstall removes alog's hooks and leaves everything else alone.
func Uninstall(settingsPath string, backup bool) error {
	settings, err := hookio.ReadJSON(settingsPath)
	if err != nil {
		return err
	}
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		return nil
	}
	for ev, v := range hooks {
		groups := removeAlog(hookio.AsList(v))
		if len(groups) == 0 {
			delete(hooks, ev)
		} else {
			hooks[ev] = groups
		}
	}
	if len(hooks) == 0 {
		delete(settings, "hooks")
	}
	return hookio.WriteJSON(settingsPath, settings, backup)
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
		for _, h := range hookio.AsList(group["hooks"]) {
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
