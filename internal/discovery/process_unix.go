//go:build !windows

package discovery

import (
	"os/exec"
	"syscall"
)

func configureProcessTree(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func terminateProcessTree(command *exec.Cmd) {
	if command.Process == nil {
		return
	}
	// The resolver never needs a graceful child process after cancellation. A
	// process-group kill also closes inherited stdout/stderr descriptors held by
	// helper descendants, so Command.Run can reap its pipe goroutines.
	_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
}
