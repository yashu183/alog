//go:build unix

package main

import (
	"os/exec"
	"syscall"
)

// detach puts the process in its own session so it outlives the hook that
// started it and isn't killed with the agent's process group.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
