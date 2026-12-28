package discovery

import (
	"reflect"
	"testing"
)

func scopeSet(labels ...string) map[string]struct{} {
	set := make(map[string]struct{}, len(labels))
	for _, label := range labels {
		set[label] = struct{}{}
	}
	return set
}

func TestParseSelectionLabelsAcceptsValidOutput(t *testing.T) {
	scope := scopeSet("//app:app", "//lib:lib", "//lib/sub:sub", "//cases:direct")
	tests := []struct {
		name   string
		output string
		want   []string
	}{
		{name: "empty diff is an empty selection", output: "", want: []string{}},
		{name: "short form expands to explicit name", output: "//app\n", want: []string{"//app:app"}},
		{name: "nested short form uses last segment", output: "//lib/sub\n", want: []string{"//lib/sub:sub"}},
		{name: "canonical main prefixes normalize", output: "@@//app:app\n@//lib:lib\n@_main//cases:direct\n", want: []string{"//app:app", "//cases:direct", "//lib:lib"}},
		{name: "duplicates collapse after normalization", output: "//app\n//app:app\n@@//app:app\n", want: []string{"//app:app"}},
		{name: "unsorted input is sorted bytewise", output: "//lib:lib\n//app:app\n", want: []string{"//app:app", "//lib:lib"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseSelectionLabels([]byte(test.output), false, scope)
			if err != nil {
				t.Fatalf("parseSelectionLabels() error = %v", err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("labels = %#v, want %#v", got, test.want)
			}
		})
	}
}

func TestParseSelectionLabelsRejectsInvalidOutput(t *testing.T) {
	scope := scopeSet("//app:app", "//lib:lib", "//cases:direct")
	tests := []struct {
		name      string
		output    string
		truncated bool
	}{
		{name: "missing final newline", output: "//app:app"},
		{name: "carriage return", output: "//app:app\r\n"},
		{name: "blank line", output: "//app:app\n\n//lib:lib\n"},
		{name: "leading blank line", output: "\n//app:app\n"},
		{name: "target determinator error marker", output: "Target Determinator invocation Error\n"},
		{name: "change annotation after label", output: "//app:app Changes: file\n"},
		{name: "external repository", output: "@other//app:app\n"},
		{name: "external canonical repository", output: "@@other+//app:app\n"},
		{name: "out of scope label rejects the whole output", output: "//app:app\n//outside:thing\n"},
		{name: "wildcard is not a label", output: "//...\n"},
		{name: "parent traversal", output: "//app/../lib:lib\n"},
		{name: "relative label", output: "app:app\n"},
		{name: "empty package and name", output: "//:\n"},
		{name: "control byte", output: "//app:app\x00\n"},
		{name: "invalid UTF-8", output: "//app:\xff\n"},
		{name: "truncated stdout", output: "//app:app\n", truncated: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got, err := parseSelectionLabels([]byte(test.output), test.truncated, scope); err == nil {
				t.Fatalf("parseSelectionLabels() = %#v, want error", got)
			}
		})
	}
}

func TestNormalizeSelectionLabelAcceptsBazelCharacterSets(t *testing.T) {
	tests := map[string]string{
		"//:node_modules/@types/node":     "//:node_modules/@types/node",
		"//pkg:node_modules/@types/node":  "//pkg:node_modules/@types/node",
		"//a@b/c:d":                       "//a@b/c:d",
		"//app:a#b$c%d&e(f)g[h]i{j}k!l":   "//app:a#b$c%d&e(f)g[h]i{j}k!l",
		"//app:x^y~z+w=v,u;t<s>r?q|p'o\"": "//app:x^y~z+w=v,u;t<s>r?q|p'o\"",
		"//lib:name...suffix":             "//lib:name...suffix",
		"//lib:v1.2.3":                    "//lib:v1.2.3",
		"//lib/sub":                       "//lib/sub:sub",
	}
	for input, want := range tests {
		got, err := normalizeSelectionLabel(input)
		if err != nil || got != want {
			t.Fatalf("normalizeSelectionLabel(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
}

func TestNormalizeSelectionLabelRejectsWildcardsAndNoncanonicalForms(t *testing.T) {
	rejected := []string{
		"//...",
		"//...:thing",
		"//a/...",
		"//a/.../b:c",
		"//a:...",
		"//a:all",
		"//a:*",
		"//a:b*c",
		"//a/b:c d",
		"//a:b:c",
		"//a//b:c",
		"//a/:b",
		"//a/./b:c",
		"//a:..",
		"//a:b/",
		"//a:/b",
		"@repo//a:b",
		"//a:b\\c",
	}
	for _, input := range rejected {
		if got, err := normalizeSelectionLabel(input); err == nil {
			t.Fatalf("normalizeSelectionLabel(%q) = %q, want error", input, got)
		}
	}
}

func TestParseScopeOutputAcceptsSpecialCharacterLabels(t *testing.T) {
	labels, err := parseScopeOutput([]byte("//:node_modules/@types/node\n\n//app:x#y\n"), false)
	if err != nil {
		t.Fatalf("parseScopeOutput() error = %v", err)
	}
	want := []string{"//:node_modules/@types/node", "//app:x#y"}
	if !reflect.DeepEqual(labels, want) {
		t.Fatalf("labels = %#v, want %#v", labels, want)
	}
}

func TestParseSelectionLabelsRejectsEmptyScopeSetAgainstAnyLabel(t *testing.T) {
	if _, err := parseSelectionLabels([]byte("//app:app\n"), false, scopeSet()); err == nil {
		t.Fatal("expected a label outside an empty scope to fail")
	}
}
