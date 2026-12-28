package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/jafreis/keystone/internal/discovery"
)

// fixtureDirectory holds the Phase 1 fixture generator and its expected labels.
// The tests read the expectations from the repository instead of copying them.
const fixtureDirectory = "../../testdata/discovery"

// fixtureExpectation is the part of testdata/discovery/expected.json that the
// comparison uses. Extra fields are ignored.
type fixtureExpectation struct {
	Format         int                    `json:"format"`
	Scope          string                 `json:"scope"`
	Platform       string                 `json:"platform"`
	ChangedInputs  []fixtureChangedInput  `json:"changed_inputs"`
	ScopeLabels    []string               `json:"scope_labels"`
	Configurations []fixtureConfiguration `json:"configurations"`
}

type fixtureChangedInput struct {
	Case   string   `json:"case"`
	Path   string   `json:"path"`
	Labels []string `json:"labels"`
}

type fixtureConfiguration struct {
	Name           string   `json:"name"`
	AnalysisFlags  []string `json:"analysis_flags"`
	ExpectedLabels []string `json:"expected_labels"`
}

// fixtureManifest decodes the fields of a written selection manifest that the
// fixture cases check.
type fixtureManifest struct {
	HeadSHA       string  `json:"headSha"`
	BaseSHA       *string `json:"baseSha"`
	Configuration struct {
		SHA256        string   `json:"sha256"`
		WorkspaceRoot string   `json:"workspaceRoot"`
		Platform      string   `json:"platform"`
		AnalysisFlags []string `json:"analysisFlags"`
		Scope         string   `json:"scope"`
	} `json:"configuration"`
	Tools struct {
		Bazel              fixtureToolRecord `json:"bazel"`
		TargetDeterminator fixtureToolRecord `json:"targetDeterminator"`
	} `json:"tools"`
	Selection struct {
		Mode       string   `json:"mode"`
		Reason     string   `json:"reason"`
		ScopeCount int      `json:"scopeCount"`
		Labels     []string `json:"labels"`
	} `json:"selection"`
}

type fixtureToolRecord struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

// fixtureCheckout is a freshly generated fixture repository for one flavor.
type fixtureCheckout struct {
	repo     string
	base     string
	head     string
	headTree string
}

// fixtureTools are the Bazel and Target Determinator binaries for one case, the
// toolchain pins that Keystone must accept for them, and the fake-tool logs.
type fixtureTools struct {
	bazel     string
	td        string
	events    string // fake event log; empty when the tools are real and cannot log
	args      string // Target Determinator argument record; empty when not recorded
	toolchain discovery.Toolchain
}

// fixtureLane supplies the tools for each case. The fake lane runs everywhere;
// the pinned lane runs the real pinned Bazel and Target Determinator.
type fixtureLane struct {
	// tools prepares one case. faults names an injected Target Determinator
	// fault, or is empty for an ordinary run.
	tools func(t *testing.T, faults string) fixtureTools
}

// fixtureRun is the observable result of one Keystone invocation.
type fixtureRun struct {
	code     int
	stdout   string
	stderr   string
	manifest string
	scratch  string
}

// fixtureWant describes an expected successful selection.
type fixtureWant struct {
	flavor string
	mode   string
	// reason is the selection reason written to the manifest. resolved is the
	// reason on the stderr line. A full selection also prints one full-scope
	// diagnostic, even when its reason equals resolved, as missing history does.
	reason   string
	resolved string
	// base is empty when no usable base exists, which records a null baseSha.
	base                  string
	labels                []string
	targetDeterminatorRan bool
}

func TestFixtureSelectionFakeTools(t *testing.T) {
	expected := loadFixtureExpectation(t)
	runFixtureScenarios(t, expected, fakeFixtureLane(expected))
}

// TestFixtureSelectionPinnedTools runs the same cases with the real pinned
// tools. It is skipped unless both variables are set, and it fails when only one
// is set, so a partial configuration cannot pass unnoticed.
func TestFixtureSelectionPinnedTools(t *testing.T) {
	bazel := os.Getenv("KEYSTONE_TEST_BAZEL")
	td := os.Getenv("KEYSTONE_TEST_TARGET_DETERMINATOR")
	switch {
	case bazel == "" && td == "":
		t.Skip("set KEYSTONE_TEST_BAZEL and KEYSTONE_TEST_TARGET_DETERMINATOR to run the pinned fixture lane")
	case bazel == "" || td == "":
		t.Fatal("KEYSTONE_TEST_BAZEL and KEYSTONE_TEST_TARGET_DETERMINATOR must be set together")
	}
	bazelPath, err := filepath.Abs(bazel)
	if err != nil {
		t.Fatal(err)
	}
	tdPath, err := filepath.Abs(td)
	if err != nil {
		t.Fatal(err)
	}
	expected := loadFixtureExpectation(t)
	runFixtureScenarios(t, expected, pinnedFixtureLane(expected, bazelPath, tdPath))
}

func runFixtureScenarios(t *testing.T, expected fixtureExpectation, lane fixtureLane) {
	t.Run("changed flavor", func(t *testing.T) {
		fx := newFixtureCheckout(t, "changed")
		tools := lane.tools(t, "")
		run := runFixtureSelection(t, fx.repo, fx.head, fx.base, tools)
		requireFixtureSelection(t, expected, fx, tools, run, fixtureWant{
			flavor:                "changed",
			mode:                  "affected",
			reason:                "pr_merge_base",
			resolved:              "pr_merge_base",
			base:                  fx.base,
			labels:                fixtureConfigurationNamed(t, expected, "changed").ExpectedLabels,
			targetDeterminatorRan: true,
		})
	})

	t.Run("default flavor", func(t *testing.T) {
		fx := newFixtureCheckout(t, "default")
		tools := lane.tools(t, "")
		run := runFixtureSelection(t, fx.repo, fx.head, fx.base, tools)
		requireFixtureSelection(t, expected, fx, tools, run, fixtureWant{
			flavor:                "default",
			mode:                  "affected",
			reason:                "pr_merge_base",
			resolved:              "pr_merge_base",
			base:                  fx.base,
			labels:                fixtureConfigurationNamed(t, expected, "default").ExpectedLabels,
			targetDeterminatorRan: true,
		})
	})

	for _, fault := range []struct{ name, mode string }{
		{name: "diagnostic line", mode: "diagnostic"},
		{name: "label without a final newline", mode: "unterminated"},
		{name: "out-of-scope label", mode: "out-of-scope"},
	} {
		t.Run("malformed output: "+fault.name, func(t *testing.T) {
			fx := newFixtureCheckout(t, "default")
			tools := lane.tools(t, fault.mode)
			run := runFixtureSelection(t, fx.repo, fx.head, fx.base, tools)
			requireFixtureSelection(t, expected, fx, tools, run, fixtureWant{
				flavor:                "default",
				mode:                  "full",
				reason:                "comparison_output_invalid",
				resolved:              "pr_merge_base",
				base:                  fx.base,
				labels:                expected.ScopeLabels,
				targetDeterminatorRan: true,
			})
		})
	}

	t.Run("missing history", func(t *testing.T) {
		fx := newFixtureCheckout(t, "default")
		shallow := cloneShallowFixture(t, fx)
		tools := lane.tools(t, "")
		run := runFixtureSelection(t, shallow, fx.head, fx.base, tools)
		requireFixtureSelection(t, expected, fx, tools, run, fixtureWant{
			flavor:                "default",
			mode:                  "full",
			reason:                "pr_history_incomplete",
			resolved:              "pr_history_incomplete",
			labels:                expected.ScopeLabels,
			targetDeterminatorRan: false,
		})
	})

	for _, head := range []struct {
		name string
		sha  func(fx fixtureCheckout) string
	}{
		{name: "absent revision", sha: func(fixtureCheckout) string { return strings.Repeat("e", 40) }},
		{name: "tree instead of commit", sha: func(fx fixtureCheckout) string { return fx.headTree }},
	} {
		t.Run("broken head: "+head.name, func(t *testing.T) {
			fx := newFixtureCheckout(t, "changed")
			tools := lane.tools(t, "")
			run := runFixtureSelection(t, fx.repo, head.sha(fx), fx.base, tools)
			requireFixtureFailure(t, tools, run)
		})
	}
}

// fakeFixtureLane uses a fake Bazel and a fake Target Determinator on every host.
// The fake Target Determinator maps the paths that git reports between the base
// it receives and head, so a wrong base, checkout or flag changes its output.
func fakeFixtureLane(expected fixtureExpectation) fixtureLane {
	return fixtureLane{tools: func(t *testing.T, faults string) fixtureTools {
		t.Helper()
		dir := t.TempDir()
		events := filepath.Join(dir, "events.log")
		args := filepath.Join(dir, "td-args")
		bazel := filepath.Join(dir, "bazel")
		td := filepath.Join(dir, "target-determinator.linux.amd64")
		writeFixtureScript(t, bazel, fakeBazelScript(expected.ScopeLabels, events))
		writeFixtureScript(t, td, fakeTargetDeterminatorScript(t, expected, events, args, faults))
		return fixtureTools{
			bazel:     bazel,
			td:        td,
			events:    events,
			args:      args,
			toolchain: fakeFixtureToolchain(t, bazel, td),
		}
	}}
}

// pinnedFixtureLane uses the real pinned Bazel and Target Determinator. The
// malformed-output cases keep the real Bazel, so it still resolves the full
// scope, and replace only the Target Determinator with a fake that injects the
// fault. Its digest is recorded in the toolchain for that case.
func pinnedFixtureLane(expected fixtureExpectation, bazel, td string) fixtureLane {
	return fixtureLane{tools: func(t *testing.T, faults string) fixtureTools {
		t.Helper()
		pinned, err := discovery.PinnedToolchain(runtime.GOOS, runtime.GOARCH)
		if err != nil {
			t.Fatal(err)
		}
		if faults == "" {
			return fixtureTools{bazel: bazel, td: td, toolchain: pinned}
		}
		dir := t.TempDir()
		args := filepath.Join(dir, "td-args")
		fake := filepath.Join(dir, "target-determinator.linux.amd64")
		writeFixtureScript(t, fake, fakeTargetDeterminatorScript(t, expected, "", args, faults))
		pinned.TargetDeterminator.SHA256 = fileSHA256(t, fake)
		return fixtureTools{bazel: bazel, td: fake, args: args, toolchain: pinned}
	}}
}

func loadFixtureExpectation(t *testing.T) fixtureExpectation {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(fixtureDirectory, "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var expected fixtureExpectation
	if err := json.Unmarshal(data, &expected); err != nil {
		t.Fatalf("expected.json is not valid: %v", err)
	}
	if expected.Format != 1 || expected.Scope != "//cases:all" || expected.Platform != "host" {
		t.Fatalf("expected.json has format %d, scope %q and platform %q", expected.Format, expected.Scope, expected.Platform)
	}
	if len(expected.ScopeLabels) != 7 || !sort.StringsAreSorted(expected.ScopeLabels) {
		t.Fatalf("expected.json scope_labels must hold seven sorted labels: %v", expected.ScopeLabels)
	}
	return expected
}

func fixtureConfigurationNamed(t *testing.T, expected fixtureExpectation, name string) fixtureConfiguration {
	t.Helper()
	for _, configuration := range expected.Configurations {
		if configuration.Name == name {
			return configuration
		}
	}
	t.Fatalf("expected.json has no %s configuration", name)
	return fixtureConfiguration{}
}

// newFixtureCheckout runs init.sh for flavor in a new directory and checks that
// the printed revisions match the refs in the repository.
func newFixtureCheckout(t *testing.T, flavor string) fixtureCheckout {
	t.Helper()
	script, err := filepath.Abs(filepath.Join(fixtureDirectory, "init.sh"))
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(t.TempDir(), "fixture")
	output, err := exec.Command(script, repo, flavor).CombinedOutput()
	if err != nil {
		t.Fatalf("init.sh %s: %v\n%s", flavor, err, output)
	}
	var base, head string
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			t.Fatalf("init.sh printed %q, want two revision lines", output)
		}
		switch fields[0] {
		case "fixture-base":
			base = fields[1]
		case "fixture-head":
			head = fields[1]
		default:
			t.Fatalf("init.sh printed unexpected line %q", line)
		}
	}
	if base == "" || head == "" {
		t.Fatalf("init.sh printed %q, want fixture-base and fixture-head", output)
	}
	if got := gitForTest(t, repo, "rev-parse", "fixture-base"); got != base {
		t.Fatalf("fixture-base = %s, init.sh printed %s", got, base)
	}
	if got := gitForTest(t, repo, "rev-parse", "fixture-head"); got != head {
		t.Fatalf("fixture-head = %s, init.sh printed %s", got, head)
	}
	return fixtureCheckout{
		repo:     repo,
		base:     base,
		head:     head,
		headTree: gitForTest(t, repo, "rev-parse", "fixture-head^{tree}"),
	}
}

// cloneShallowFixture clones only the head commit, so the base is absent.
func cloneShallowFixture(t *testing.T, fx fixtureCheckout) string {
	t.Helper()
	clone := filepath.Join(t.TempDir(), "shallow")
	gitForTest(t, filepath.Dir(clone), "clone", "-q", "--depth=1", "--no-local", "file://"+fx.repo, clone)
	return clone
}

// runFixtureSelection runs the CLI with scratch storage in a directory that
// starts empty, so the test can check that Keystone removes everything it made.
func runFixtureSelection(t *testing.T, repo, head, destination string, tools fixtureTools) fixtureRun {
	t.Helper()
	// The manifest directory is created before TMPDIR changes, so it is not
	// counted as scratch storage.
	manifest := filepath.Join(t.TempDir(), "selection.json")
	scratch, err := os.MkdirTemp("", "keystone-fixture-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(scratch) })
	t.Setenv("TMPDIR", scratch)

	previous := hostToolchain
	hostToolchain = func() (discovery.Toolchain, error) {
		return tools.toolchain, nil
	}
	t.Cleanup(func() { hostToolchain = previous })

	var stdout, stderr strings.Builder
	code := run([]string{
		"discover", "--repo", repo,
		"--head", head, "--destination", destination,
		"--bazel", tools.bazel, "--target-determinator", tools.td,
		"--manifest", manifest,
	}, &stdout, &stderr)
	return fixtureRun{code: code, stdout: stdout.String(), stderr: stderr.String(), manifest: manifest, scratch: scratch}
}

func requireFixtureSelection(t *testing.T, expected fixtureExpectation, fx fixtureCheckout, tools fixtureTools, result fixtureRun, want fixtureWant) {
	t.Helper()
	if result.code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr = %q", result.code, result.stderr)
	}

	base := "none"
	if want.base != "" {
		base = want.base
	}
	// Stderr is the resolved line, plus one full-scope diagnostic for a full
	// selection. Any other line, such as a cleanup warning, fails the check.
	wantLines := 1
	if want.mode == "full" {
		wantLines = 2
	}
	lines := strings.Split(strings.TrimSuffix(result.stderr, "\n"), "\n")
	if len(lines) != wantLines {
		t.Fatalf("stderr has %d lines, want %d: %q", len(lines), wantLines, result.stderr)
	}
	wantResolved := "keystone: resolved head " + fx.head + " base " + base + " reason " + want.resolved
	if lines[0] != wantResolved {
		t.Fatalf("stderr first line = %q, want %q", lines[0], wantResolved)
	}
	if want.mode == "full" {
		prefix := "keystone: full scope " + want.reason + ": "
		if !strings.HasPrefix(lines[1], prefix) {
			t.Fatalf("stderr second line = %q, want a full-scope diagnostic beginning %q", lines[1], prefix)
		}
	}

	data, err := os.ReadFile(result.manifest)
	if err != nil {
		t.Fatal(err)
	}
	var manifest fixtureManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	requireFixtureLabels(t, manifest.Selection.Labels, want.labels)

	sum := sha256.Sum256(data)
	var receipt struct {
		Manifest string `json:"manifest"`
		SHA256   string `json:"sha256"`
		Mode     string `json:"mode"`
		Reason   string `json:"reason"`
		Count    int    `json:"count"`
	}
	if err := json.Unmarshal([]byte(result.stdout), &receipt); err != nil {
		t.Fatalf("stdout is not one JSON receipt: %v; stdout = %q", err, result.stdout)
	}
	if receipt.Manifest != result.manifest || receipt.SHA256 != hex.EncodeToString(sum[:]) ||
		receipt.Mode != want.mode || receipt.Reason != want.reason || receipt.Count != len(want.labels) {
		t.Fatalf("receipt = %#v, want mode %s reason %s count %d", receipt, want.mode, want.reason, len(want.labels))
	}

	if manifest.HeadSHA != fx.head {
		t.Fatalf("headSha = %s, want %s", manifest.HeadSHA, fx.head)
	}
	if want.base == "" {
		if manifest.BaseSHA != nil {
			t.Fatalf("baseSha = %q, want null", *manifest.BaseSHA)
		}
	} else if manifest.BaseSHA == nil || *manifest.BaseSHA != want.base {
		t.Fatalf("baseSha = %v, want %s", manifest.BaseSHA, want.base)
	}
	if manifest.Selection.Mode != want.mode || manifest.Selection.Reason != want.reason {
		t.Fatalf("selection = %s/%s, want %s/%s", manifest.Selection.Mode, manifest.Selection.Reason, want.mode, want.reason)
	}
	if manifest.Selection.ScopeCount != len(expected.ScopeLabels) {
		t.Fatalf("scopeCount = %d, want %d", manifest.Selection.ScopeCount, len(expected.ScopeLabels))
	}

	config := fixtureConfigurationNamed(t, expected, want.flavor)
	committed, err := os.ReadFile(filepath.Join(fixtureDirectory, "keystone", want.flavor+".yaml"))
	if err != nil {
		t.Fatal(err)
	}
	committedSum := sha256.Sum256(committed)
	if manifest.Configuration.SHA256 != hex.EncodeToString(committedSum[:]) {
		t.Fatalf("configuration sha256 = %s, want the committed %s file", manifest.Configuration.SHA256, want.flavor)
	}
	if !reflect.DeepEqual(manifest.Configuration.AnalysisFlags, config.AnalysisFlags) ||
		manifest.Configuration.Scope != expected.Scope || manifest.Configuration.Platform != expected.Platform ||
		manifest.Configuration.WorkspaceRoot != "." {
		t.Fatalf("configuration = %#v, want flags %v, scope %s, platform %s", manifest.Configuration, config.AnalysisFlags, expected.Scope, expected.Platform)
	}
	if manifest.Tools.Bazel.Version != tools.toolchain.Bazel.Version ||
		!strings.EqualFold(manifest.Tools.Bazel.SHA256, tools.toolchain.Bazel.SHA256) ||
		manifest.Tools.TargetDeterminator.Version != tools.toolchain.TargetDeterminator.Version ||
		!strings.EqualFold(manifest.Tools.TargetDeterminator.SHA256, tools.toolchain.TargetDeterminator.SHA256) {
		t.Fatalf("tools = %#v, want the pinned toolchain", manifest.Tools)
	}

	requireFixtureTargetDeterminator(t, tools, fx.base, expected.Scope, config.AnalysisFlags, want.targetDeterminatorRan)
	// Every successful run starts Bazel, so the fake log must end with a shutdown.
	if tools.events != "" {
		if events := fixtureEvents(t, tools.events); !containsString(events, "shutdown") {
			t.Fatalf("Bazel was not shut down after a successful selection; events = %v", events)
		}
	}
	requireFixtureScratchRemoved(t, result.scratch)
}

// requireFixtureFailure checks that an unreadable head writes nothing, reports
// head_unreadable as its only stderr line, and starts no tool.
func requireFixtureFailure(t *testing.T, tools fixtureTools, result fixtureRun) {
	t.Helper()
	if result.code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr = %q", result.code, result.stderr)
	}
	if result.stdout != "" {
		t.Fatalf("stdout = %q, want empty", result.stdout)
	}
	// The failure returns before the resolved line, so this is the only line. The
	// prefix also rules out a resolved head, which would mean discovery went on.
	const prefix = "keystone: discovery failed: head_unreadable: "
	lines := strings.Split(strings.TrimSuffix(result.stderr, "\n"), "\n")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], prefix) {
		t.Fatalf("stderr = %q, want one line beginning %q", result.stderr, prefix)
	}
	if _, err := os.Lstat(result.manifest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("manifest exists after a failed run: %v", err)
	}
	// An unreadable head fails before any tool runs, so the fake logs must be
	// empty: no Bazel version check, no Bazel query, no shutdown and no Target
	// Determinator.
	if tools.events != "" {
		if events := fixtureEvents(t, tools.events); events != nil {
			t.Fatalf("tools ran for an unreadable head: %v", events)
		}
	}
	if tools.args != "" {
		if _, err := os.Lstat(tools.args); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Target Determinator ran for an unreadable head: %v", err)
		}
	}
	requireFixtureScratchRemoved(t, result.scratch)
}

// requireFixtureTargetDeterminator checks whether Target Determinator ran. With
// the fake tools, a run must record its base as the last argument, the scope and
// the flavor flag. The real tools record nothing, so only the fake records are
// checked.
func requireFixtureTargetDeterminator(t *testing.T, tools fixtureTools, base, scope string, flags []string, ran bool) {
	t.Helper()
	if tools.events != "" {
		if got := containsString(fixtureEvents(t, tools.events), "td"); got != ran {
			t.Fatalf("Target Determinator ran = %v, want %v", got, ran)
		}
	}
	if tools.args == "" {
		return
	}
	data, err := os.ReadFile(tools.args)
	if !ran {
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Target Determinator recorded arguments %q, want none", data)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if args[len(args)-1] != base {
		t.Fatalf("last argument = %q, want the base %s", args[len(args)-1], base)
	}
	if index := indexOfString(args, "-targets"); index < 0 || index+1 >= len(args) || args[index+1] != scope {
		t.Fatalf("arguments %q do not pass the scope %s", args, scope)
	}
	for _, flag := range flags {
		if !containsString(args, flag) {
			t.Fatalf("arguments %q do not pass the analysis flag %s", args, flag)
		}
	}
}

func requireFixtureLabels(t *testing.T, got, want []string) {
	t.Helper()
	gotSet := make(map[string]bool, len(got))
	for _, label := range got {
		gotSet[label] = true
	}
	wantSet := make(map[string]bool, len(want))
	for _, label := range want {
		wantSet[label] = true
	}
	var missing, unexpected []string
	for _, label := range want {
		if !gotSet[label] {
			missing = append(missing, label)
		}
	}
	for _, label := range got {
		if !wantSet[label] {
			unexpected = append(unexpected, label)
		}
	}
	if len(missing) > 0 || len(unexpected) > 0 || !reflect.DeepEqual(got, want) {
		t.Fatalf("labels %v do not match %v\n  missing: %v\n  unexpected: %v", got, want, missing, unexpected)
	}
}

func requireFixtureScratchRemoved(t *testing.T, scratch string) {
	t.Helper()
	entries, err := os.ReadDir(scratch)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("scratch storage left behind: %v", entries)
	}
}

func fakeFixtureToolchain(t *testing.T, bazel, td string) discovery.Toolchain {
	t.Helper()
	return discovery.Toolchain{
		Bazel:              discovery.ToolPin{Name: "bazel", Version: "9.3.3", SHA256: fileSHA256(t, bazel), VersionArgs: []string{"--version"}},
		TargetDeterminator: discovery.ToolPin{Name: "target-determinator", Version: "v0.1.11", SHA256: fileSHA256(t, td), VersionArgs: []string{"-version"}},
	}
}

// fakeBazelScript answers the version check, the scope query and the shutdown.
// It prints the full scope for each query, and the union is the scope. Each call
// appends its own event name to the log.
func fakeBazelScript(labels []string, events string) string {
	quoted := make([]string, 0, len(labels))
	for _, label := range labels {
		quoted = append(quoted, shellQuote(label))
	}
	return `#!/bin/sh
case "$*" in
  *--version*) echo bazel-version >> ` + shellQuote(events) + `; echo "bazel 9.3.3"; exit 0 ;;
  *shutdown*) echo shutdown >> ` + shellQuote(events) + `; exit 0 ;;
  *cquery*) echo cquery >> ` + shellQuote(events) + `; printf '%s\n' ` + strings.Join(quoted, " ") + `; exit 0 ;;
esac
exit 2
`
}

// fakeTargetDeterminatorScript records its arguments and runs. Without a fault,
// it prints one label per changed path, unsorted with a repeated label. Only the
// changed flavor selects //cases:configured. A fault replaces the output. When
// events is set, the version check logs its own event, and each run logs td.
func fakeTargetDeterminatorScript(t *testing.T, expected fixtureExpectation, events, args, faults string) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	var body string
	switch faults {
	case "":
		body = fakeTargetDeterminatorSelection(t, expected, git)
	case "diagnostic":
		body = "printf '%s\\n' '//cases:direct' 'warning: stale cache'\nexit 0\n"
	case "unterminated":
		body = "printf '%s\\n%s' '//cases:direct' '//cases:generate'\nexit 0\n"
	case "out-of-scope":
		body = "printf '%s\\n%s\\n' '//cases:direct' '//cases:outside'\nexit 0\n"
	default:
		t.Fatalf("unknown Target Determinator fault %q", faults)
	}
	var logVersion, logRun string
	if events != "" {
		logVersion = "echo target-determinator-version >> " + shellQuote(events) + "; "
		logRun = "echo td >> " + shellQuote(events) + "\n"
	}
	return `#!/bin/sh
case "$1" in
  -version) ` + logVersion + `echo "target-determinator.linux.amd64 v0.1.11"; exit 0 ;;
esac
base=
changed=0
for argument do
  base=$argument
  case "$argument" in
    --define=fixture_flavor=changed) changed=1 ;;
  esac
done
printf '%s\n' "$@" > ` + shellQuote(args) + `
` + logRun + body
}

func fakeTargetDeterminatorSelection(t *testing.T, expected fixtureExpectation, git string) string {
	t.Helper()
	var cases strings.Builder
	for _, input := range expected.ChangedInputs {
		if len(input.Labels) == 0 {
			t.Fatalf("changed input %s has no labels", input.Path)
		}
		// Repeat the first label, the way the output may repeat one.
		labels := append(append([]string{}, input.Labels...), input.Labels[0])
		quoted := make([]string, 0, len(labels))
		for _, label := range labels {
			quoted = append(quoted, shellQuote(label))
		}
		line := "printf '%s\\n' " + strings.Join(quoted, " ")
		if input.Case == "configured" {
			line = "if [ \"$changed\" = 1 ]; then " + line + "; fi"
		}
		cases.WriteString("    " + shellQuote(input.Path) + ") " + line + " ;;\n")
	}
	return "paths=$(" + shellQuote(git) + " diff --name-only \"$base\" HEAD) || exit 1\n" +
		"printf '%s\\n' \"$paths\" | while IFS= read -r path; do\n" +
		"  case \"$path\" in\n" +
		"    \"\") ;;\n" +
		cases.String() +
		"    *) echo \"unmapped changed path: $path\" >&2; exit 1 ;;\n" +
		"  esac\n" +
		"done\n"
}

func writeFixtureScript(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
}

func fixtureEvents(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

func containsString(values []string, want string) bool {
	return indexOfString(values, want) >= 0
}

func indexOfString(values []string, want string) int {
	for index, value := range values {
		if value == want {
			return index
		}
	}
	return -1
}

// shellQuote quotes a value for a POSIX shell script.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
