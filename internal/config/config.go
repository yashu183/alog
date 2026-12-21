// Package config reads a project's .alog/config.json.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// FileName is the config file inside .alog/.
const FileName = "config.json"

// Modes say how conversations reach the memory graph. Mode is read from the
// config.json in alog's home only.
const (
	// ModeAuto saves as the conversation goes: Claude checkpoints and
	// decides on its own, and Claude Code's hooks capture every turn.
	ModeAuto = "auto"
	// ModeManual saves only when the user asks for a checkpoint.
	ModeManual = "manual"
)

// RestartNotice is what a mode change asks the user to do.
const RestartNotice = "Restart Claude Desktop and any open Claude Code sessions: they read alog's instructions only when they start."

// Config is alog's per-project settings.
type Config struct {
	// Snapshot is "turn" (one snapshot per agent turn) or "step" (also one
	// after every tool call that may change files).
	Snapshot string `json:"snapshot"`
	// Guard is what happens when a Claude Code session's node is no longer on
	// the active path of the memory graph: "block" its next prompt (and offer
	// a new session from the head), "warn", or "off".
	Guard string `json:"guard,omitempty"`
	// Mode is "auto" or "manual" (see ModeAuto). Only alog's home config
	// sets it. Load fills in "auto"; Default leaves it out, so a project's
	// config.json doesn't suggest the setting belongs there.
	Mode string `json:"mode,omitempty"`
}

// Guard settings.
const (
	GuardBlock = "block"
	GuardWarn  = "warn"
	GuardOff   = "off"
)

// Snapshot settings.
const (
	SnapshotTurn = "turn"
	SnapshotStep = "step"
)

// Default is used for anything the file doesn't set.
func Default() Config {
	return Config{Snapshot: SnapshotTurn, Guard: GuardBlock}
}

// Load reads dir/config.json over the defaults. A missing file means defaults.
func Load(dir string) (Config, error) {
	c := Default()
	c.Mode = ModeAuto
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return Default(), fmt.Errorf("%s: %w", FileName, err)
	}
	switch c.Snapshot {
	case SnapshotTurn, SnapshotStep:
	case "":
		c.Snapshot = SnapshotTurn
	default:
		return c, fmt.Errorf("%s: unknown snapshot setting %q (want turn or step)", FileName, c.Snapshot)
	}
	switch c.Mode {
	case ModeAuto, ModeManual:
	case "":
		c.Mode = ModeAuto
	default:
		return c, fmt.Errorf("%s: unknown mode %q (want auto or manual)", FileName, c.Mode)
	}
	switch c.Guard {
	case GuardBlock, GuardWarn, GuardOff:
	case "":
		c.Guard = GuardBlock
	default:
		return c, fmt.Errorf("%s: unknown guard setting %q (want block, warn or off)", FileName, c.Guard)
	}
	return c, nil
}

// WriteDefault creates dir/config.json with the defaults unless it exists, so
// the settings are easy to find and edit.
func WriteDefault(dir string) error {
	p := filepath.Join(dir, FileName)
	if _, err := os.Stat(p); err == nil {
		return nil
	}
	data, err := json.MarshalIndent(Default(), "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, append(data, '\n'), 0o644)
}

// SetMode writes mode into dir/config.json, keeping every other setting the
// file has (unknown ones included).
func SetMode(dir, mode string) error {
	if mode != ModeAuto && mode != ModeManual {
		return fmt.Errorf("unknown mode %q (want auto or manual)", mode)
	}
	p := filepath.Join(dir, FileName)
	raw := map[string]json.RawMessage{}
	data, err := os.ReadFile(p)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return err
	default:
		if err := json.Unmarshal(data, &raw); err != nil {
			return fmt.Errorf("%s: %w", FileName, err)
		}
	}
	raw["mode"], _ = json.Marshal(mode)
	out, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(out, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
