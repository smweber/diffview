//go:build unix

package lsp

import (
	"os/exec"
	"syscall"
)

// ownGroup puts the server in a process group of its own, so that it and
// whatever it spawns (gopls runs `go`, gleam runs compilers) can be killed
// together, and a Ctrl-C in the terminal reaches diffview alone — which
// then shuts the servers down in order.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killGroup kills the server's process group. Harmless if it is gone.
func killGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		cmd.Process.Kill()
	}
}
