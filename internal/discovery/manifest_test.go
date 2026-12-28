package discovery

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testHeadSHA = "1111111111111111111111111111111111111111"
	testBaseSHA = "2222222222222222222222222222222222222222"
	testDigest  = "3333333333333333333333333333333333333333333333333333333333333333"
	testToolSHA = "4444444444444444444444444444444444444444444444444444444444444444"
)

func testManifest() Manifest {
	base := testBaseSHA
	return Manifest{
		APIVersion:   manifestAPIVersion,
		Kind:         manifestKind,
		RepositoryID: "local",
		Comparison:   "pull_request",
		HeadSHA:      testHeadSHA,
		BaseSHA:      &base,
		Baseline: Baseline{
			Outcome:      "usable_base",
			Reason:       "pr_merge_base",
			CandidateSHA: nil,
		},
		Configuration: ConfigurationRecord{
			SHA256:        testDigest,
			WorkspaceRoot: ".",
			Platform:      "host",
			AnalysisFlags: []string{"--define=fixture_flavor=default"},
			Scope:         "//cases:all",
		},
		Tools: ToolsRecord{
			Bazel:              ToolRecord{Version: "9.3.3", SHA256: testToolSHA},
			TargetDeterminator: ToolRecord{Version: "v0.1.11", SHA256: testToolSHA},
		},
		Selection: SelectionRecord{
			Mode:       "affected",
			Reason:     "pr_merge_base",
			ScopeCount: 7,
			Labels:     []string{"//cases:direct"},
		},
	}
}

const goldenManifest = `{
  "apiVersion": "keystone/v1alpha1",
  "kind": "SelectionManifest",
  "repositoryId": "local",
  "comparison": "pull_request",
  "headSha": "1111111111111111111111111111111111111111",
  "baseSha": "2222222222222222222222222222222222222222",
  "baseline": {
    "outcome": "usable_base",
    "reason": "pr_merge_base",
    "candidateSha": null
  },
  "configuration": {
    "sha256": "3333333333333333333333333333333333333333333333333333333333333333",
    "workspaceRoot": ".",
    "platform": "host",
    "analysisFlags": [
      "--define=fixture_flavor=default"
    ],
    "scope": "//cases:all"
  },
  "tools": {
    "bazel": {
      "version": "9.3.3",
      "sha256": "4444444444444444444444444444444444444444444444444444444444444444"
    },
    "targetDeterminator": {
      "version": "v0.1.11",
      "sha256": "4444444444444444444444444444444444444444444444444444444444444444"
    }
  },
  "selection": {
    "mode": "affected",
    "reason": "pr_merge_base",
    "scopeCount": 7,
    "labels": [
      "//cases:direct"
    ]
  }
}
`

func TestManifestEncodingMatchesGoldenBytes(t *testing.T) {
	data, err := testManifest().MarshalCanonical()
	if err != nil {
		t.Fatalf("MarshalCanonical() error = %v", err)
	}
	if string(data) != goldenManifest {
		t.Fatalf("manifest bytes differ:\n%s", data)
	}
}

func TestManifestEncodingIsIdenticalAcrossRepeats(t *testing.T) {
	first, err := testManifest().MarshalCanonical()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		again, err := testManifest().MarshalCanonical()
		if err != nil {
			t.Fatal(err)
		}
		if string(again) != string(first) {
			t.Fatal("repeated encoding changed the bytes")
		}
	}
}

func TestManifestEncodesNullBaseAndEmptySelectionAsArrays(t *testing.T) {
	manifest := testManifest()
	manifest.BaseSHA = nil
	manifest.Baseline = Baseline{Outcome: "full_scope", Reason: "pr_no_common_ancestor"}
	manifest.Selection = SelectionRecord{Mode: "full", Reason: "pr_no_common_ancestor", ScopeCount: 0, Labels: []string{}}
	manifest.Configuration.AnalysisFlags = []string{}
	data, err := manifest.MarshalCanonical()
	if err == nil {
		t.Fatalf("empty full scope accepted: %s", data)
	}
	manifest.Selection.ScopeCount = 1
	manifest.Selection.Labels = []string{"//cases:direct"}
	data, err = manifest.MarshalCanonical()
	if err != nil {
		t.Fatalf("MarshalCanonical() error = %v", err)
	}
	text := string(data)
	for _, want := range []string{`"baseSha": null`, `"analysisFlags": []`, `"labels": [`} {
		if !strings.Contains(text, want) {
			t.Fatalf("encoding missing %q:\n%s", want, text)
		}
	}
}

func TestManifestValidationRejectsInvalidContent(t *testing.T) {
	tests := map[string]func(*Manifest){
		"short head":               func(m *Manifest) { m.HeadSHA = "abc" },
		"uppercase head":           func(m *Manifest) { m.HeadSHA = strings.Repeat("A", 40) },
		"usable base without sha":  func(m *Manifest) { m.BaseSHA = nil },
		"unsorted labels":          func(m *Manifest) { m.Selection.Labels = []string{"//b:b", "//a:a"}; m.Selection.ScopeCount = 2 },
		"duplicate labels":         func(m *Manifest) { m.Selection.Labels = []string{"//a:a", "//a:a"}; m.Selection.ScopeCount = 2 },
		"label outside short form": func(m *Manifest) { m.Selection.Labels = []string{"//app"} },
		"unknown mode":             func(m *Manifest) { m.Selection.Mode = "partial" },
		"labels exceed scope":      func(m *Manifest) { m.Selection.ScopeCount = 0 },
		"bad digest":               func(m *Manifest) { m.Configuration.SHA256 = "xyz" },
		"empty tool version":       func(m *Manifest) { m.Tools.Bazel.Version = "" },
		"wrong api version":        func(m *Manifest) { m.APIVersion = "keystone/v2" },
		"repository id with space": func(m *Manifest) { m.RepositoryID = "my repo" },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			manifest := testManifest()
			mutate(&manifest)
			if _, err := manifest.MarshalCanonical(); err == nil {
				t.Fatal("invalid manifest was encoded")
			}
		})
	}
}

func TestWriteManifestPublishesOnlyAbsentFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "selection.json")
	digest, err := WriteManifest(path, testManifest())
	if err != nil {
		t.Fatalf("WriteManifest() error = %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != goldenManifest || len(digest) != 64 {
		t.Fatalf("written bytes or digest are wrong; digest=%q", digest)
	}
	if _, err := WriteManifest(path, testManifest()); err == nil {
		t.Fatal("WriteManifest() replaced an existing manifest")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != goldenManifest {
		t.Fatal("existing manifest was modified")
	}
}

func TestWriteManifestLeavesNoPartialFileWhenPublishingFails(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	path := filepath.Join(dir, "selection.json")
	if _, err := WriteManifest(path, testManifest()); err == nil {
		t.Skip("directory permissions do not block writes for this user")
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("manifest path exists after a failed write: %v", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("failed write left files: %v", entries)
	}
}

func TestManifestValidationAcceptsBazelCharacterLabels(t *testing.T) {
	manifest := testManifest()
	manifest.Selection.Labels = []string{"//:node_modules/@types/node", "//app:a#b$c(d)[e]"}
	manifest.Selection.ScopeCount = 2
	manifest.Selection.Mode = "full"
	if _, err := manifest.MarshalCanonical(); err != nil {
		t.Fatalf("MarshalCanonical() rejected a valid Bazel label: %v", err)
	}
}
