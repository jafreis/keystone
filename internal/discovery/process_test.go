package discovery

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tool")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunProcessKeepsStdoutAndStderrLimitsSeparate(t *testing.T) {
	script := writeScript(t, "printf 'abcdefghij%.0s' 1 2 3 4 5 6 7 8 9 10\n"+
		"head -c 1000 /dev/zero | tr '\\0' 'x' >&2\n")
	result := runProcess(t.Context(), processSpec{
		Binary:    script,
		Env:       []string{"PATH=" + os.Getenv("PATH")},
		MaxStdout: 128,
		MaxStderr: 100,
	})
	if result.Err != nil || result.ExitCode != 0 {
		t.Fatalf("result = %#v", result)
	}
	if result.StdoutTruncated || len(result.Stdout) != 100 {
		t.Fatalf("stdout truncated=%t len=%d, want complete 100 bytes", result.StdoutTruncated, len(result.Stdout))
	}
	if !result.StderrTruncated || len(result.Stderr) != 100 {
		t.Fatalf("stderr truncated=%t len=%d, want truncated at 100 bytes", result.StderrTruncated, len(result.Stderr))
	}
	if !result.OutputTruncated {
		t.Fatal("OutputTruncated should report the stderr overflow for existing callers")
	}
}

func TestRunProcessReportsPipeWaitExpiryWhenDescendantHoldsStdout(t *testing.T) {
	script := writeScript(t, "(sleep 30) &\necho done\nexit 0\n")
	started := time.Now()
	result := runProcess(t.Context(), processSpec{
		Binary:    script,
		Env:       []string{"PATH=" + os.Getenv("PATH")},
		MaxStdout: 1024,
		MaxStderr: 1024,
		PipeWait:  200 * time.Millisecond,
	})
	if !result.PipeWaitExpired {
		t.Fatalf("PipeWaitExpired = false; result = %#v", result)
	}
	if !errors.Is(result.Err, errPipeWaitExpired) {
		t.Fatalf("Err = %v, want pipe wait expiry", result.Err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("pipe wait took %s; the descendant was not bounded", elapsed)
	}
}

func TestRunProcessReportsNonzeroExitWithoutTruncation(t *testing.T) {
	script := writeScript(t, "echo partial\nexit 7\n")
	result := runProcess(t.Context(), processSpec{
		Binary:    script,
		Env:       []string{"PATH=" + os.Getenv("PATH")},
		MaxStdout: 1024,
		MaxStderr: 1024,
	})
	if result.ExitCode != 7 || result.Err == nil || result.OutputTruncated {
		t.Fatalf("result = %#v", result)
	}
	if strings.TrimSpace(string(result.Stdout)) != "partial" {
		t.Fatalf("stdout = %q", result.Stdout)
	}
}

func TestRunProcessRejectsEmptyBinary(t *testing.T) {
	result := runProcess(t.Context(), processSpec{})
	if result.Err == nil || result.ExitCode != -1 {
		t.Fatalf("result = %#v", result)
	}
}

func TestExecGitRunnerEnforcesStdoutLimit(t *testing.T) {
	script := writeScript(t, "head -c 300 /dev/zero | tr '\\0' 'y'\n")
	result := (ExecGitRunner{GitBinary: script, MaxOutputBytes: 64}).Run(t.Context(), t.TempDir(), []string{"version"})
	if result.Err != nil || !result.StdoutTruncated || len(result.Stdout) != 64 {
		t.Fatalf("stdout truncated=%t len=%d err=%v; want 64 bytes and truncation", result.StdoutTruncated, len(result.Stdout), result.Err)
	}
}

func TestRunProcessKeepsStderrTail(t *testing.T) {
	result := runProcess(t.Context(), processSpec{
		Binary:     "/bin/sh",
		Args:       []string{"-c", "i=0; while [ $i -lt 2000 ]; do echo 'progress line' >&2; i=$((i+1)); done; echo 'ERROR: final cause' >&2"},
		MaxStderr:  4096,
		StderrTail: 64,
	})
	if result.Err != nil {
		t.Fatalf("runProcess() error = %v", result.Err)
	}
	if !strings.HasSuffix(string(result.StderrTail), "ERROR: final cause\n") {
		t.Fatalf("StderrTail = %q, want the end of stderr", result.StderrTail)
	}
	if len(result.StderrTail) > 64 {
		t.Fatalf("StderrTail has %d bytes, want at most 64", len(result.StderrTail))
	}
	if !result.StderrTruncated {
		t.Fatal("the head limit must still apply when a tail is kept")
	}
}
