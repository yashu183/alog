package main

import (
	"errors"
	"fmt"
	"os"

	"alog/internal/brain"
	"alog/internal/config"
)

// cmdMode shows or sets how conversations reach the memory graph. The mode
// lives in alog's home config, and Claude reads alog's instructions only when
// a session starts, so a change asks for restarts.
func cmdMode(args []string) error {
	if len(args) > 1 {
		return errors.New("usage: alog mode [auto|manual]")
	}
	home, err := brain.Home()
	if err != nil {
		return err
	}
	cfg, err := config.Load(home)
	if err != nil {
		return err
	}
	config.WarnOnce(home, cfg, os.Stderr)
	if len(args) == 0 {
		fmt.Printf("mode: %s\n  %s\n", cfg.Mode, modeMeaning(cfg.Mode))
		return nil
	}
	mode := args[0]
	if mode != config.ModeAuto && mode != config.ModeManual {
		return fmt.Errorf("unknown mode %q (want auto or manual)", mode)
	}
	if mode == cfg.Mode {
		fmt.Printf("mode is already %s\n", mode)
		return nil
	}
	if err := config.SetMode(home, mode); err != nil {
		return err
	}
	fmt.Printf("mode: %s (was %s)\n  %s\n%s\n", mode, cfg.Mode, modeMeaning(mode), config.RestartNotice)
	return nil
}

func modeMeaning(mode string) string {
	if mode == config.ModeManual {
		return "nothing is saved until you say checkpoint; Claude offers Checkpoint · Skip whenever something moves"
	}
	return "Claude saves checkpoints and decisions as you go, and Claude Code's hooks capture each turn"
}
