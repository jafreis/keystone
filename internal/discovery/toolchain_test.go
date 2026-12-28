package discovery

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

type committedToolchain struct {
	Host struct {
		OS           string `json:"os"`
		Architecture string `json:"architecture"`
	} `json:"host"`
	Bazel struct {
		Release     string   `json:"release"`
		SHA256      string   `json:"sha256"`
		VersionArgs []string `json:"version_args"`
	} `json:"bazel"`
	TargetDeterminator struct {
		Release     string   `json:"release"`
		SHA256      string   `json:"sha256"`
		VersionArgs []string `json:"version_args"`
	} `json:"target_determinator"`
}

func TestPinnedToolchainMatchesCommittedManifest(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "discovery", "toolchain.json"))
	if err != nil {
		t.Fatal(err)
	}
	var committed committedToolchain
	if err := json.Unmarshal(data, &committed); err != nil {
		t.Fatal(err)
	}
	pinned, err := PinnedToolchain(committed.Host.OS, committed.Host.Architecture)
	if err != nil {
		t.Fatalf("PinnedToolchain(%s, %s) error = %v", committed.Host.OS, committed.Host.Architecture, err)
	}
	if pinned.Bazel.Version != committed.Bazel.Release || pinned.Bazel.SHA256 != committed.Bazel.SHA256 ||
		!reflect.DeepEqual(pinned.Bazel.VersionArgs, committed.Bazel.VersionArgs) {
		t.Fatalf("bazel pin = %#v, committed = %#v", pinned.Bazel, committed.Bazel)
	}
	if pinned.TargetDeterminator.Version != committed.TargetDeterminator.Release ||
		pinned.TargetDeterminator.SHA256 != committed.TargetDeterminator.SHA256 ||
		!reflect.DeepEqual(pinned.TargetDeterminator.VersionArgs, committed.TargetDeterminator.VersionArgs) {
		t.Fatalf("target determinator pin = %#v, committed = %#v", pinned.TargetDeterminator, committed.TargetDeterminator)
	}
}

func TestPinnedToolchainRejectsUnsupportedHosts(t *testing.T) {
	for _, host := range [][2]string{{"darwin", "arm64"}, {"linux", "arm64"}, {"windows", "amd64"}} {
		if _, err := PinnedToolchain(host[0], host[1]); err == nil {
			t.Fatalf("PinnedToolchain(%s, %s) succeeded; want an unsupported-host error", host[0], host[1])
		}
	}
}

func writeFakeTool(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func digestOfFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestVerifyToolNeverExecutesAWrongDigest(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "executed")
	tool := writeFakeTool(t, "bazel", "touch "+marker+"\necho 'bazel 9.3.3'\n")
	pin := ToolPin{Name: "bazel", Version: "9.3.3", SHA256: "0000000000000000000000000000000000000000000000000000000000000000", VersionArgs: []string{"--version"}}
	if _, err := verifyTool(t.Context(), tool, pin, testToolEnvironment(t)); err == nil {
		t.Fatal("verifyTool() accepted a wrong digest")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("tool executed before its digest was verified")
	}
}

func TestVerifyToolAcceptsMatchingDigestAndVersion(t *testing.T) {
	tool := writeFakeTool(t, "target-determinator.linux.amd64", "echo 'target-determinator.linux.amd64 v0.1.11'\n")
	pin := ToolPin{Name: "target-determinator", Version: "v0.1.11", SHA256: digestOfFile(t, tool), VersionArgs: []string{"-version"}}
	identity, err := verifyTool(t.Context(), tool, pin, testToolEnvironment(t))
	if err != nil {
		t.Fatalf("verifyTool() error = %v", err)
	}
	if identity.Version != "v0.1.11" || identity.SHA256 != pin.SHA256 || identity.Name != "target-determinator" {
		t.Fatalf("identity = %#v", identity)
	}
}

func TestVerifyToolRejectsVersionMismatchAndMultipleLines(t *testing.T) {
	tests := map[string]string{
		"older release":   "echo 'bazel 9.3.2'\n",
		"two lines":       "echo 'bazel 9.3.3'\necho 'extra'\n",
		"nonzero exit":    "echo 'bazel 9.3.3'\nexit 3\n",
		"extra fields":    "echo 'bazel 9.3.3 nightly'\n",
		"missing version": "echo 'bazel'\n",
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			tool := writeFakeTool(t, "bazel", body)
			pin := ToolPin{Name: "bazel", Version: "9.3.3", SHA256: digestOfFile(t, tool), VersionArgs: []string{"--version"}}
			if _, err := verifyTool(t.Context(), tool, pin, testToolEnvironment(t)); err == nil {
				t.Fatalf("verifyTool() accepted %s", name)
			}
		})
	}
}

func TestVerifyToolRequiresAbsoluteRegularFile(t *testing.T) {
	pin := ToolPin{Name: "bazel", Version: "9.3.3", SHA256: "00", VersionArgs: []string{"--version"}}
	if _, err := verifyTool(t.Context(), "bazel", pin, testToolEnvironment(t)); err == nil {
		t.Fatal("relative tool path accepted")
	}
	if _, err := verifyTool(t.Context(), t.TempDir(), pin, testToolEnvironment(t)); err == nil {
		t.Fatal("directory accepted as a tool")
	}
}

func testToolEnvironment(t *testing.T) []string {
	t.Helper()
	home := t.TempDir()
	return toolEnvironment(home, home)
}
