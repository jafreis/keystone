package discovery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// comparisonFixture builds a checkout at head whose source also has base. The
// fake Target Determinator writes its argument vector to argsFile and then runs
// body, so each test controls stdout, exit status, time and HEAD.
type comparisonFixture struct {
	co       checkout
	base     string
	head     string
	argsFile string
	spec     comparisonSpec
}

func newComparisonFixture(t *testing.T, body string, scope ...string) comparisonFixture {
	t.Helper()
	repo := newRevisionRepo(t)
	base := commitRevision(t, repo, "base")
	head := commitRevision(t, repo, "head")
	co, err := (Resolver{}).prepareCheckout(t.Context(), checkoutTestRequest(t, filepath.Join(repo, ".git"), head, nil))
	if err != nil {
		t.Fatal(err)
	}
	argsFile := filepath.Join(t.TempDir(), "args")
	script := "for argument in \"$@\"; do printf '%s\\n' \"$argument\"; done > " + argsFile + "\n" + body
	binary := writeFakeTool(t, "target-determinator.linux.amd64", script)
	environment := bazelEnvironment{
		Binary:     "/usr/local/bin/bazel",
		Workspace:  co.layout.Checkout,
		OutputRoot: co.layout.BazelRoot,
		Env:        toolEnvironment(co.layout.Home, co.layout.Temp),
		Platform:   "host",
	}
	labels := scopeSet(scope...)
	return comparisonFixture{
		co:       co,
		base:     base,
		head:     head,
		argsFile: argsFile,
		spec: comparisonSpec{
			TargetDeterminator: binary,
			Environment:        environment,
			WorkingDirectory:   co.layout.Checkout,
			Scope:              "//cases:all",
			BaseSHA:            base,
			Timeout:            10 * time.Second,
			ScopeLabels:        labels,
		},
	}
}

func TestTargetDeterminatorArgumentsAreExact(t *testing.T) {
	environment := bazelEnvironment{
		Binary:        "/pinned/bazel",
		OutputRoot:    "/scratch/bazel",
		Platform:      "//platforms:linux_amd64",
		AnalysisFlags: []string{"--define=fixture_flavor=changed"},
	}
	spec := comparisonSpec{
		Environment:      environment,
		WorkingDirectory: "/scratch/checkout/app",
		Scope:            "//cases:all",
		BaseSHA:          strings.Repeat("c", 40),
	}
	want := []string{
		"-working-directory", "/scratch/checkout/app",
		"-bazel", "/pinned/bazel",
		"-targets", "//cases:all",
		"-nocache_results",
		"-before-query-error-behavior", "fatal",
		"-bazel-startup-opts", "--ignore_all_rc_files",
		"-bazel-startup-opts", "--output_user_root=/scratch/bazel",
		"-bazel-opts", "--platforms=//platforms:linux_amd64",
		"-bazel-opts", "--define=fixture_flavor=changed",
		strings.Repeat("c", 40),
	}
	if got := targetDeterminatorArguments(spec); !reflect.DeepEqual(got, want) {
		t.Fatalf("arguments = %#v\nwant      %#v", got, want)
	}
}

func TestTargetDeterminatorArgumentsOmitPlatformForHost(t *testing.T) {
	spec := comparisonSpec{
		Environment: bazelEnvironment{Binary: "/bazel", OutputRoot: "/root", Platform: "host"},
		Scope:       "//...",
		BaseSHA:     strings.Repeat("d", 40),
	}
	for _, argument := range targetDeterminatorArguments(spec) {
		if strings.HasPrefix(argument, "--platforms") {
			t.Fatalf("host platform added %q", argument)
		}
	}
}

func TestComparisonReturnsAffectedLabelsAndRestoresHead(t *testing.T) {
	fixture := newComparisonFixture(t, "printf '//lib:lib\\n//app\\n//lib:lib\\n'\n", "//app:app", "//lib:lib")
	result, err := (Resolver{}).runComparison(t.Context(), fixture.co, fixture.spec)
	if err != nil {
		t.Fatalf("runComparison() error = %v", err)
	}
	if result.Reason != "" || !reflect.DeepEqual(result.Labels, []string{"//app:app", "//lib:lib"}) {
		t.Fatalf("result = %#v", result)
	}
	args, err := os.ReadFile(fixture.argsFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(args), "-nocache_results") || !strings.HasSuffix(string(args), fixture.base+"\n") {
		t.Fatalf("argument log = %q", args)
	}
}

func TestComparisonFailsWithPlausibleLabelsBeforeNonzeroExit(t *testing.T) {
	body := "printf '//app:app\\n'\nprintf 'Target Determinator invocation Error\\n'\nexit 1\n"
	fixture := newComparisonFixture(t, body, "//app:app")
	result, err := (Resolver{}).runComparison(t.Context(), fixture.co, fixture.spec)
	if err != nil {
		t.Fatal(err)
	}
	if result.Reason != ReasonComparisonFailed || result.Labels != nil {
		t.Fatalf("result = %#v; partial labels must not be used", result)
	}
}

func TestComparisonTimeoutSelectsTimeoutReason(t *testing.T) {
	fixture := newComparisonFixture(t, "sleep 10\n", "//app:app")
	fixture.spec.Timeout = 200 * time.Millisecond
	started := time.Now()
	result, err := (Resolver{}).runComparison(t.Context(), fixture.co, fixture.spec)
	if err != nil {
		t.Fatal(err)
	}
	if result.Reason != ReasonComparisonTimeout {
		t.Fatalf("reason = %q", result.Reason)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("timeout took %s", elapsed)
	}
}

func TestComparisonTruncatedOutputIsInvalid(t *testing.T) {
	fixture := newComparisonFixture(t, "printf '//app:app\\n//lib:lib\\n//cases:direct\\n'\n", "//app:app", "//lib:lib", "//cases:direct")
	fixture.spec.OutputLimit = 16
	result, err := (Resolver{}).runComparison(t.Context(), fixture.co, fixture.spec)
	if err != nil {
		t.Fatal(err)
	}
	if result.Reason != ReasonComparisonOutputInvalid || result.Labels != nil {
		t.Fatalf("result = %#v", result)
	}
}

func TestComparisonOutOfScopeOutputIsInvalid(t *testing.T) {
	fixture := newComparisonFixture(t, "printf '//app:app\\n//outside:thing\\n'\n", "//app:app")
	result, err := (Resolver{}).runComparison(t.Context(), fixture.co, fixture.spec)
	if err != nil {
		t.Fatal(err)
	}
	if result.Reason != ReasonComparisonOutputInvalid {
		t.Fatalf("result = %#v", result)
	}
}

func TestComparisonHeadNotRestoredIsFailed(t *testing.T) {
	// The fake moves HEAD to the base revision, which is the last argument, as
	// Target Determinator does before it restores the head. Discovery must not
	// trust the labels from that run.
	body := "for last; do :; done\n" +
		"git -c advice.detachedHead=false checkout --quiet --detach \"$last\"\n" +
		"printf '//app:app\\n'\n"
	fixture := newComparisonFixture(t, body, "//app:app")
	result, err := (Resolver{}).runComparison(t.Context(), fixture.co, fixture.spec)
	if err != nil {
		t.Fatal(err)
	}
	if result.Reason != ReasonComparisonFailed {
		t.Fatalf("result = %#v; a moved HEAD must fail the comparison", result)
	}
}

func TestComparisonCallerCancellationIsNotAComparisonResult(t *testing.T) {
	fixture := newComparisonFixture(t, "sleep 10\n", "//app:app")
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	_, err := (Resolver{}).runComparison(ctx, fixture.co, fixture.spec)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("runComparison() error = %v, want the caller's deadline", err)
	}
}

func TestComparisonPipeWaitExpiryIsFailed(t *testing.T) {
	fixture := newComparisonFixture(t, "(sleep 30) &\nprintf '//app:app\\n'\n", "//app:app")
	result, err := (Resolver{}).runComparison(t.Context(), fixture.co, fixture.spec)
	if err != nil {
		t.Fatal(err)
	}
	if result.Reason != ReasonComparisonFailed {
		t.Fatalf("result = %#v; an inherited output pipe must fail the comparison", result)
	}
}
