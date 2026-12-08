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

// Extractor providers.
const (
	ProviderAuto      = "auto"      // the model if Ollama has it, else the heuristic
	ProviderOllama    = "ollama"    // the model only; fail if unavailable
	ProviderHeuristic = "heuristic" // no model: pick decision-like sentences
	ProviderOff       = "off"       // no extraction
)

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
	// Confirm keeps the decisions the model finds after a checkpoint waiting
	// in the graph view for the user. Off (the default), they're added at once.
	Confirm bool `json:"confirm"`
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
	switch c.Extract.Provider {
	case ProviderAuto, ProviderOllama, ProviderHeuristic, ProviderOff:
	case "":
		c.Extract.Provider = ProviderAuto
	default:
		return c, fmt.Errorf("%s: unknown extract provider %q (want auto, ollama, heuristic or off)", FileName, c.Extract.Provider)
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
