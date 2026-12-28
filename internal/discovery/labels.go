package discovery

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

const maxSelectionLabelBytes = 4096

// tdErrorMarker is printed by Target Determinator before a late failure. It is
// rejected as a label, and the same output is also rejected by the exit check.
const tdErrorMarker = "Target Determinator invocation Error"

// parseSelectionLabels validates Target Determinator stdout against the
// compatible head scope. Output is accepted only as complete, newline-terminated
// Bazel labels. One invalid line rejects the whole output, because a partial
// selection can hide a required target. The result is sorted by bytes and
// deduplicated. An empty output is a valid empty selection.
func parseSelectionLabels(output []byte, truncated bool, scope map[string]struct{}) ([]string, error) {
	if truncated {
		return nil, errors.New("selection output exceeded its limit")
	}
	if len(output) == 0 {
		return []string{}, nil
	}
	if !utf8.Valid(output) {
		return nil, errors.New("selection output is not valid UTF-8")
	}
	if strings.ContainsRune(string(output), '\r') {
		return nil, errors.New("selection output contains a carriage return")
	}
	if output[len(output)-1] != '\n' {
		return nil, errors.New("selection output does not end with a newline")
	}
	lines := strings.Split(string(output[:len(output)-1]), "\n")
	seen := make(map[string]struct{}, len(lines))
	labels := make([]string, 0, len(lines))
	for index, line := range lines {
		if line == tdErrorMarker {
			return nil, errors.New("selection output reports a Target Determinator error")
		}
		label, err := normalizeSelectionLabel(line)
		if err != nil {
			return nil, fmt.Errorf("selection line %d: %w", index+1, err)
		}
		if _, inScope := scope[label]; !inScope {
			return nil, fmt.Errorf("selection line %d is outside the compatible head scope", index+1)
		}
		if _, duplicate := seen[label]; duplicate {
			continue
		}
		seen[label] = struct{}{}
		labels = append(labels, label)
	}
	sort.Strings(labels)
	return labels, nil
}

// normalizeSelectionLabel accepts one Bazel label of the main repository and
// returns its canonical form. Short labels such as //app are expanded to
// //app:app, and the main-repository prefixes are rewritten to //. External
// repositories, wildcards, whitespace and any other syntax are rejected.
func normalizeSelectionLabel(line string) (string, error) {
	if line == "" {
		return "", errors.New("blank line")
	}
	if len(line) > maxSelectionLabelBytes {
		return "", errors.New("label is too long")
	}
	if strings.ContainsAny(line, " \t\x00") || !isPrintableASCII(line) {
		return "", errors.New("label contains whitespace or control bytes")
	}
	for _, prefix := range []string{"@@//", "@//", "@_main//"} {
		if strings.HasPrefix(line, prefix) {
			line = "//" + line[len(prefix):]
			break
		}
	}
	if strings.HasPrefix(line, "@") {
		return "", errors.New("external repository labels are not supported")
	}
	if !strings.HasPrefix(line, "//") {
		return "", errors.New("label is not absolute in the main repository")
	}
	body := line[2:]
	pkg, name, hasName := strings.Cut(body, ":")
	if strings.Contains(name, ":") {
		return "", errors.New("label has more than one colon")
	}
	if err := validatePackagePath(pkg); err != nil {
		return "", err
	}
	if !hasName {
		if pkg == "" {
			return "", errors.New("label names no package")
		}
		name = pkg[strings.LastIndex(pkg, "/")+1:]
	}
	if err := validateTargetName(name); err != nil {
		return "", err
	}
	return "//" + pkg + ":" + name, nil
}

func validatePackagePath(pkg string) error {
	if pkg == "" {
		return nil
	}
	for _, segment := range strings.Split(pkg, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return errors.New("package path is not canonical")
		}
		if segment == "..." {
			return errors.New("package path is a wildcard pattern")
		}
		if !allLabelBytes(segment, false) {
			return errors.New("package path contains unsupported characters")
		}
	}
	return nil
}

func validateTargetName(name string) error {
	if name == "" {
		return errors.New("target name is empty")
	}
	if name == "." || name == ".." || name == "..." {
		return errors.New("target name is not a label")
	}
	if name == "all" {
		return errors.New("target name all is a wildcard pattern")
	}
	if strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") || strings.Contains(name, "//") {
		return errors.New("target name is not canonical")
	}
	if !allLabelBytes(name, true) {
		return errors.New("target name contains unsupported characters")
	}
	for _, segment := range strings.Split(name, "/") {
		if segment == "." || segment == ".." || segment == "..." {
			return errors.New("target name contains a path traversal segment")
		}
	}
	return nil
}

// bazelLabelPunctuation lists the non-alphanumeric bytes in Bazel's documented
// label grammar. The grammar also allows '*', which is excluded because it is a
// wildcard in target patterns, and Keystone configuration rejects it too.
const bazelLabelPunctuation = "!%-@^_\"#$&'()+,;<=>?[]{|}~/."

// allLabelBytes reports whether every byte of value is allowed in a package
// segment or, when allowSlash is true, in a target name. Whitespace, colons and
// control bytes are never allowed.
func allLabelBytes(value string, allowSlash bool) bool {
	for index := 0; index < len(value); index++ {
		char := value[index]
		switch {
		case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z', char >= '0' && char <= '9':
		case char == '/':
			if !allowSlash {
				return false
			}
		case strings.IndexByte(bazelLabelPunctuation, char) >= 0:
		default:
			return false
		}
	}
	return true
}

func isPrintableASCII(value string) bool {
	for index := 0; index < len(value); index++ {
		if value[index] < 0x20 || value[index] > 0x7e {
			return false
		}
	}
	return true
}
