package discovery

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	// defaultPipeWait bounds how long Wait blocks on stdout and stderr after
	// the process has exited. A helper that inherited a pipe would otherwise
	// keep the reader open indefinitely.
	defaultPipeWait = 5 * time.Second
	// toolDiagnosticTail bounds the stderr tail kept for Bazel and Target
	// Determinator diagnostics.
	toolDiagnosticTail = 4 * 1024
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
	// StderrTail, when positive, also keeps that many bytes from the end of
	// stderr in CommandResult.StderrTail.
	StderrTail int
	PipeWait   time.Duration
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
	var tail *tailBuffer
	if spec.StderrTail > 0 {
		tail = &tailBuffer{limit: spec.StderrTail}
		command.Stderr = io.MultiWriter(&stderr, tail)
	}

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
			StderrTail:      tail.Bytes(),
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

// tailBuffer keeps the last limit bytes written to it. Writes always succeed, so
// a noisy child never sees a broken pipe.
type tailBuffer struct {
	data  []byte
	limit int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.data = append(b.data, p...)
	if extra := len(b.data) - b.limit; extra > 0 {
		b.data = append([]byte(nil), b.data[extra:]...)
	}
	return len(p), nil
}

// Bytes returns a copy of the retained tail. A nil buffer has no tail.
func (b *tailBuffer) Bytes() []byte {
	if b == nil {
		return nil
	}
	return append([]byte(nil), b.data...)
}

// toolFailure describes a failed Bazel or Target Determinator command. Their
// stderr opens with progress and information lines, so the diagnostic is the
// last ERROR line in the retained tail. Without one, it is the usual failure.
func toolFailure(result CommandResult, operation string) error {
	if line := lastErrorLine(result.StderrTail); line != "" {
		return fmt.Errorf("%s failed (exit %s): %s", operation, strconv.Itoa(result.ExitCode), line)
	}
	return commandFailure(result, operation)
}

// lastErrorLine returns the sanitized last line that starts with "ERROR:".
func lastErrorLine(tail []byte) string {
	found := ""
	for _, line := range strings.Split(string(tail), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "ERROR:") {
			found = line
		}
	}
	return sanitizeDiagnostic(found)
}

func (b *limitedBuffer) Bytes() []byte {
	return append([]byte(nil), b.buf.Bytes()...)
}
