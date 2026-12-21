package discovery

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	defaultMaxOutputBytes = 64 * 1024
	defaultMaxRounds      = 2
	defaultRecoveryLimit  = 15 * time.Second
)

// ExecGitRunner executes Git with an explicit object database and a restricted
// environment. It never invokes a shell and keeps stdout and stderr separate.
type ExecGitRunner struct {
	GitBinary      string
	MaxOutputBytes int
}

func (r ExecGitRunner) Run(ctx context.Context, gitDir string, args []string) CommandResult {
	if ctx == nil {
		ctx = context.Background()
	}
	if gitDir == "" {
		return CommandResult{ExitCode: -1, Err: errors.New("git directory is empty")}
	}
	gitBinary := r.GitBinary
	if gitBinary == "" {
		gitBinary = "git"
	}
	commandArgs := make([]string, 0, len(args)+2)
	commandArgs = append(commandArgs, "--no-pager", "--git-dir="+gitDir)
	commandArgs = append(commandArgs, args...)
	command := exec.CommandContext(ctx, gitBinary, commandArgs...)
	command.Env = restrictedGitEnvironment()
	maxOutput := r.MaxOutputBytes
	if maxOutput <= 0 {
		maxOutput = defaultMaxOutputBytes
	}
	var stdout, stderr limitedBuffer
	stdout.limit = maxOutput
	stderr.limit = maxOutput
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	result := CommandResult{
		Stdout:          stdout.Bytes(),
		Stderr:          stderr.Bytes(),
		ExitCode:        exitCode(err),
		Err:             err,
		OutputTruncated: stdout.truncated || stderr.truncated,
	}
	if ctx.Err() != nil {
		result.Err = ctx.Err()
	}
	return result
}

func restrictedGitEnvironment() []string {
	path := os.Getenv("PATH")
	return []string{
		"PATH=" + path,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_OPTIONAL_LOCKS=0",
		"LC_ALL=C",
		"LANG=C",
	}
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

type limitedBuffer struct {
	bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - b.Len()
	if remaining <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > remaining {
		_, _ = b.Buffer.Write(p[:remaining])
		b.truncated = true
		return len(p), nil
	}
	return b.Buffer.Write(p)
}

func (b *limitedBuffer) Bytes() []byte {
	return append([]byte(nil), b.Buffer.Bytes()...)
}

type objectFormat struct {
	name   string
	length int
}

func (r Resolver) gitRunner() GitRunner {
	if r.Runner != nil {
		return r.Runner
	}
	return ExecGitRunner{}
}

func (r Resolver) readObjectFormat(ctx context.Context, gitDir string) (objectFormat, error) {
	result := r.gitRunner().Run(ctx, gitDir, []string{"rev-parse", "--show-object-format=storage"})
	if result.Err != nil || result.OutputTruncated {
		return objectFormat{}, commandFailure(result, "object format")
	}
	name := strings.TrimSpace(string(result.Stdout))
	switch name {
	case "sha1":
		return objectFormat{name: name, length: 40}, nil
	case "sha256":
		return objectFormat{name: name, length: 64}, nil
	default:
		return objectFormat{}, fmt.Errorf("unsupported object format %q", sanitizeDiagnostic(name))
	}
}

func (r Resolver) verifyCommit(ctx context.Context, gitDir string, id string) (bool, error) {
	result := r.gitRunner().Run(ctx, gitDir, []string{"cat-file", "-t", id})
	if result.Err != nil {
		if result.ExitCode == 128 {
			return false, nil
		}
		return false, commandFailure(result, "commit verification")
	}
	if result.OutputTruncated {
		return false, errors.New("commit verification output exceeded limit")
	}
	typeName, err := singleLine(result.Stdout)
	if err != nil {
		return false, err
	}
	if typeName != "commit" {
		return false, nil
	}
	return true, nil
}

func (r Resolver) shallowRepository(ctx context.Context, gitDir string) (bool, error) {
	result := r.gitRunner().Run(ctx, gitDir, []string{"rev-parse", "--is-shallow-repository"})
	if result.Err != nil || result.OutputTruncated {
		return false, commandFailure(result, "shallow-history check")
	}
	value, err := singleLine(result.Stdout)
	if err != nil {
		return false, err
	}
	switch value {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, fmt.Errorf("invalid shallow-history result %q", sanitizeDiagnostic(value))
	}
}

func (r Resolver) mergeBases(ctx context.Context, gitDir string, left, right string, format objectFormat) ([]string, error) {
	result := r.gitRunner().Run(ctx, gitDir, []string{"merge-base", "--all", left, right})
	if result.Err != nil {
		if result.ExitCode == 1 {
			return nil, nil
		}
		return nil, commandFailure(result, "merge-base")
	}
	if result.OutputTruncated {
		return nil, errors.New("merge-base output exceeded limit")
	}
	if len(bytes.TrimSpace(result.Stdout)) == 0 {
		return nil, errors.New("merge-base returned empty success output")
	}
	lines := strings.Split(strings.TrimSuffix(string(result.Stdout), "\n"), "\n")
	bases := make([]string, 0, len(lines))
	for _, line := range lines {
		if line == "" || !validObjectID(line, format.length) {
			return nil, fmt.Errorf("malformed merge-base output")
		}
		bases = append(bases, line)
	}
	return bases, nil
}

func (r Resolver) isAncestor(ctx context.Context, gitDir string, ancestor, descendant string) (bool, error) {
	result := r.gitRunner().Run(ctx, gitDir, []string{"merge-base", "--is-ancestor", ancestor, descendant})
	if result.Err == nil {
		if len(bytes.TrimSpace(result.Stdout)) != 0 || len(bytes.TrimSpace(result.Stderr)) != 0 {
			return false, errors.New("ancestry check returned unexpected output")
		}
		return true, nil
	}
	if result.ExitCode == 1 {
		if len(bytes.TrimSpace(result.Stdout)) != 0 {
			return false, errors.New("ancestry check returned unexpected stdout")
		}
		return false, nil
	}
	return false, commandFailure(result, "ancestry check")
}

func singleLine(output []byte) (string, error) {
	text := string(output)
	if strings.HasSuffix(text, "\n") {
		text = strings.TrimSuffix(text, "\n")
	}
	if text == "" || strings.ContainsAny(text, "\r\n") {
		return "", errors.New("malformed Git output")
	}
	return text, nil
}

func validObjectID(value string, length int) bool {
	if len(value) != length {
		return false
	}
	for _, char := range value {
		if !(char >= '0' && char <= '9') && !(char >= 'a' && char <= 'f') {
			return false
		}
	}
	return true
}

func commandFailure(result CommandResult, operation string) error {
	diagnostic := sanitizeDiagnostic(string(result.Stderr))
	if diagnostic == "" {
		diagnostic = sanitizeDiagnostic(string(result.Stdout))
	}
	if diagnostic == "" && result.Err != nil {
		diagnostic = sanitizeDiagnostic(result.Err.Error())
	}
	if diagnostic == "" {
		diagnostic = "no diagnostic"
	}
	return fmt.Errorf("%s failed (exit %s): %s", operation, strconv.Itoa(result.ExitCode), diagnostic)
}

func sanitizeDiagnostic(value string) string {
	const maxDiagnosticBytes = 256
	value = strings.TrimSpace(value)
	value = strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\r', '\t':
			return ' '
		default:
			if r < 0x20 || r == 0x7f {
				return ' '
			}
			return r
		}
	}, value)
	if len(value) > maxDiagnosticBytes {
		return value[:maxDiagnosticBytes] + "..."
	}
	return value
}
