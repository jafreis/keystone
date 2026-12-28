package discovery

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeBazel answers the scope queries from files. The alias query is recognized
// by the repr expression, matching the query Target Determinator issues.
func fakeBazel(t *testing.T, nonAlias, alias string, cqueryExit int) (string, string) {
	t.Helper()
	dir := t.TempDir()
	nonAliasFile := filepath.Join(dir, "non-alias.out")
	aliasFile := filepath.Join(dir, "alias.out")
	logFile := filepath.Join(dir, "bazel.log")
	if err := os.WriteFile(nonAliasFile, []byte(nonAlias), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(aliasFile, []byte(alias), 0o600); err != nil {
		t.Fatal(err)
	}
	body := `case "$*" in
  *shutdown*) echo "$*" >> ` + logFile + `; exit 0 ;;
esac
case "$*" in
  *"repr(target)"*) cat ` + aliasFile + `; echo "$*" >> ` + logFile + `; exit 0 ;;
  *cquery*) cat ` + nonAliasFile + `; echo "$*" >> ` + logFile + `; exit ` + strconv.Itoa(cqueryExit) + ` ;;
esac
exit 2
`
	path := writeFakeTool(t, "bazel", body)
	return path, logFile
}

func scopeTestEnvironment(t *testing.T, binary string) bazelEnvironment {
	t.Helper()
	layout := checkoutTestLayout(t)
	return bazelEnvironment{
		Binary:        binary,
		Workspace:     layout.Checkout,
		OutputRoot:    layout.BazelRoot,
		Env:           toolEnvironment(layout.Home, layout.Temp),
		Platform:      "host",
		AnalysisFlags: []string{"--define=fixture_flavor=default"},
	}
}

func TestCompatibleScopeKeepsAliasesAndExcludesIncompatibleTargets(t *testing.T) {
	binary, _ := fakeBazel(t, "//app:app\n\n//cases:direct\n", "//cases:alias\n", 0)
	labels, set, err := compatibleScope(t.Context(), scopeTestEnvironment(t, binary), "//cases:all", 10*time.Second)
	if err != nil {
		t.Fatalf("compatibleScope() error = %v", err)
	}
	want := []string{"//app:app", "//cases:alias", "//cases:direct"}
	if !reflect.DeepEqual(labels, want) {
		t.Fatalf("labels = %#v, want %#v", labels, want)
	}
	if _, ok := set["//cases:alias"]; !ok || len(set) != len(want) {
		t.Fatalf("set = %#v", set)
	}
}

func TestCompatibleScopeFailsOnQueryErrorOrEmptyScope(t *testing.T) {
	tests := []struct {
		name     string
		nonAlias string
		alias    string
		exit     int
	}{
		{name: "cquery exits nonzero", nonAlias: "//app:app\n", exit: 1},
		{name: "every target is incompatible", nonAlias: "\n\n", alias: "\n"},
		{name: "no targets at all", nonAlias: "", alias: ""},
		{name: "malformed label", nonAlias: "//app:app extra\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			binary, _ := fakeBazel(t, test.nonAlias, test.alias, test.exit)
			if _, _, err := compatibleScope(t.Context(), scopeTestEnvironment(t, binary), "//cases:all", 10*time.Second); err == nil {
				t.Fatal("compatibleScope() succeeded; want a scope failure")
			}
		})
	}
}

func TestCompatibleScopePassesTheExactQueryShape(t *testing.T) {
	binary, logFile := fakeBazel(t, "//app:app\n", "", 0)
	env := scopeTestEnvironment(t, binary)
	env.Platform = "//platforms:linux_amd64"
	if _, _, err := compatibleScope(t.Context(), env, "//cases:all", 10*time.Second); err != nil {
		t.Fatal(err)
	}
	log, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	text := string(log)
	for _, want := range []string{
		"--ignore_all_rc_files",
		"--output_user_root=" + env.OutputRoot,
		"--platforms=//platforms:linux_amd64",
		"--define=fixture_flavor=default",
		`//cases:all - kind(alias, //cases:all)`,
		`kind(alias, //cases:all)`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("bazel invocations do not contain %q:\n%s", want, text)
		}
	}
}

func TestScopeQueryFailureReportsTheLastErrorLine(t *testing.T) {
	body := "case \"$*\" in\n  *cquery*) i=0; while [ $i -lt 300 ]; do echo 'progress noise line' >&2; i=$((i+1)); done; echo 'ERROR: scope problem' >&2; exit 1 ;;\nesac\nexit 2\n"
	env := scopeTestEnvironment(t, writeFakeTool(t, "bazel", body))
	_, _, err := compatibleScope(t.Context(), env, "//cases:all", time.Minute)
	if err == nil || !strings.Contains(err.Error(), "ERROR: scope problem") {
		t.Fatalf("compatibleScope() error = %v, want the last ERROR line", err)
	}
}

func TestShutdownBazelIsBoundedByItsTimeout(t *testing.T) {
	binary := writeFakeTool(t, "bazel", "case \"$*\" in\n  *shutdown*) sleep 10 ;;\nesac\nexit 2\n")
	env := scopeTestEnvironment(t, binary)
	started := time.Now()
	if err := shutdownBazel(t.Context(), env, 200*time.Millisecond); err == nil {
		t.Fatal("shutdownBazel() succeeded although the server did not stop in time")
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("shutdownBazel() took %v; the caller's timeout must bound it", elapsed)
	}
}

func TestShutdownBazelUsesTheSameOutputRoot(t *testing.T) {
	binary, logFile := fakeBazel(t, "", "", 0)
	env := scopeTestEnvironment(t, binary)
	if err := shutdownBazel(t.Context(), env, time.Minute); err != nil {
		t.Fatalf("shutdownBazel() error = %v", err)
	}
	log, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), "--output_user_root="+env.OutputRoot) || !strings.Contains(string(log), "shutdown") {
		t.Fatalf("shutdown invocation = %q", log)
	}
}

func TestParseScopeOutputRejectsTruncation(t *testing.T) {
	if _, err := parseScopeOutput([]byte("//app:app\n"), true); err == nil {
		t.Fatal("truncated scope output was accepted")
	}
}
