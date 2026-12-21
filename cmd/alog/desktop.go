package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"alog/internal/adapter/desktop"
)

// cmdInstallDesktop adds alog's MCP server to Claude Desktop's config.
func cmdInstallDesktop(args []string, install bool) error {
	fs := flag.NewFlagSet("install claude-desktop", flag.ExitOnError)
	config := fs.String("config", "", "Claude Desktop config file (default: this system's)")
	printOnly := fs.Bool("print", false, "print the config entry instead of writing it")
	_ = fs.Parse(args)

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	warnTemporary(exe)
	if *printOnly {
		data, _ := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{desktop.ServerName: desktop.Entry(exe)}}, "", "  ")
		fmt.Println(string(data))
		return nil
	}
	path := *config
	if path == "" {
		if path, err = desktop.ConfigPath(); err != nil {
			return err
		}
	}
	if !install {
		ok, err := desktop.Uninstall(path)
		if err != nil {
			return err
		}
		if !ok {
			fmt.Printf("alog wasn't in %s\n", path)
			return nil
		}
		fmt.Printf("removed alog from %s\nrestart Claude Desktop to apply\n", path)
		return nil
	}
	if err := desktop.Install(path, exe); err != nil {
		return err
	}
	fmt.Printf("added alog to %s\n", path)
	fmt.Println("restart Claude Desktop, then try: \"start a new alog graph called <idea> in my <space> space\"")
	fmt.Println("tip: turn off Claude's own memory for chats where branch isolation matters (in its settings)")
	return nil
}
