package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

const validConfig = `apiVersion: keystone/v1alpha1
workspaceRoot: .
bazel:
  version: 9.3.3
  platform: host
  analysisFlags:
    - --define=fixture_flavor=changed
discovery:
  scope: //cases:all
`

func makeRepo(t *testing.T, configText string, workspace string) string {
	t.Helper()
	root := t.TempDir()
	workspacePath := filepath.Join(root, filepath.FromSlash(workspace))
	if err := os.MkdirAll(workspacePath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "keystone.yaml"), []byte(configText), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspacePath, "MODULE.bazel"), []byte("module(name = 'fixture')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestLoadDiscoveryConfigValidRootAndNestedWorkspace(t *testing.T) {
	tests := []struct {
		name          string
		workspaceRoot string
		platform      string
		flags         string
		expectedFlags []string
		scope         string
	}{
		{name: "root host changed", workspaceRoot: ".", platform: "host", flags: "  analysisFlags:\n    - --define=fixture_flavor=changed\n", expectedFlags: []string{"--define=fixture_flavor=changed"}, scope: "//cases:all"},
		{name: "nested explicit default", workspaceRoot: "nested/workspace", platform: "//config:linux_amd64", flags: "  analysisFlags:\n    - --define=fixture_flavor=default\n", expectedFlags: []string{"--define=fixture_flavor=default"}, scope: "//cases:direct"},
		{name: "omitted flags recursive", workspaceRoot: ".", platform: "host", flags: "", expectedFlags: []string{}, scope: "//pkg/..."},
		{name: "empty flags recursive root", workspaceRoot: ".", platform: "host", flags: "  analysisFlags: []\n", expectedFlags: []string{}, scope: "//..."},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			configText := strings.ReplaceAll(validConfig, "workspaceRoot: .", "workspaceRoot: "+test.workspaceRoot)
			configText = strings.ReplaceAll(configText, "  platform: host", "  platform: "+test.platform)
			configText = strings.ReplaceAll(configText, "  analysisFlags:\n    - --define=fixture_flavor=changed\n", test.flags)
			configText = strings.ReplaceAll(configText, "  scope: //cases:all", "  scope: "+test.scope)
			root := makeRepo(t, configText, test.workspaceRoot)

			got, err := LoadDiscoveryConfig(root)
			if err != nil {
				t.Fatalf("LoadDiscoveryConfig() error = %v", err)
			}
			if got.APIVersion != "keystone/v1alpha1" || got.WorkspaceRoot != filepath.ToSlash(filepath.Clean(test.workspaceRoot)) {
				t.Fatalf("normalized identity = %#v", got)
			}
			if got.Bazel.Version != "9.3.3" || got.Bazel.Platform != test.platform || got.Discovery.Scope != test.scope {
				t.Fatalf("effective config = %#v", got)
			}
			if !reflect.DeepEqual(got.Bazel.AnalysisFlags, test.expectedFlags) {
				t.Fatalf("analysis flags = %#v, want %#v", got.Bazel.AnalysisFlags, test.expectedFlags)
			}
		})
	}
}

func TestLoadDiscoveryConfigRejectsInvalidDocuments(t *testing.T) {
	tests := []struct {
		name   string
		config string
		want   string
	}{
		{name: "unsupported version", config: strings.Replace(validConfig, "keystone/v1alpha1", "keystone/v9", 1), want: "apiVersion"},
		{name: "unknown field", config: validConfig + "unexpected: true\n", want: "unexpected"},
		{name: "duplicate key", config: strings.Replace(validConfig, "workspaceRoot: .\n", "workspaceRoot: .\nworkspaceRoot: .\n", 1), want: "workspaceRoot"},
		{name: "alias", config: "apiVersion: keystone/v1alpha1\nworkspaceRoot: .\nflags: &flags\n  - --define=fixture_flavor=changed\nbazel:\n  version: 9.3.3\n  platform: host\n  analysisFlags: *flags\ndiscovery:\n  scope: //cases:all\n", want: "alias"},
		{name: "merge", config: "apiVersion: keystone/v1alpha1\nworkspaceRoot: .\nbazel: &bazel\n  version: 9.3.3\n  platform: host\n  analysisFlags: []\ndiscovery:\n  <<: *bazel\n  scope: //cases:all\n", want: "merge"},
		{name: "multiple documents", config: validConfig + "---\n" + validConfig, want: "document"},
		{name: "wrong flags type", config: strings.Replace(validConfig, "  analysisFlags:\n    - --define=fixture_flavor=changed", "  analysisFlags: --define=fixture_flavor=changed", 1), want: "analysisFlags"},
		{name: "wrong scope type", config: strings.Replace(validConfig, "  scope: //cases:all", "  scope:\n    - //cases:all", 1), want: "scope"},
		{name: "invalid bazel version", config: strings.Replace(validConfig, "9.3.3", "9.3", 1), want: "bazel.version"},
		{name: "empty platform", config: strings.Replace(validConfig, "platform: host", "platform: ''", 1), want: "bazel.platform"},
		{name: "two flags", config: strings.Replace(validConfig, "    - --define=fixture_flavor=changed", "    - --define=fixture_flavor=changed\n    - --define=fixture_flavor=default", 1), want: "analysisFlags"},
		{name: "unsupported flag", config: strings.Replace(validConfig, "--define=fixture_flavor=changed", "--output_base=/tmp", 1), want: "analysisFlags"},
		{name: "external scope", config: strings.Replace(validConfig, "//cases:all", `"@other//cases:all"`, 1), want: "discovery.scope"},
		{name: "scope exclusion", config: strings.Replace(validConfig, "//cases:all", "//cases:all,-//cases:skip", 1), want: "discovery.scope"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := makeRepo(t, test.config, ".")
			got, err := LoadDiscoveryConfig(root)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("LoadDiscoveryConfig() error = %v, want diagnostic containing %q", err, test.want)
			}
			if !reflect.DeepEqual(got, DiscoveryConfig{}) {
				t.Fatalf("failed validation returned usable config: %#v", got)
			}
		})
	}
}

func TestLoadDiscoveryConfigAcceptsScopeAndPlatformGrammar(t *testing.T) {
	tests := []struct {
		name     string
		scope    string
		platform string
	}{
		{name: "main label", scope: "//:target", platform: "//platform:linux_amd64"},
		{name: "punctuated label", scope: "//cases:platform@linux", platform: "//config:platform@linux"},
		{name: "recursive root", scope: "//...", platform: "host"},
		{name: "recursive package", scope: "//pkg/sub/...", platform: `"@rules_platform//config:linux_amd64"`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config := strings.Replace(validConfig, "//cases:all", test.scope, 1)
			config = strings.Replace(config, "platform: host", "platform: "+test.platform, 1)
			root := makeRepo(t, config, ".")
			got, err := LoadDiscoveryConfig(root)
			if err != nil {
				t.Fatalf("LoadDiscoveryConfig() error = %v", err)
			}
			if got.Discovery.Scope != test.scope || got.Bazel.Platform != strings.Trim(test.platform, `"`) {
				t.Fatalf("effective grammar = %#v", got)
			}
		})
	}
}

func TestLoadDiscoveryConfigRejectsPlatformAndScopeForms(t *testing.T) {
	tests := []struct {
		name  string
		field string
		value string
	}{
		{name: "platform shorthand", field: "platform", value: ":linux"},
		{name: "platform pattern", field: "platform", value: "//platform/..."},
		{name: "platform option", field: "platform", value: "--platform=host"},
		{name: "platform external wildcard", field: "platform", value: `"@repo?//platform:linux"`},
		{name: "scope wildcard", field: "scope", value: "//pkg:*"},
		{name: "scope file-inclusive all-targets", field: "scope", value: "//pkg:all-targets"},
		{name: "scope malformed recursive", field: "scope", value: "//pkg/...:target"},
		{name: "scope dot-only package", field: "scope", value: "//....:target"},
		{name: "scope parent traversal", field: "scope", value: "//pkg/../..."},
		{name: "scope expression", field: "scope", value: "kind(rule, //pkg:target)"},
		{name: "scope external", field: "scope", value: `"@repo//pkg:target"`},
		{name: "scope multiple", field: "scope", value: "//pkg:target //other:target"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config := validConfig
			if test.field == "platform" {
				config = strings.Replace(config, "platform: host", "platform: "+test.value, 1)
			} else {
				config = strings.Replace(config, "scope: //cases:all", "scope: "+test.value, 1)
			}
			root := makeRepo(t, config, ".")
			got, err := LoadDiscoveryConfig(root)
			if err == nil || !strings.Contains(err.Error(), test.field) {
				t.Fatalf("LoadDiscoveryConfig() error = %v, want %s diagnostic", err, test.field)
			}
			if !reflect.DeepEqual(got, DiscoveryConfig{}) {
				t.Fatalf("failed validation returned usable config: %#v", got)
			}
		})
	}
}

func TestLoadDiscoveryConfigRejectsContainmentAndFilesystemFailures(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(t *testing.T, root string)
		want   string
	}{
		{name: "absolute workspace", mutate: func(t *testing.T, root string) { replaceConfig(t, root, "workspaceRoot: /tmp") }, want: "workspaceRoot"},
		{name: "volume workspace", mutate: func(t *testing.T, root string) { replaceConfig(t, root, "workspaceRoot: C:/workspace") }, want: "workspaceRoot"},
		{name: "backslash workspace", mutate: func(t *testing.T, root string) { replaceConfig(t, root, `workspaceRoot: nested\\workspace`) }, want: "workspaceRoot"},
		{name: "parent traversal", mutate: func(t *testing.T, root string) { replaceConfig(t, root, "workspaceRoot: ../outside") }, want: "workspaceRoot"},
		{name: "missing workspace", mutate: func(t *testing.T, root string) { replaceConfig(t, root, "workspaceRoot: missing") }, want: "workspaceRoot"},
		{name: "non-directory workspace", mutate: func(t *testing.T, root string) {
			replaceConfig(t, root, "workspaceRoot: file")
			mustWrite(t, filepath.Join(root, "file"), "not a directory")
		}, want: "workspaceRoot"},
		{name: "missing module marker", mutate: func(t *testing.T, root string) { os.Remove(filepath.Join(root, "MODULE.bazel")) }, want: "MODULE.bazel"},
		{name: "nonregular module marker", mutate: func(t *testing.T, root string) {
			os.Remove(filepath.Join(root, "MODULE.bazel"))
			mustMkdir(t, filepath.Join(root, "MODULE.bazel"))
		}, want: "MODULE.bazel"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := makeRepo(t, validConfig, ".")
			test.mutate(t, root)
			got, err := LoadDiscoveryConfig(root)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("LoadDiscoveryConfig() error = %v, want diagnostic containing %q", err, test.want)
			}
			if !reflect.DeepEqual(got, DiscoveryConfig{}) {
				t.Fatalf("failed validation returned usable config: %#v", got)
			}
		})
	}
}

func TestLoadDiscoveryConfigRejectsEscapingAndInvalidConfigFiles(t *testing.T) {
	root := makeRepo(t, strings.Replace(validConfig, "workspaceRoot: .", "workspaceRoot: link", 1), "link")
	outside := t.TempDir()
	if err := os.RemoveAll(filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	got, err := LoadDiscoveryConfig(root)
	if err == nil || !strings.Contains(err.Error(), "workspaceRoot") || strings.Contains(err.Error(), outside) {
		t.Fatalf("escaping marker error = %v", err)
	}
	if !reflect.DeepEqual(got, DiscoveryConfig{}) {
		t.Fatalf("failed validation returned usable config: %#v", got)
	}

	configPath := filepath.Join(root, "keystone.yaml")
	if err := os.Remove(configPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(configPath, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err = LoadDiscoveryConfig(root)
	if err == nil || !strings.Contains(err.Error(), "keystone.yaml") {
		t.Fatalf("nonregular config error = %v", err)
	}
	if !reflect.DeepEqual(got, DiscoveryConfig{}) {
		t.Fatalf("failed validation returned usable config: %#v", got)
	}
}

func TestLoadDiscoveryConfigRejectsSpecialFilesWithoutBlocking(t *testing.T) {
	tests := []struct {
		name string
		path func(root string) string
	}{
		{name: "config", path: func(root string) string { return filepath.Join(root, "keystone.yaml") }},
		{name: "module marker", path: func(root string) string { return filepath.Join(root, "MODULE.bazel") }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := makeRepo(t, validConfig, ".")
			if err := os.Remove(test.path(root)); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(test.path(root), 0o600); err != nil {
				t.Skipf("FIFO creation unavailable: %v", err)
			}
			defer os.Remove(test.path(root))

			done := make(chan struct{})
			var got DiscoveryConfig
			var validationErr error
			go func() {
				got, validationErr = LoadDiscoveryConfig(root)
				close(done)
			}()
			select {
			case <-done:
				if validationErr == nil || !reflect.DeepEqual(got, DiscoveryConfig{}) {
					t.Fatalf("special file result = %#v, error = %v", got, validationErr)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("validation blocked on a special file")
			}
		})
	}
}

func TestLoadDiscoveryConfigQuotesUntrustedDiagnosticFields(t *testing.T) {
	config := "apiVersion: keystone/v1alpha1\nworkspaceRoot: .\n\"bad\\nkey\": true\nbazel:\n  version: 9.3.3\n  platform: host\n  analysisFlags: []\ndiscovery:\n  scope: //cases:all\n"
	root := makeRepo(t, config, ".")
	_, err := LoadDiscoveryConfig(root)
	if err == nil || !strings.Contains(err.Error(), `\n`) || strings.Contains(err.Error(), "\n") {
		t.Fatalf("diagnostic = %q; expected escaped, single-line field text", err)
	}

	config = "apiVersion: keystone/v1alpha1\nworkspaceRoot: .\n\"bad\\nkey\":\n  alias: &value [text]\n  ref: *value\nbazel:\n  version: 9.3.3\n  platform: host\n  analysisFlags: []\ndiscovery:\n  scope: //cases:all\n"
	root = makeRepo(t, config, ".")
	_, err = LoadDiscoveryConfig(root)
	if err == nil || !strings.Contains(err.Error(), `\n`) || strings.Contains(err.Error(), "\n") {
		t.Fatalf("alias diagnostic = %q; expected escaped, single-line field text", err)
	}
}

func TestLoadDiscoveryConfigRejectsOversizedInput(t *testing.T) {
	root := makeRepo(t, strings.Repeat("x", maxConfigBytes+1), ".")
	got, err := LoadDiscoveryConfig(root)
	if err == nil || !strings.Contains(err.Error(), "256 KiB") {
		t.Fatalf("oversized config error = %v", err)
	}
	if !reflect.DeepEqual(got, DiscoveryConfig{}) {
		t.Fatalf("failed validation returned usable config: %#v", got)
	}
}

func TestLoadDiscoveryConfigRejectsMissingUnreadableAndSymlinkedConfig(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		root := t.TempDir()
		got, err := LoadDiscoveryConfig(root)
		if err == nil || !strings.Contains(err.Error(), "keystone.yaml") {
			t.Fatalf("missing config error = %v", err)
		}
		if !reflect.DeepEqual(got, DiscoveryConfig{}) {
			t.Fatalf("failed validation returned usable config: %#v", got)
		}
	})

	t.Run("unreadable", func(t *testing.T) {
		root := makeRepo(t, validConfig, ".")
		configPath := filepath.Join(root, "keystone.yaml")
		if err := os.Chmod(configPath, 0); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(configPath, 0o644)
		got, err := LoadDiscoveryConfig(root)
		if err == nil {
			t.Skip("current user can read mode-000 files")
		}
		if !strings.Contains(err.Error(), "keystone.yaml") || !reflect.DeepEqual(got, DiscoveryConfig{}) {
			t.Fatalf("unreadable result = %#v, error = %v", got, err)
		}
	})

	t.Run("symlink", func(t *testing.T) {
		root := t.TempDir()
		outside := t.TempDir()
		if err := os.WriteFile(filepath.Join(outside, "keystone.yaml"), []byte(validConfig), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(outside, "keystone.yaml"), filepath.Join(root, "keystone.yaml")); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		got, err := LoadDiscoveryConfig(root)
		if err == nil || !strings.Contains(err.Error(), "keystone.yaml") {
			t.Fatalf("symlink config error = %v", err)
		}
		if !reflect.DeepEqual(got, DiscoveryConfig{}) {
			t.Fatalf("failed validation returned usable config: %#v", got)
		}
	})
}

func replaceConfig(t *testing.T, root, replacement string) {
	t.Helper()
	config := strings.Replace(validConfig, "workspaceRoot: .", replacement, 1)
	mustWrite(t, filepath.Join(root, "keystone.yaml"), config)
}

func mustWrite(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
}
