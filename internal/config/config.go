// Package config reads a project's .alog/config.json.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// FileName is the config file inside .alog/.
const FileName = "config.json"

// Extractor providers.
const (
	ProviderAuto   = "auto"   // the model if Ollama has it, else no decisions
	ProviderOllama = "ollama" // the model only; fail if unavailable
	ProviderOff    = "off"    // no extraction

	// providerHeuristic was a keyword-based extractor, now removed. Configs
	// that still name it load as ProviderAuto, with a one-time warning.
	providerHeuristic = "heuristic"
)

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
	Snapshot string  `json:"snapshot"`
	Extract  Extract `json:"extract"`
	// Guard is what happens when a Claude Code session's node is no longer on
	// the active path of the memory graph: "block" its next prompt (and offer
	// a new session from the head), "warn", or "off".
	Guard string `json:"guard,omitempty"`
	// Mode is "auto" or "manual" (see ModeAuto). Only alog's home config
	// sets it. Load fills in "auto"; Default leaves it out, so a project's
	// config.json doesn't suggest the setting belongs there.
	Mode string `json:"mode,omitempty"`

	// Deprecated lists settings that were read but are no longer supported,
	// with what was used instead. Not saved.
	Deprecated []string `json:"-"`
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

// Extract controls decision extraction after each turn.
type Extract struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	URL      string `json:"url"`
	// Think lets the model reason before answering: slower, better judgment.
	Think bool `json:"think"`
	// TimeoutSeconds bounds one model call.
	TimeoutSeconds int `json:"timeout_seconds"`
	// Background runs extraction after every turn. Off, it only runs with `alog extract`.
	Background bool `json:"background"`
}

// Default is used for anything the file doesn't set.
func Default() Config {
	return Config{Snapshot: SnapshotTurn, Guard: GuardBlock, Extract: Extract{
		Provider:       ProviderAuto,
		Model:          "qwen3:8b",
		URL:            "http://localhost:11434",
		Think:          true,
		TimeoutSeconds: 180,
		Background:     true,
	}}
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
	if c.Extract.Provider == providerHeuristic {
		c.Extract.Provider = ProviderAuto
		c.Deprecated = append(c.Deprecated, `extract provider "heuristic" was removed: using "auto" (the local model, else no decisions)`)
	}
	switch c.Extract.Provider {
	case ProviderAuto, ProviderOllama, ProviderOff:
	case "":
		c.Extract.Provider = ProviderAuto
	default:
		return c, fmt.Errorf("%s: unknown extract provider %q (want auto, ollama or off)", FileName, c.Extract.Provider)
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
	if c.Extract.TimeoutSeconds <= 0 {
		c.Extract.TimeoutSeconds = Default().Extract.TimeoutSeconds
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

// Provider checks a provider named outside the config file (a command-line
// override): "heuristic" is read as "auto", like in the file.
func Provider(name string) (string, error) {
	switch name {
	case ProviderAuto, ProviderOllama, ProviderOff:
		return name, nil
	case providerHeuristic:
		return ProviderAuto, nil
	}
	return "", fmt.Errorf("unknown extract provider %q (want auto, ollama or off)", name)
}

// warnedFile marks, in a config's directory, that its deprecations were shown.
const warnedFile = ".config-warned"

// WarnOnce prints c's deprecation notes to w the first time they are seen in
// dir, so an old setting is reported once, not on every command.
func WarnOnce(dir string, c Config, w io.Writer) {
	if len(c.Deprecated) == 0 {
		return
	}
	marker := filepath.Join(dir, warnedFile)
	if _, err := os.Stat(marker); err == nil {
		return
	}
	for _, d := range c.Deprecated {
		fmt.Fprintf(w, "alog: %s: %s\n", filepath.Join(dir, FileName), d)
	}
	_ = os.WriteFile(marker, nil, 0o644)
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
