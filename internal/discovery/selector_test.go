package discovery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const selectorConfig = `apiVersion: keystone/v1alpha1
workspaceRoot: .
bazel:
  version: 9.3.3
  platform: host
  analysisFlags:
    - --define=fixture_flavor=default
discovery:
  scope: //cases:all
`

const selectorModule = "module(name = 'fixture')\n"

// selectorFixture is a source repository with a base and a head, plus fake
// Bazel and Target Determinator tools whose digests are injected as pins. Every
// tool writes to one event log, so tests can check ordering and shutdown.
type selectorFixture struct {
	t            *testing.T
	repo         string
	base         string
	head         string
	dir          string
	logFile      string
	argsFile     string
	nonAliasFile string
	aliasFile    string
	bazelPath    string
	tdPath       string
	cqueryBody   string
	tdBody       string
	// shutdownBody runs in the fake Bazel shutdown, after its event is logged.
	shutdownBody string
}

func commitFiles(t *testing.T, repo, message string, files map[string]string) string {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(repo, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := runGitTest(repo, "add", "-A"); err != nil {
		t.Fatal(err)
	}
	if err := runGitTest(repo, "commit", "-q", "-m", message); err != nil {
		t.Fatal(err)
	}
	head, err := runGitOutputTest(repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(head)
}

func newSelectorFixture(t *testing.T) *selectorFixture {
	t.Helper()
	repo := newRevisionRepo(t)
	base := commitFiles(t, repo, "base", map[string]string{
		"keystone.yaml": selectorConfig,
		"MODULE.bazel":  selectorModule,
		"history.txt":   "base\n",
	})
	head := commitFiles(t, repo, "head", map[string]string{"history.txt": "head\n"})
	dir := t.TempDir()
	fx := &selectorFixture{
		t:            t,
		repo:         repo,
		base:         base,
		head:         head,
		dir:          dir,
		logFile:      filepath.Join(dir, "events.log"),
		argsFile:     filepath.Join(dir, "td-args"),
		nonAliasFile: filepath.Join(dir, "non-alias.out"),
		aliasFile:    filepath.Join(dir, "alias.out"),
		cqueryBody:   "cat " + filepath.Join(dir, "non-alias.out"),
		tdBody:       "printf '//cases:direct\\n'\n",
	}
	if err := os.WriteFile(fx.nonAliasFile, []byte("//cases:direct\n//cases:transitive\n//cases:unrelated\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fx.aliasFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fx.bazelPath = filepath.Join(dir, "bazel")
	fx.tdPath = filepath.Join(dir, "target-determinator.linux.amd64")
	fx.writeTools()
	return fx
}

func (fx *selectorFixture) writeTools() {
	fx.t.Helper()
	bazel := `case "$*" in
  *--version*) echo "bazel 9.3.3"; exit 0 ;;
  *" shutdown") echo "shutdown" >> ` + fx.logFile + `; ` + fx.shutdownBody + ` exit 0 ;;
  *"repr(target)"*) echo "alias-query" >> ` + fx.logFile + `; cat ` + fx.aliasFile + `; exit 0 ;;
  *cquery*) echo "cquery" >> ` + fx.logFile + `; ` + fx.cqueryBody + `
    exit $? ;;
esac
exit 2
`
	td := `case "$1" in
  -version) echo "target-determinator.linux.amd64 v0.1.11"; exit 0 ;;
esac
printf '%s\n' "$@" > ` + fx.argsFile + `
echo "td" >> ` + fx.logFile + `
` + fx.tdBody
	if err := os.WriteFile(fx.bazelPath, []byte("#!/bin/sh\n"+bazel), 0o700); err != nil {
		fx.t.Fatal(err)
	}
	if err := os.WriteFile(fx.tdPath, []byte("#!/bin/sh\n"+td), 0o700); err != nil {
		fx.t.Fatal(err)
	}
}

func (fx *selectorFixture) toolchain() Toolchain {
	fx.t.Helper()
	return Toolchain{
		Bazel:              ToolPin{Name: "bazel", Version: "9.3.3", SHA256: digestOfFile(fx.t, fx.bazelPath), VersionArgs: []string{"--version"}},
		TargetDeterminator: ToolPin{Name: "target-determinator", Version: "v0.1.11", SHA256: digestOfFile(fx.t, fx.tdPath), VersionArgs: []string{"-version"}},
	}
}

func (fx *selectorFixture) request() SelectRequest {
	fx.writeTools()
	return SelectRequest{
		RepositoryID:           "local",
		RepositoryDir:          fx.repo,
		HeadSHA:                fx.head,
		DestinationSHA:         fx.base,
		BazelPath:              fx.bazelPath,
		TargetDeterminatorPath: fx.tdPath,
		ScratchParent:          fx.t.TempDir(),
		Toolchain:              fx.toolchain(),
		Limits:                 DefaultSelectLimits(),
	}
}

func (fx *selectorFixture) events() []string {
	fx.t.Helper()
	data, err := os.ReadFile(fx.logFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		fx.t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

func (fx *selectorFixture) shutdownRan() bool {
	for _, event := range fx.events() {
		if event == "shutdown" {
			return true
		}
	}
	return false
}

func (fx *selectorFixture) targetDeterminatorRan() bool {
	for _, event := range fx.events() {
		if event == "td" {
			return true
		}
	}
	return false
}

func requireSelection(t *testing.T, manifest Manifest, mode, reason string, labels []string) {
	t.Helper()
	if manifest.Selection.Mode != mode || manifest.Selection.Reason != reason {
		t.Fatalf("selection = %q/%q, want %q/%q", manifest.Selection.Mode, manifest.Selection.Reason, mode, reason)
	}
	if !reflect.DeepEqual(manifest.Selection.Labels, labels) {
		t.Fatalf("labels = %#v, want %#v", manifest.Selection.Labels, labels)
	}
}

func TestSelectAffectedUsesTargetDeterminatorLabelsSortedAndUnique(t *testing.T) {
	fx := newSelectorFixture(t)
	fx.tdBody = "printf '//cases:unrelated\\n//cases:direct\\n//cases:direct\\n'\n"
	manifest, err := Select(t.Context(), fx.request())
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	requireSelection(t, manifest, "affected", "pr_merge_base", []string{"//cases:direct", "//cases:unrelated"})
	if manifest.BaseSHA == nil || *manifest.BaseSHA != fx.base || manifest.HeadSHA != fx.head {
		t.Fatalf("manifest revisions = head %q base %v", manifest.HeadSHA, manifest.BaseSHA)
	}
	if manifest.Selection.ScopeCount != 3 || manifest.Baseline.Outcome != "usable_base" {
		t.Fatalf("scope count = %d, baseline = %#v", manifest.Selection.ScopeCount, manifest.Baseline)
	}
	if !fx.shutdownRan() {
		t.Fatal("Bazel was started but never shut down")
	}
}

func TestSelectEmptyDiffIsAValidEmptySelection(t *testing.T) {
	fx := newSelectorFixture(t)
	fx.tdBody = "exit 0\n"
	manifest, err := Select(t.Context(), fx.request())
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	requireSelection(t, manifest, "affected", "pr_merge_base", []string{})
}

func TestSelectEqualRevisionsUseTheEqualRevisionReason(t *testing.T) {
	fx := newSelectorFixture(t)
	fx.head = fx.base
	fx.tdBody = "exit 0\n"
	manifest, err := Select(t.Context(), fx.request())
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	requireSelection(t, manifest, "affected", "equal_revision", []string{})
}

func TestSelectNoCommonAncestorUsesFullScopeWithoutTargetDeterminator(t *testing.T) {
	fx := newSelectorFixture(t)
	tree, err := runGitOutputTest(fx.repo, "rev-parse", "HEAD^{tree}")
	if err != nil {
		t.Fatal(err)
	}
	unrelated, err := runGitOutputTest(fx.repo, "commit-tree", strings.TrimSpace(tree), "-m", "unrelated")
	if err != nil {
		t.Fatal(err)
	}
	fx.head = strings.TrimSpace(unrelated)
	manifest, err := Select(t.Context(), fx.request())
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	requireSelection(t, manifest, "full", "pr_no_common_ancestor",
		[]string{"//cases:direct", "//cases:transitive", "//cases:unrelated"})
	if manifest.BaseSHA != nil {
		t.Fatalf("full scope without a usable base recorded base %v", *manifest.BaseSHA)
	}
	if fx.targetDeterminatorRan() {
		t.Fatal("Target Determinator ran without a usable base")
	}
}

func TestSelectConfigurationChangeUsesFullScope(t *testing.T) {
	fx := newSelectorFixture(t)
	fx.head = commitFiles(t, fx.repo, "change configuration", map[string]string{
		"keystone.yaml": strings.Replace(selectorConfig, "fixture_flavor=default", "fixture_flavor=changed", 1),
	})
	manifest, err := Select(t.Context(), fx.request())
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	requireSelection(t, manifest, "full", "configuration_changed",
		[]string{"//cases:direct", "//cases:transitive", "//cases:unrelated"})
	if fx.targetDeterminatorRan() {
		t.Fatal("Target Determinator ran with changed configuration")
	}
	if manifest.BaseSHA == nil || *manifest.BaseSHA != fx.base {
		t.Fatal("usable base must stay recorded when the configuration changed")
	}
}

func TestSelectSubmoduleRepositoryUsesFullScope(t *testing.T) {
	fx := newSelectorFixture(t)
	fx.head = commitFiles(t, fx.repo, "add submodule", map[string]string{
		".gitmodules": "[submodule \"vendor\"]\n\tpath = vendor\n\turl = https://example.invalid/vendor.git\n",
	})
	manifest, err := Select(t.Context(), fx.request())
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	requireSelection(t, manifest, "full", "submodules_unsupported",
		[]string{"//cases:direct", "//cases:transitive", "//cases:unrelated"})
	if fx.targetDeterminatorRan() {
		t.Fatal("Target Determinator ran in a repository with submodules")
	}
}

func TestSelectTargetDeterminatorFailureUsesFullScope(t *testing.T) {
	fx := newSelectorFixture(t)
	fx.tdBody = "printf '//cases:direct\\n'\nprintf 'Target Determinator invocation Error\\n'\nexit 1\n"
	manifest, err := Select(t.Context(), fx.request())
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	requireSelection(t, manifest, "full", "comparison_failed",
		[]string{"//cases:direct", "//cases:transitive", "//cases:unrelated"})
	if manifest.Baseline.Outcome != "usable_base" {
		t.Fatal("a failed comparison must keep the usable base recorded")
	}
}

func TestSelectTargetDeterminatorTimeoutUsesFullScope(t *testing.T) {
	fx := newSelectorFixture(t)
	fx.tdBody = "sleep 10\n"
	request := fx.request()
	request.Limits.TargetDeterminator = 300 * time.Millisecond
	started := time.Now()
	manifest, err := Select(t.Context(), request)
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	requireSelection(t, manifest, "full", "comparison_timeout",
		[]string{"//cases:direct", "//cases:transitive", "//cases:unrelated"})
	if elapsed := time.Since(started); elapsed > 8*time.Second {
		t.Fatalf("timeout took %s", elapsed)
	}
	if !fx.shutdownRan() {
		t.Fatal("Bazel shutdown did not run after a timeout")
	}
}

func TestSelectInvalidTargetDeterminatorOutputUsesFullScope(t *testing.T) {
	fx := newSelectorFixture(t)
	fx.tdBody = "printf '//cases:direct\\n//outside:thing\\n'\n"
	manifest, err := Select(t.Context(), fx.request())
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	requireSelection(t, manifest, "full", "comparison_output_invalid",
		[]string{"//cases:direct", "//cases:transitive", "//cases:unrelated"})
}

func TestSelectBaseUnavailableUsesFullScopeAndKeepsBase(t *testing.T) {
	fx := newSelectorFixture(t)
	// The base is recovered from the history source during resolution. The source is
	// then removed, so the scratch checkout cannot fetch the base it needs.
	clone := filepath.Join(t.TempDir(), "local")
	if output, err := exec.Command("git", "clone", "--quiet", "--no-local", "--depth=1", "file://"+fx.repo, clone).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v\n%s", err, output)
	}
	request := fx.request()
	request.RepositoryDir = clone
	request.HistorySource = &HistorySource{Location: fx.repo}
	request.Resolved = func(ResolutionResult) {
		if err := os.RemoveAll(fx.repo); err != nil {
			t.Errorf("remove history source: %v", err)
		}
	}
	manifest, err := Select(t.Context(), request)
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	requireSelection(t, manifest, "full", "base_unavailable",
		[]string{"//cases:direct", "//cases:transitive", "//cases:unrelated"})
	if manifest.BaseSHA == nil || *manifest.BaseSHA != fx.base {
		t.Fatal("base revision was not recorded")
	}
	if fx.targetDeterminatorRan() {
		t.Fatal("Target Determinator ran without its base")
	}
}

func TestSelectFailsWhenHeadIsUnreadable(t *testing.T) {
	fx := newSelectorFixture(t)
	fx.head = strings.Repeat("e", 40)
	manifest, err := Select(t.Context(), fx.request())
	if err == nil {
		t.Fatalf("Select() returned manifest %#v for an unreadable head", manifest)
	}
	if fx.targetDeterminatorRan() {
		t.Fatal("Target Determinator ran for an unreadable head")
	}
}

func TestSelectFailsWhenFullScopeCannotBeResolved(t *testing.T) {
	fx := newSelectorFixture(t)
	fx.cqueryBody = "exit 1"
	if _, err := Select(t.Context(), fx.request()); err == nil {
		t.Fatal("Select() succeeded without a resolvable scope")
	}
	if !fx.shutdownRan() {
		t.Fatal("Bazel was started but never shut down after a scope failure")
	}
}

func TestSelectFailsWhenScopeIsEmpty(t *testing.T) {
	fx := newSelectorFixture(t)
	fx.cqueryBody = "printf '\\n\\n'"
	if _, err := Select(t.Context(), fx.request()); err == nil {
		t.Fatal("Select() succeeded with an empty compatible scope")
	}
}

func TestSelectFailsOnInvalidHeadConfiguration(t *testing.T) {
	fx := newSelectorFixture(t)
	fx.head = commitFiles(t, fx.repo, "invalid configuration", map[string]string{
		"keystone.yaml": strings.Replace(selectorConfig, "keystone/v1alpha1", "keystone/v9", 1),
	})
	if _, err := Select(t.Context(), fx.request()); err == nil {
		t.Fatal("Select() accepted an invalid head configuration")
	}
	if fx.targetDeterminatorRan() {
		t.Fatal("Target Determinator ran with an invalid configuration")
	}
}

func TestSelectRefusesWrongToolDigestBeforeRunningTargetDeterminator(t *testing.T) {
	fx := newSelectorFixture(t)
	request := fx.request()
	request.Toolchain.TargetDeterminator.SHA256 = strings.Repeat("0", 64)
	if _, err := Select(t.Context(), request); err == nil {
		t.Fatal("Select() accepted a wrong Target Determinator digest")
	}
	if _, err := os.Stat(fx.argsFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Target Determinator executed with a wrong digest: %v", err)
	}
}

func TestSelectReportsResolutionBeforeAnyToolRuns(t *testing.T) {
	fx := newSelectorFixture(t)
	request := fx.request()
	request.Resolved = func(ResolutionResult) {
		if err := os.WriteFile(fx.logFile, []byte("resolved\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Select(t.Context(), request); err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	events := fx.events()
	if len(events) == 0 || events[0] != "resolved" {
		t.Fatalf("event order = %#v; resolution must come first", events)
	}
}

func TestSelectLeavesCallerRepositoryAndScratchUntouched(t *testing.T) {
	fx := newSelectorFixture(t)
	if err := os.WriteFile(filepath.Join(fx.repo, "history.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := treeFingerprint(t, fx.repo)
	request := fx.request()
	if _, err := Select(t.Context(), request); err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	if after := treeFingerprint(t, fx.repo); after != before {
		t.Fatal("caller repository changed during discovery")
	}
	entries, err := os.ReadDir(request.ScratchParent)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("scratch storage was not removed: %v", entries)
	}
}

func TestSelectCancellationStopsWithoutManifest(t *testing.T) {
	t.Run("before resolution", func(t *testing.T) {
		fx := newSelectorFixture(t)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := Select(ctx, fx.request()); !errors.Is(err, context.Canceled) {
			t.Fatalf("Select() error = %v, want cancellation", err)
		}
	})
	t.Run("during target determinator", func(t *testing.T) {
		fx := newSelectorFixture(t)
		started := filepath.Join(fx.dir, "td-started")
		fx.tdBody = "touch " + started + "\nsleep 10\n"
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go waitForFileThenCancel(started, cancel)
		if _, err := Select(ctx, fx.request()); !errors.Is(err, context.Canceled) {
			t.Fatalf("Select() error = %v, want cancellation", err)
		}
		if !fx.shutdownRan() {
			t.Fatal("Bazel was started but never shut down after cancellation")
		}
	})
	t.Run("during scope query", func(t *testing.T) {
		fx := newSelectorFixture(t)
		started := filepath.Join(fx.dir, "scope-started")
		fx.cqueryBody = "touch " + started + "\nsleep 10\n"
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go waitForFileThenCancel(started, cancel)
		if _, err := Select(ctx, fx.request()); !errors.Is(err, context.Canceled) {
			t.Fatalf("Select() error = %v, want cancellation", err)
		}
		if !fx.shutdownRan() {
			t.Fatal("Bazel was started but never shut down after cancellation")
		}
	})
	t.Run("during shutdown after a complete run", func(t *testing.T) {
		fx := newSelectorFixture(t)
		started := filepath.Join(fx.dir, "shutdown-started")
		fx.shutdownBody = "touch " + started + "\nsleep 0.5\n"
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go waitForFileThenCancel(started, cancel)
		manifest, err := Select(ctx, fx.request())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Select() error = %v, want cancellation; a run canceled during shutdown must not succeed", err)
		}
		if !reflect.DeepEqual(manifest, Manifest{}) {
			t.Fatalf("Select() returned a manifest after cancellation: %#v", manifest)
		}
	})
}

func waitForFileThenCancel(path string, cancel context.CancelFunc) {
	for index := 0; index < 2000; index++ {
		if _, err := os.Stat(path); err == nil {
			cancel()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
}

func TestSelectReportsFallbackDiagnosticOutsideTheManifest(t *testing.T) {
	fx := newSelectorFixture(t)
	fx.tdBody = "echo 'unknown target determinator flag' >&2\nexit 1\n"
	var reasons []SelectionReason
	var diagnostics []string
	request := fx.request()
	request.FullScopeDiagnostic = func(reason SelectionReason, diagnostic string) {
		reasons = append(reasons, reason)
		diagnostics = append(diagnostics, diagnostic)
	}
	manifest, err := Select(t.Context(), request)
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	if manifest.Selection.Mode != "full" || manifest.Selection.Reason != string(ReasonComparisonFailed) {
		t.Fatalf("selection = %#v, want full scope for comparison_failed", manifest.Selection)
	}
	if len(reasons) != 1 || reasons[0] != ReasonComparisonFailed {
		t.Fatalf("Fallback reasons = %#v, want one comparison_failed report", reasons)
	}
	if !strings.Contains(diagnostics[0], "unknown target determinator flag") {
		t.Fatalf("Fallback diagnostic = %q, want the Target Determinator stderr", diagnostics[0])
	}
	data, err := manifest.MarshalCanonical()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "unknown target determinator flag") {
		t.Fatal("the fallback diagnostic leaked into the manifest")
	}
}

// stallingRunner runs Git normally. Once armed, a command that match selects
// blocks until its context ends, so a test can show that a step has a deadline.
// The safety timer keeps an unbounded step from hanging the test run.
type stallingRunner struct {
	inner   GitRunner
	match   func(args []string) bool
	armed   atomic.Bool
	bounded atomic.Bool
}

func (s *stallingRunner) Run(ctx context.Context, gitDir string, args []string) CommandResult {
	if s.armed.Load() && s.match(args) {
		select {
		case <-ctx.Done():
			s.bounded.Store(true)
			return CommandResult{ExitCode: -1, Err: ctx.Err()}
		case <-time.After(5 * time.Second):
			return CommandResult{ExitCode: -1, Err: errors.New("stall was not bounded")}
		}
	}
	return s.inner.Run(ctx, gitDir, args)
}

func TestSelectStalledBaseStepFallsBackAtTheCheckoutDeadline(t *testing.T) {
	fx := newSelectorFixture(t)
	stall := &stallingRunner{
		inner: ExecGitRunner{},
		match: func(args []string) bool { return len(args) > 0 && args[0] == "ls-tree" },
	}
	request := fx.request()
	request.Limits.Checkout = time.Second
	request.gitRunner = stall
	request.Resolved = func(ResolutionResult) { stall.armed.Store(true) }
	var diagnostics []string
	request.FullScopeDiagnostic = func(_ SelectionReason, diagnostic string) {
		diagnostics = append(diagnostics, diagnostic)
	}
	manifest, err := Select(t.Context(), request)
	if err != nil {
		t.Fatalf("Select() error = %v; a stalled base step is a fallback, not a failed run", err)
	}
	if manifest.Selection.Mode != "full" || manifest.Selection.Reason != string(ReasonBaseUnavailable) {
		t.Fatalf("selection = %#v, want full scope for base_unavailable", manifest.Selection)
	}
	if !stall.bounded.Load() {
		t.Fatal("the base step ran without a deadline")
	}
	if len(diagnostics) != 1 || !strings.Contains(diagnostics[0], "deadline exceeded") {
		t.Fatalf("diagnostics = %#v, want the deadline reported", diagnostics)
	}
}

func TestSelectStalledHeadCheckUsesTheComparisonDeadline(t *testing.T) {
	fx := newSelectorFixture(t)
	stall := &stallingRunner{
		inner: ExecGitRunner{},
		match: func(args []string) bool {
			return strings.Contains(strings.Join(args, " "), "--symbolic-full-name")
		},
	}
	request := fx.request()
	request.Limits.TargetDeterminator = time.Second
	request.gitRunner = stall
	request.Resolved = func(ResolutionResult) { stall.armed.Store(true) }
	manifest, err := Select(t.Context(), request)
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	if manifest.Selection.Mode != "full" || manifest.Selection.Reason != string(ReasonComparisonTimeout) {
		t.Fatalf("selection = %#v, want full scope for comparison_timeout", manifest.Selection)
	}
	if !stall.bounded.Load() {
		t.Fatal("the post-run head check ran without the comparison deadline")
	}
}

func TestSelectTargetDeterminatorDiagnosticIsTheLastErrorLine(t *testing.T) {
	fx := newSelectorFixture(t)
	fx.tdBody = "i=0\nwhile [ $i -lt 300 ]; do echo 'progress noise line' >&2; i=$((i+1)); done\necho 'ERROR: the real problem' >&2\nexit 1\n"
	var diagnostics []string
	request := fx.request()
	request.FullScopeDiagnostic = func(_ SelectionReason, diagnostic string) {
		diagnostics = append(diagnostics, diagnostic)
	}
	if _, err := Select(t.Context(), request); err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	if len(diagnostics) != 1 || !strings.Contains(diagnostics[0], "ERROR: the real problem") {
		t.Fatalf("diagnostics = %#v, want the last ERROR line from Target Determinator", diagnostics)
	}
}

func TestSelectWarnsWhenBazelShutdownFailsButKeepsTheManifest(t *testing.T) {
	fx := newSelectorFixture(t)
	fx.shutdownBody = "echo 'server refused to stop' >&2\nexit 3\n"
	var warnings []string
	request := fx.request()
	request.Warning = func(message string) { warnings = append(warnings, message) }
	manifest, err := Select(t.Context(), request)
	if err != nil {
		t.Fatalf("Select() error = %v; a cleanup failure must not fail a complete run", err)
	}
	if manifest.Selection.Mode != "affected" {
		t.Fatalf("selection = %#v, want the affected manifest", manifest.Selection)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "bazel shutdown failed") || !strings.Contains(warnings[0], "server refused to stop") {
		t.Fatalf("warnings = %#v, want the sanitized shutdown failure", warnings)
	}
}

func TestSelectLimitsDefaultToTheProposedBounds(t *testing.T) {
	limits := DefaultSelectLimits()
	want := fmt.Sprintf("%v %v %v %v", 5*time.Minute, 10*time.Minute, 30*time.Minute, 30*time.Second)
	got := fmt.Sprintf("%v %v %v %v", limits.Checkout, limits.ScopeQuery, limits.TargetDeterminator, limits.Shutdown)
	if got != want {
		t.Fatalf("limits = %s, want %s", got, want)
	}
}
