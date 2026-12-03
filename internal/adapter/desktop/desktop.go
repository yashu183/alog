// Package desktop installs alog's MCP server into Claude Desktop, so chats there
// can use the memory graph.
package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
)

// ServerName is alog's key under mcpServers.
const ServerName = "alog"

// ConfigPath is Claude Desktop's config file on this system.
func ConfigPath() (string, error) {
	switch runtime.GOOS {
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json"), nil
	case "windows":
		appData := os.Getenv("APPDATA")
		if appData == "" {
			return "", errors.New("APPDATA isn't set")
		}
		return filepath.Join(appData, "Claude", "claude_desktop_config.json"), nil
	default:
		dir, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(dir, "Claude", "claude_desktop_config.json"), nil
	}
}

// Entry is the mcpServers entry that runs alog.
func Entry(exe string) map[string]any {
	return map[string]any{"command": exe, "args": []any{"mcp"}}
}

// Install adds (or updates) alog in the config at path, keeping everything else.
// The previous file is saved next to it as <name>.alog-backup.
func Install(path, exe string) error {
	cfg, raw, err := read(path)
	if err != nil {
		return err
	}
	servers, _ := cfg["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	servers[ServerName] = Entry(exe)
	cfg["mcpServers"] = servers
	return write(path, cfg, raw)
}

// Uninstall removes alog from the config. It reports whether it was there.
func Uninstall(path string) (bool, error) {
	cfg, raw, err := read(path)
	if err != nil || raw == nil {
		return false, err
	}
	servers, _ := cfg["mcpServers"].(map[string]any)
	if _, ok := servers[ServerName]; !ok {
		return false, nil
	}
	delete(servers, ServerName)
	return true, write(path, cfg, raw)
}

func read(path string) (map[string]any, []byte, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]any{}, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	cfg := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return nil, nil, fmt.Errorf("%s isn't valid JSON, so alog left it alone: %w", path, err)
		}
	}
	return cfg, raw, nil
}

func write(path string, cfg map[string]any, old []byte) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if old != nil {
		if err := os.WriteFile(path+".alog-backup", old, 0o600); err != nil {
			return err
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
