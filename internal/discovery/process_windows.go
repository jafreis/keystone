//go:build windows

package discovery

import "os/exec"

func configureProcessTree(command *exec.Cmd) {}

func terminateProcessTree(command *exec.Cmd) {
	if command.Process != nil {
		_ = command.Process.Kill()
	}
}
