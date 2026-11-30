package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"alog/editors/vscode"
)

// cmdInstallEditor installs (or removes) the editor extension in VS Code, or
// in Cursor with --cursor, through the editor's own command-line tool.
func cmdInstallEditor(args []string, install bool) error {
	fs := flag.NewFlagSet("install vscode", flag.ExitOnError)
	useCursor := fs.Bool("cursor", false, "install into Cursor instead of VS Code")
	vsixOut := fs.String("vsix", "", "only write the .vsix package to this file")
	_ = fs.Parse(args)

	if *vsixOut != "" {
		data, err := vscode.VSIX()
		if err != nil {
			return err
		}
		if err := os.WriteFile(*vsixOut, data, 0o644); err != nil {
			return err
		}
		fmt.Printf("Wrote %s (install it with: code --install-extension %s)\n", *vsixOut, *vsixOut)
		return nil
	}

	editor, cli, err := editorCLI(*useCursor)
	if err != nil {
		return err
	}
	if !install {
		out, err := exec.Command(cli, "--uninstall-extension", vscode.ID).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%s: %v: %s", editor, err, out)
		}
		fmt.Printf("Removed the alog extension from %s.\n", editor)
		return nil
	}

	data, err := vscode.VSIX()
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "alog-vsix-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	vsix := filepath.Join(tmp, "alog.vsix")
	if err := os.WriteFile(vsix, data, 0o644); err != nil {
		return err
	}
	out, err := exec.Command(cli, "--install-extension", vsix, "--force").CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %v: %s", editor, err, out)
	}
	fmt.Printf("Installed the alog extension in %s.\n", editor)
	fmt.Println("  Reload any open windows (Command Palette → Developer: Reload Window).")
	fmt.Println("  It works in projects tracked by alog: the alog icon in the activity bar lists checkpoints,")
	fmt.Println("  and the current line shows which agent turn wrote it (hover for the prompt and decisions).")
	return nil
}

// editorCLI finds VS Code's `code` (or Cursor's `cursor`) command, also when
// it isn't on PATH.
func editorCLI(useCursor bool) (name, path string, err error) {
	name, bin, app := "VS Code", "code", "/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code"
	if useCursor {
		name, bin, app = "Cursor", "cursor", "/Applications/Cursor.app/Contents/Resources/app/bin/cursor"
	}
	if p, err := exec.LookPath(bin); err == nil {
		return name, p, nil
	}
	if _, err := os.Stat(app); err == nil {
		return name, app, nil
	}
	return name, "", errors.New(name + "'s `" + bin + "` command wasn't found. Write the package with --vsix FILE and install it from the editor (Extensions → … → Install from VSIX)")
}
