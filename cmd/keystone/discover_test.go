package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jafreis/keystone/internal/discovery"
)

const discoverConfig = `apiVersion: keystone/v1alpha1
workspaceRoot: .
bazel:
  version: 9.3.3
  platform: host
  analysisFlags:
    - --define=fixture_flavor=default
discovery:
  scope: //cases:all
`

// gitForTest runs Git in dir with inherited GIT_* variables removed, so the
// fixture cannot act on the repository that launched the test.
func gitForTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", dir}, args...)...)
	environment := []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "GIT_") {
			environment = append(environment, entry)
		}
	}
	command.Env = append(environment, "GIT_AUTHOR_NAME=Keystone Test", "GIT_AUTHOR_EMAIL=keystone-test@example.invalid",
		"GIT_COMMITTER_NAME=Keystone Test", "GIT_COMMITTER_EMAIL=keystone-test@example.invalid")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func commitFilesForTest(t *testing.T, repo, message string, files map[string]string) string {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(repo, name)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitForTest(t, repo, "add", "-A")
	gitForTest(t, repo, "commit", "-q", "-m", message)
	return gitForTest(t, repo, "rev-parse", "HEAD")
}

// discoveryFixture is a committed base and head, with fake tools that write to
// one event log. Scratch storage uses TMPDIR, so tests can check its removal.
type discoveryFixture struct {
	repo    string
	base    string
	head    string
	bazel   string
	td      string
	events  string
	args    string
	scratch string
}

func newDiscoveryFixture(t *testing.T) discoveryFixture {
	t.Helper()
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitForTest(t, repo, "init", "-q")
	base := commitFilesForTest(t, repo, "base", map[string]string{
		"keystone.yaml": discoverConfig,
		"MODULE.bazel":  "module(name = 'fixture')\n",
		"history.txt":   "base\n",
	})
	head := commitFilesForTest(t, repo, "head", map[string]string{"history.txt": "head\n"})
	fixture := discoveryFixture{
		repo:    repo,
		base:    base,
		head:    head,
		bazel:   filepath.Join(dir, "bazel"),
		td:      filepath.Join(dir, "target-determinator.linux.amd64"),
		events:  filepath.Join(dir, "events.log"),
		args:    filepath.Join(dir, "td-args"),
		scratch: filepath.Join(dir, "scratch"),
	}
	if err := os.Mkdir(fixture.scratch, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", fixture.scratch)
	fixture.writeTools(t, "printf '//cases:direct\\n'\n")
	return fixture
}

func (fx discoveryFixture) writeTools(t *testing.T, tdBody string) {
	t.Helper()
	bazel := `case "$*" in
  *--version*) echo "bazel 9.3.3"; exit 0 ;;
  *shutdown*) echo "shutdown" >> ` + fx.events + `; exit 0 ;;
  *"repr(target)"*) exit 0 ;;
  *cquery*) echo "cquery" >> ` + fx.events + `; printf '//cases:direct\n//cases:transitive\n'; exit 0 ;;
esac
exit 2
`
	td := `case "$1" in
  -version) echo "target-determinator.linux.amd64 v0.1.11"; exit 0 ;;
esac
printf '%s\n' "$@" > ` + fx.args + `
echo "td" >> ` + fx.events + `
` + tdBody
	if err := os.WriteFile(fx.bazel, []byte("#!/bin/sh\n"+bazel), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fx.td, []byte("#!/bin/sh\n"+td), 0o700); err != nil {
		t.Fatal(err)
	}
}

func (fx discoveryFixture) useFakeToolchain(t *testing.T) {
	t.Helper()
	bazelSum := fileSHA256(t, fx.bazel)
	tdSum := fileSHA256(t, fx.td)
	previous := hostToolchain
	hostToolchain = func() (discovery.Toolchain, error) {
		return discovery.Toolchain{
			Bazel:              discovery.ToolPin{Name: "bazel", Version: "9.3.3", SHA256: bazelSum, VersionArgs: []string{"--version"}},
			TargetDeterminator: discovery.ToolPin{Name: "target-determinator", Version: "v0.1.11", SHA256: tdSum, VersionArgs: []string{"-version"}},
		}, nil
	}
	t.Cleanup(func() { hostToolchain = previous })
}

func fileSHA256(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (fx discoveryFixture) discoverArgs(manifest string, extra ...string) []string {
	args := []string{
		"discover", "--repo", fx.repo,
		"--head", fx.head, "--destination", fx.base,
		"--bazel", fx.bazel, "--target-determinator", fx.td,
		"--manifest", manifest,
	}
	return append(args, extra...)
}

func (fx discoveryFixture) eventLog(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(fx.events)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

func requireScratchRemoved(t *testing.T, fx discoveryFixture) {
	t.Helper()
	entries, err := os.ReadDir(fx.scratch)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("scratch storage left behind: %v", entries)
	}
}

func TestDiscoverWritesManifestAndReceipt(t *testing.T) {
	fx := newDiscoveryFixture(t)
	fx.useFakeToolchain(t)
	manifest := filepath.Join(t.TempDir(), "selection.json")
	var stdout, stderr strings.Builder
	code := run(fx.discoverArgs(manifest), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run() code = %d, stderr = %q", code, stderr.String())
	}

	lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")
	wantResolved := "keystone: resolved head " + fx.head + " base " + fx.base + " reason pr_merge_base"
	if len(lines) != 1 || lines[0] != wantResolved {
		t.Fatalf("stderr = %q, want exactly %q", stderr.String(), wantResolved)
	}

	var receipt struct {
		Manifest string `json:"manifest"`
		SHA256   string `json:"sha256"`
		Mode     string `json:"mode"`
		Reason   string `json:"reason"`
		Count    int    `json:"count"`
	}
	if err := json.Unmarshal([]byte(stdout.String()), &receipt); err != nil {
		t.Fatalf("stdout is not one JSON receipt: %v; stdout=%q", err, stdout.String())
	}
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if receipt.Manifest != manifest || receipt.SHA256 != hex.EncodeToString(sum[:]) || receipt.Mode != "affected" ||
		receipt.Reason != "pr_merge_base" || receipt.Count != 1 {
		t.Fatalf("receipt = %#v", receipt)
	}

	var written struct {
		HeadSha   string `json:"headSha"`
		Selection struct {
			Labels []string `json:"labels"`
		} `json:"selection"`
	}
	if err := json.Unmarshal(data, &written); err != nil {
		t.Fatal(err)
	}
	if written.HeadSha != fx.head || !reflect.DeepEqual(written.Selection.Labels, []string{"//cases:direct"}) {
		t.Fatalf("manifest = %#v", written)
	}
	requireScratchRemoved(t, fx)
}

func TestDiscoverReportsFullScopeDiagnosticOnStderrOnly(t *testing.T) {
	fx := newDiscoveryFixture(t)
	fx.writeTools(t, "echo 'unknown target determinator flag' >&2\nexit 1\n")
	fx.useFakeToolchain(t)
	manifest := filepath.Join(t.TempDir(), "selection.json")
	var stdout, stderr strings.Builder
	if code := run(fx.discoverArgs(manifest), &stdout, &stderr); code != 0 {
		t.Fatalf("run() code = %d, stderr = %q", code, stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "resolved head") ||
		!strings.HasPrefix(lines[1], "keystone: full scope comparison_failed: ") ||
		!strings.Contains(lines[1], "unknown target determinator flag") {
		t.Fatalf("stderr = %q, want the resolved line then the full-scope diagnostic", stderr.String())
	}
	if strings.Contains(stdout.String(), "unknown target determinator flag") {
		t.Fatalf("stdout = %q; the diagnostic belongs on stderr only", stdout.String())
	}
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "unknown target determinator flag") {
		t.Fatal("the diagnostic leaked into the manifest")
	}
}

func TestDiscoverRejectsInvalidRepositoryIDBeforeRunningTools(t *testing.T) {
	fx := newDiscoveryFixture(t)
	fx.useFakeToolchain(t)
	manifest := filepath.Join(t.TempDir(), "selection.json")
	var stdout, stderr strings.Builder
	if code := run(fx.discoverArgs(manifest, "--repository-id", "bad/id"), &stdout, &stderr); code != 2 {
		t.Fatalf("run() code = %d, want 2; stderr = %q", code, stderr.String())
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), "--repository-id") || fx.eventLog(t) != nil {
		t.Fatalf("stdout=%q stderr=%q; an invalid repository identity must stop before the tools run", stdout.String(), stderr.String())
	}
}

func TestDiscoverValidateOnlyRejectsExplicitRepositoryID(t *testing.T) {
	fx := newDiscoveryFixture(t)
	var stdout, stderr strings.Builder
	args := []string{"discover", "--repo", fx.repo, "--validate-only", "--repository-id", "local"}
	if code := run(args, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "--validate-only cannot be combined") {
		t.Fatalf("run() code = %d, stderr = %q; an explicit repository identity is an execution flag", code, stderr.String())
	}
}

func TestDiscoverRejectsMissingManifestDirectoryBeforeRunningTools(t *testing.T) {
	fx := newDiscoveryFixture(t)
	fx.useFakeToolchain(t)
	manifest := filepath.Join(t.TempDir(), "missing", "selection.json")
	var stdout, stderr strings.Builder
	if code := run(fx.discoverArgs(manifest), &stdout, &stderr); code != 1 {
		t.Fatalf("run() code = %d, want 1; stderr = %q", code, stderr.String())
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), "manifest directory") || fx.eventLog(t) != nil {
		t.Fatalf("stdout=%q stderr=%q; an unusable manifest directory must stop before the tools run", stdout.String(), stderr.String())
	}
}

func TestDiscoverIgnoresUncommittedConfigurationEdits(t *testing.T) {
	fx := newDiscoveryFixture(t)
	fx.useFakeToolchain(t)
	edited := strings.Replace(discoverConfig, "fixture_flavor=default", "fixture_flavor=changed", 1)
	if err := os.WriteFile(filepath.Join(fx.repo, "keystone.yaml"), []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(t.TempDir(), "selection.json")
	var stdout, stderr strings.Builder
	if code := run(fx.discoverArgs(manifest), &stdout, &stderr); code != 0 {
		t.Fatalf("run() code = %d, stderr = %q", code, stderr.String())
	}
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var written struct {
		Configuration struct {
			SHA256        string   `json:"sha256"`
			AnalysisFlags []string `json:"analysisFlags"`
		} `json:"configuration"`
	}
	if err := json.Unmarshal(data, &written); err != nil {
		t.Fatal(err)
	}
	committed := sha256.Sum256([]byte(discoverConfig))
	if written.Configuration.SHA256 != hex.EncodeToString(committed[:]) ||
		!reflect.DeepEqual(written.Configuration.AnalysisFlags, []string{"--define=fixture_flavor=default"}) {
		t.Fatalf("manifest used the working-tree edit: %#v", written.Configuration)
	}
}

func TestDiscoverRefusesToReplaceAnExistingManifest(t *testing.T) {
	fx := newDiscoveryFixture(t)
	fx.useFakeToolchain(t)
	manifest := filepath.Join(t.TempDir(), "selection.json")
	if err := os.WriteFile(manifest, []byte("previous\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr strings.Builder
	if code := run(fx.discoverArgs(manifest), &stdout, &stderr); code != 1 {
		t.Fatalf("run() code = %d, want 1; stderr = %q", code, stderr.String())
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), "already exists") || fx.eventLog(t) != nil {
		t.Fatalf("stdout=%q stderr=%q; the tools must not run", stdout.String(), stderr.String())
	}
	data, err := os.ReadFile(manifest)
	if err != nil || string(data) != "previous\n" {
		t.Fatalf("existing manifest changed: %q, %v", data, err)
	}
}

func TestDiscoverUsageErrorsWriteNoStdout(t *testing.T) {
	fx := newDiscoveryFixture(t)
	manifest := filepath.Join(t.TempDir(), "selection.json")
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "missing head", args: []string{"discover", "--repo", fx.repo, "--destination", fx.base, "--bazel", fx.bazel, "--target-determinator", fx.td, "--manifest", manifest}, want: "--head is required"},
		{name: "missing manifest", args: []string{"discover", "--repo", fx.repo, "--head", fx.head, "--destination", fx.base, "--bazel", fx.bazel, "--target-determinator", fx.td}, want: "--manifest is required"},
		{name: "validate with execution flags", args: append(fx.discoverArgs(manifest), "--validate-only"), want: "cannot be combined"},
		{name: "unexpected argument", args: append(fx.discoverArgs(manifest), "extra"), want: "unexpected"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			if code := run(test.args, &stdout, &stderr); code != 2 {
				t.Fatalf("run() code = %d, want 2; stderr = %q", code, stderr.String())
			}
			if stdout.Len() != 0 || !strings.Contains(stderr.String(), test.want) {
				t.Fatalf("stdout=%q stderr=%q, want %q", stdout.String(), stderr.String(), test.want)
			}
		})
	}
}

func TestDiscoverWithoutSupportedToolchainFailsBeforeRunning(t *testing.T) {
	fx := newDiscoveryFixture(t)
	previous := hostToolchain
	hostToolchain = func() (discovery.Toolchain, error) {
		return discovery.Toolchain{}, errors.New("discovery tools are pinned for linux/amd64")
	}
	t.Cleanup(func() { hostToolchain = previous })
	manifest := filepath.Join(t.TempDir(), "selection.json")
	var stdout, stderr strings.Builder
	if code := run(fx.discoverArgs(manifest), &stdout, &stderr); code != 1 {
		t.Fatalf("run() code = %d, want 1", code)
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), "execution unavailable") {
		t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
	if _, err := os.Lstat(manifest); !os.IsNotExist(err) {
		t.Fatalf("manifest was written: %v", err)
	}
}

func TestDiscoverUnreadableHeadWritesNoManifest(t *testing.T) {
	fx := newDiscoveryFixture(t)
	fx.useFakeToolchain(t)
	fx.head = strings.Repeat("e", 40)
	manifest := filepath.Join(t.TempDir(), "selection.json")
	var stdout, stderr strings.Builder
	if code := run(fx.discoverArgs(manifest), &stdout, &stderr); code != 1 {
		t.Fatalf("run() code = %d, want 1; stderr = %q", code, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q", stdout.String())
	}
	if _, err := os.Lstat(manifest); !os.IsNotExist(err) {
		t.Fatalf("manifest was written for an unreadable head: %v", err)
	}
}

func TestDiscoverCancellationStopsBazelAndWritesNoManifest(t *testing.T) {
	fx := newDiscoveryFixture(t)
	started := filepath.Join(filepath.Dir(fx.repo), "td-started")
	fx.writeTools(t, "touch "+started+"\nsleep 10\n")
	fx.useFakeToolchain(t)
	manifest := filepath.Join(t.TempDir(), "selection.json")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		for index := 0; index < 2000; index++ {
			if _, err := os.Stat(started); err == nil {
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	var stdout, stderr bytes.Buffer
	if code := runWithContext(ctx, fx.discoverArgs(manifest), &stdout, &stderr); code != 1 {
		t.Fatalf("runWithContext() code = %d, want 1; stderr = %q", code, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q", stdout.String())
	}
	if _, err := os.Lstat(manifest); !os.IsNotExist(err) {
		t.Fatalf("manifest written after cancellation: %v", err)
	}
	shutdown := false
	for _, event := range fx.eventLog(t) {
		if event == "shutdown" {
			shutdown = true
		}
	}
	if !shutdown {
		t.Fatal("Bazel was started but never shut down after cancellation")
	}
	requireScratchRemoved(t, fx)
}
