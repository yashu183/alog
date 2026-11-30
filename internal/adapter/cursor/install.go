package cursor

import (
	"strings"

	"alog/internal/adapter/hookio"
)

// HookMarker identifies hook commands that alog owns.
const HookMarker = "hook cursor"

// Command is the shell command Cursor runs for every hook.
func Command(alogPath string) string {
	return hookio.QuoteCommand(alogPath) + " " + HookMarker
}

// timeoutFor gives snapshot hooks (which run git add/commit) more time.
func timeoutFor(ev string) int {
	switch ev {
	case "beforeSubmitPrompt", "stop", "sessionEnd":
		return 30
	}
	return 10
}

// Install adds alog's hooks to a Cursor hooks.json, keeping every other hook.
// Running it again updates alog's entries in place.
func Install(path, command string, backup bool) error {
	cfg, err := hookio.ReadJSON(path)
	if err != nil {
		return err
	}
	if _, ok := cfg["version"]; !ok {
		cfg["version"] = 1
	}
	hooks, _ := cfg["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	for _, ev := range Events {
		hooks[ev] = append(removeAlog(hookio.AsList(hooks[ev])), map[string]any{
			"command": command,
			"timeout": timeoutFor(ev),
		})
	}
	cfg["hooks"] = hooks
	return hookio.WriteJSON(path, cfg, backup)
}

// Uninstall removes alog's hooks and leaves everything else alone.
func Uninstall(path string, backup bool) error {
	cfg, err := hookio.ReadJSON(path)
	if err != nil {
		return err
	}
	hooks, _ := cfg["hooks"].(map[string]any)
	for ev, v := range hooks {
		if kept := removeAlog(hookio.AsList(v)); len(kept) == 0 {
			delete(hooks, ev)
		} else {
			hooks[ev] = kept
		}
	}
	return hookio.WriteJSON(path, cfg, backup)
}

func removeAlog(defs []any) []any {
	var out []any
	for _, d := range defs {
		if m, ok := d.(map[string]any); ok {
			if cmd, _ := m["command"].(string); strings.Contains(cmd, HookMarker) {
				continue
			}
		}
		out = append(out, d)
	}
	return out
}
