package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const cliConfig = `apiVersion: keystone/v1alpha1
workspaceRoot: .
bazel:
  version: 9.3.3
  platform: host
  analysisFlags:
    - --define=fixture_flavor=default
discovery:
  scope: //cases:all
`

func makeCLIRepo(t *testing.T, config string) string {
	t.Helper()
	return makeCLIRepoAt(t, t.TempDir(), config)
}

func makeCLIRepoAt(t *testing.T, root, config string) string {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "keystone.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "MODULE.bazel"), []byte("module(name = 'fixture')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestRunValidateOnlyWritesOneJSONObject(t *testing.T) {
	root := makeCLIRepo(t, cliConfig)
	var stdout, stderr strings.Builder
	code := run([]string{"discover", "--repo", root, "--validate-only"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run() code = %d, stderr = %q", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q", stderr.String())
	}
	var response struct {
		Validated bool `json:"validated"`
		Config    struct {
			WorkspaceRoot string `json:"workspaceRoot"`
			Bazel         struct {
				AnalysisFlags []string `json:"analysisFlags"`
			} `json:"bazel"`
			Discovery struct {
				Scope string `json:"scope"`
			} `json:"discovery"`
		} `json:"config"`
	}
	if err := json.Unmarshal([]byte(stdout.String()), &response); err != nil {
		t.Fatalf("stdout is not JSON: %v; output=%q", err, stdout.String())
	}
	if !response.Validated || response.Config.WorkspaceRoot != "." || response.Config.Discovery.Scope != "//cases:all" {
		t.Fatalf("response = %#v", response)
	}
	if len(response.Config.Bazel.AnalysisFlags) != 1 || response.Config.Bazel.AnalysisFlags[0] != "--define=fixture_flavor=default" {
		t.Fatalf("flags = %#v", response.Config.Bazel.AnalysisFlags)
	}
}

func TestRunValidDiscoveryWithoutValidationReportsUnavailable(t *testing.T) {
	root := makeCLIRepo(t, cliConfig)
	var stdout, stderr strings.Builder
	code := run([]string{"discover", "--repo", root}, &stdout, &stderr)
	if code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "execution unavailable") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestRunUsageAndHelp(t *testing.T) {
	tests := []struct {
		name string
		args []string
		code int
		want string
	}{
		{name: "unknown command", args: []string{"build"}, code: 2, want: "usage"},
		{name: "unknown option", args: []string{"discover", "--nope"}, code: 2, want: "nope"},
		{name: "unexpected argument", args: []string{"discover", "extra"}, code: 2, want: "unexpected"},
		{name: "help", args: []string{"discover", "--help"}, code: 0, want: "--validate-only"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			code := run(test.args, &stdout, &stderr)
			if code != test.code {
				t.Fatalf("code = %d, want %d; stdout=%q stderr=%q", code, test.code, stdout.String(), stderr.String())
			}
			output := stdout.String() + stderr.String()
			if !strings.Contains(strings.ToLower(output), strings.ToLower(test.want)) {
				t.Fatalf("output = %q, want %q", output, test.want)
			}
			if test.code == 2 && stdout.Len() != 0 {
				t.Fatalf("usage error wrote stdout = %q", stdout.String())
			}
		})
	}
}

func TestRunInvalidConfigLeavesStdoutEmpty(t *testing.T) {
	root := makeCLIRepo(t, strings.Replace(cliConfig, "//cases:all", `"@other//cases:all"`, 1))
	var stdout, stderr strings.Builder
	code := run([]string{"discover", "--repo", root, "--validate-only"}, &stdout, &stderr)
	if code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "discovery.scope") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestRunHelpParsingPreservesOptionValuesAndTerminator(t *testing.T) {
	parent := t.TempDir()
	makeCLIRepoAt(t, filepath.Join(parent, "--help"), cliConfig)
	workingDirectory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(parent); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(workingDirectory)

	var stdout, stderr strings.Builder
	code := run([]string{"discover", "--repo", "--help", "--validate-only"}, &stdout, &stderr)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("option-value code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	var response struct {
		Validated bool `json:"validated"`
	}
	if err := json.Unmarshal([]byte(stdout.String()), &response); err != nil || !response.Validated {
		t.Fatalf("option-value response=%q error=%v", stdout.String(), err)
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{"discover", "--", "--help"}, &stdout, &stderr)
	if code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "unexpected") {
		t.Fatalf("terminator code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}
