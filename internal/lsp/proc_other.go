//go:build !unix

package lsp

import "os/exec"

func ownGroup(cmd *exec.Cmd) {}

// killGroup kills the server process; without process groups its children
// are left to notice that their parent is gone.
func killGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		cmd.Process.Kill()
	}
}
