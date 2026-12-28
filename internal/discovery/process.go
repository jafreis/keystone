package discovery

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"time"
)

const (
	// defaultPipeWait bounds how long Wait blocks on stdout and stderr after
	// the process has exited. A helper that inherited a pipe would otherwise
	// keep the reader open indefinitely.
	defaultPipeWait = 5 * time.Second
)

var errPipeWaitExpired = errors.New("process output pipes stayed open after exit")

// processSpec describes one direct subprocess. It never involves a shell.
// Zero limits and waits select the defaults used by Git commands.
type processSpec struct {
	Binary    string
	Args      []string
	Dir       string
	Env       []string
	MaxStdout int
	MaxStderr int
	PipeWait  time.Duration
}

// runProcess executes Binary with Args and returns bounded, separately
// truncated stdout and stderr. Cancellation or an expired pipe wait kills the
// process group, so helper descendants cannot keep the pipes open.
func runProcess(ctx context.Context, spec processSpec) CommandResult {
	if ctx == nil {
		ctx = context.Background()
	}
	if spec.Binary == "" {
		return CommandResult{ExitCode: -1, Err: errors.New("process binary is empty")}
	}
	command := exec.CommandContext(ctx, spec.Binary, spec.Args...)
	command.Dir = spec.Dir
	command.Env = spec.Env
	configureProcessTree(command)
	command.WaitDelay = spec.PipeWait
	if command.WaitDelay <= 0 {
		command.WaitDelay = defaultPipeWait
	}
	maxStdout := spec.MaxStdout
	if maxStdout <= 0 {
		maxStdout = defaultMaxOutputBytes
	}
	maxStderr := spec.MaxStderr
	if maxStderr <= 0 {
		maxStderr = defaultMaxOutputBytes
	}
	var stdout, stderr limitedBuffer
	stdout.limit = maxStdout
	stderr.limit = maxStderr
	command.Stdout = &stdout
	command.Stderr = &stderr

	build := func(err error, exit int, pipeExpired bool) CommandResult {
		if pipeExpired {
			err = errPipeWaitExpired
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return CommandResult{
			Stdout:          stdout.Bytes(),
			Stderr:          stderr.Bytes(),
			ExitCode:        exit,
			Err:             err,
			OutputTruncated: stdout.truncated || stderr.truncated,
			StdoutTruncated: stdout.truncated,
			StderrTruncated: stderr.truncated,
			PipeWaitExpired: pipeExpired,
		}
	}

	if err := command.Start(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return build(err, exitCode(err), false)
	}
	commandDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			terminateProcessTree(command)
		case <-commandDone:
		}
	}()
	err := command.Wait()
	close(commandDone)
	pipeExpired := errors.Is(err, exec.ErrWaitDelay)
	if pipeExpired {
		// The process exited, but a descendant still holds a pipe. Its output
		// may be incomplete, so callers must not parse it.
		terminateProcessTree(command)
	}
	exit := exitCode(err)
	if command.ProcessState != nil {
		exit = command.ProcessState.ExitCode()
	}
	return build(err, exit, pipeExpired)
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

// limitedBuffer keeps at most limit bytes and records whether later writes were
// discarded. Writes always report success so the child never sees a broken pipe
// for the overflow alone.
//
// The buffer is a named field rather than an embedded bytes.Buffer. An embedded
// buffer promotes ReadFrom, and io.Copy would call it instead of Write, which
// bypasses the limit.
type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - b.buf.Len()
	if remaining <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > remaining {
		_, _ = b.buf.Write(p[:remaining])
		b.truncated = true
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) Bytes() []byte {
	return append([]byte(nil), b.buf.Bytes()...)
}
