package discovery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// maxToolBytes bounds the file hashed before a digest check. Bazel is the
	// largest pinned binary, and the limit keeps a wrong path from hashing
	// unbounded data.
	maxToolBytes = 1 << 30
	// toolVersionTimeout bounds the version command. It runs only after the
	// digest matches.
	toolVersionTimeout = 30 * time.Second
	toolVersionOutput  = 4 * 1024
)

// ToolPin is one trusted tool. Its digest is checked before the binary runs,
// and Version must match the printed release exactly.
type ToolPin struct {
	Name        string
	Version     string
	SHA256      string
	VersionArgs []string
}

// Toolchain holds the pins used by a discovery run.
type Toolchain struct {
	Bazel              ToolPin
	TargetDeterminator ToolPin
}

// ToolIdentity records a tool that passed its digest and version checks.
type ToolIdentity struct {
	Name    string
	Version string
	SHA256  string
}

// PinnedToolchain returns the compiled-in pins. They exist only for Linux
// amd64, because the pinned binaries are published for that host alone. Other
// hosts are refused rather than run with unverified tools.
func PinnedToolchain(goos, goarch string) (Toolchain, error) {
	if goos != "linux" || goarch != "amd64" {
		return Toolchain{}, fmt.Errorf("discovery tools are pinned for linux/amd64, not %s/%s", goos, goarch)
	}
	return Toolchain{
		Bazel: ToolPin{
			Name:        "bazel",
			Version:     "9.3.3",
			SHA256:      "24f30faa845410547a4fdeaa8d083e2eb9e95438b996ca76a0102ff8ef171334",
			VersionArgs: []string{"--version"},
		},
		TargetDeterminator: ToolPin{
			Name:        "target-determinator",
			Version:     "v0.1.11",
			SHA256:      "2d79303c325159f066df9e609559611cf7da211cc9e2d09b9c1ac941a28b0696",
			VersionArgs: []string{"-version"},
		},
	}, nil
}

// verifyTool hashes path, compares the digest with its pin and only then runs
// the version command. The version output must be a single line whose second
// field equals the pinned release.
func verifyTool(ctx context.Context, path string, pin ToolPin, env []string) (ToolIdentity, error) {
	if !filepath.IsAbs(path) {
		return ToolIdentity{}, fmt.Errorf("%s path must be absolute", pin.Name)
	}
	digest, err := fileDigest(path)
	if err != nil {
		return ToolIdentity{}, fmt.Errorf("%s is unreadable: %w", pin.Name, err)
	}
	if !strings.EqualFold(digest, pin.SHA256) {
		return ToolIdentity{}, fmt.Errorf("%s digest does not match the pinned value", pin.Name)
	}
	versionContext, cancel := context.WithTimeout(ctx, toolVersionTimeout)
	defer cancel()
	result := runProcess(versionContext, processSpec{
		Binary:    path,
		Args:      pin.VersionArgs,
		Env:       env,
		MaxStdout: toolVersionOutput,
		MaxStderr: toolVersionOutput,
	})
	if ctx.Err() != nil {
		return ToolIdentity{}, ctx.Err()
	}
	if result.Err != nil || result.ExitCode != 0 || result.OutputTruncated {
		return ToolIdentity{}, fmt.Errorf("%s version command failed", pin.Name)
	}
	lines := strings.Split(strings.TrimSuffix(string(result.Stdout), "\n"), "\n")
	if len(lines) != 1 {
		return ToolIdentity{}, fmt.Errorf("%s version output is not a single line", pin.Name)
	}
	fields := strings.Fields(lines[0])
	if len(fields) != 2 || fields[1] != pin.Version {
		return ToolIdentity{}, fmt.Errorf("%s version does not match the pinned release %s", pin.Name, pin.Version)
	}
	return ToolIdentity{Name: pin.Name, Version: pin.Version, SHA256: digest}, nil
}

func fileDigest(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("not a regular file")
	}
	if info.Size() > maxToolBytes {
		return "", errors.New("file exceeds the tool size limit")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, io.LimitReader(file, maxToolBytes+1)); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// toolEnvironment gives Bazel and Target Determinator a scratch HOME and
// temporary directory and hides Git's user and system configuration, so the
// tools cannot read credentials or configuration from the caller's account.
func toolEnvironment(home, temp string) []string {
	return append(restrictedGitEnvironment(temp), "HOME="+home)
}
