package config

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const maxConfigBytes = 256 * 1024

type DiscoveryConfig struct {
	APIVersion    string          `json:"apiVersion" yaml:"apiVersion"`
	WorkspaceRoot string          `json:"workspaceRoot" yaml:"workspaceRoot"`
	Bazel         BazelConfig     `json:"bazel" yaml:"bazel"`
	Discovery     DiscoveryValues `json:"discovery" yaml:"discovery"`
}

type BazelConfig struct {
	Version       string   `json:"version" yaml:"version"`
	Platform      string   `json:"platform" yaml:"platform"`
	AnalysisFlags []string `json:"analysisFlags" yaml:"analysisFlags"`
}

type DiscoveryValues struct {
	Scope string `json:"scope" yaml:"scope"`
}

type rawDiscoveryConfig struct {
	APIVersion    string          `yaml:"apiVersion"`
	WorkspaceRoot string          `yaml:"workspaceRoot"`
	Bazel         rawBazelConfig  `yaml:"bazel"`
	Discovery     rawDiscoverySet `yaml:"discovery"`
}

type rawBazelConfig struct {
	Version       string   `yaml:"version"`
	Platform      string   `yaml:"platform"`
	AnalysisFlags []string `yaml:"analysisFlags"`
}

type rawDiscoverySet struct {
	Scope string `yaml:"scope"`
}

var (
	bazelVersionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	identifierPattern   = regexp.MustCompile(`^[A-Za-z0-9._+~-]+$`)
)

// LoadDiscoveryConfig reads and validates the repository-local discovery
// configuration. It returns a zero config whenever validation fails.
func LoadDiscoveryConfig(repoRoot string) (DiscoveryConfig, error) {
	root, err := canonicalRepositoryRoot(repoRoot)
	if err != nil {
		return DiscoveryConfig{}, err
	}

	data, err := readConfigFile(root)
	if err != nil {
		return DiscoveryConfig{}, err
	}

	document, err := parseConfigDocument(data)
	if err != nil {
		return DiscoveryConfig{}, err
	}

	raw, err := decodeConfig(document)
	if err != nil {
		return DiscoveryConfig{}, err
	}

	config, err := validateConfig(root, raw)
	if err != nil {
		return DiscoveryConfig{}, err
	}
	return config, nil
}

func canonicalRepositoryRoot(repoRoot string) (string, error) {
	if repoRoot == "" {
		return "", fmt.Errorf("repository root is empty")
	}
	absolute, err := filepath.Abs(repoRoot)
	if err != nil {
		return "", fmt.Errorf("repository root cannot be resolved")
	}
	info, err := os.Stat(absolute)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("repository root is not a directory")
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", fmt.Errorf("repository root cannot be resolved")
	}
	return filepath.Clean(resolved), nil
}

func readConfigFile(root string) ([]byte, error) {
	configPath := filepath.Join(root, "keystone.yaml")
	info, err := os.Lstat(configPath)
	if err != nil {
		return nil, fmt.Errorf("keystone.yaml: configuration file is unavailable")
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("keystone.yaml: configuration file must be regular")
	}

	file, err := os.Open(configPath)
	if err != nil {
		return nil, fmt.Errorf("keystone.yaml: configuration file cannot be read")
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxConfigBytes+1))
	if err != nil {
		return nil, fmt.Errorf("keystone.yaml: configuration file cannot be read")
	}
	if len(data) > maxConfigBytes {
		return nil, fmt.Errorf("keystone.yaml: configuration exceeds the 256 KiB limit")
	}
	return data, nil
}

func parseConfigDocument(data []byte) (*yaml.Node, error) {
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("keystone.yaml: configuration is not valid UTF-8")
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		return nil, fmt.Errorf("keystone.yaml: malformed YAML")
	}
	if len(document.Content) == 0 {
		return nil, fmt.Errorf("keystone.yaml: configuration document is empty")
	}
	if err := rejectYAMLFeatures(&document, "keystone.yaml"); err != nil {
		return nil, err
	}

	var second yaml.Node
	if err := decoder.Decode(&second); err == nil {
		return nil, fmt.Errorf("keystone.yaml: multiple YAML documents are not allowed")
	} else if err != io.EOF {
		return nil, fmt.Errorf("keystone.yaml: malformed YAML document")
	}
	return &document, nil
}

func rejectYAMLFeatures(node *yaml.Node, location string) error {
	if node == nil {
		return nil
	}
	if node.Kind == yaml.AliasNode {
		return fmt.Errorf("keystone.yaml: YAML aliases are not allowed at %s", location)
	}
	switch node.Kind {
	case yaml.DocumentNode, yaml.SequenceNode:
		for index, child := range node.Content {
			if err := rejectYAMLFeatures(child, fmt.Sprintf("%s[%d]", location, index)); err != nil {
				return err
			}
		}
	case yaml.MappingNode:
		for index := 0; index < len(node.Content); index += 2 {
			key := node.Content[index]
			value := node.Content[index+1]
			if key.Kind == yaml.ScalarNode && key.Value == "<<" {
				return fmt.Errorf("keystone.yaml: YAML merges are not allowed at %s", location)
			}
			keyName := key.Value
			if err := rejectYAMLFeatures(key, location+"."+keyName); err != nil {
				return err
			}
			if err := rejectYAMLFeatures(value, location+"."+keyName); err != nil {
				return err
			}
		}
	}
	return nil
}

func decodeConfig(document *yaml.Node) (rawDiscoveryConfig, error) {
	root := document
	if root.Kind == yaml.DocumentNode {
		if len(root.Content) != 1 {
			return rawDiscoveryConfig{}, fmt.Errorf("keystone.yaml: configuration document is invalid")
		}
		root = root.Content[0]
	}
	top, err := mappingFields(root, "configuration", map[string]bool{
		"apiVersion":    true,
		"workspaceRoot": true,
		"bazel":         true,
		"discovery":     true,
	})
	if err != nil {
		return rawDiscoveryConfig{}, err
	}
	for _, field := range []string{"apiVersion", "workspaceRoot", "bazel", "discovery"} {
		if _, ok := top[field]; !ok {
			return rawDiscoveryConfig{}, fmt.Errorf("%s is required", field)
		}
	}
	if err := requireStringNode(top["apiVersion"], "apiVersion"); err != nil {
		return rawDiscoveryConfig{}, err
	}
	if err := requireStringNode(top["workspaceRoot"], "workspaceRoot"); err != nil {
		return rawDiscoveryConfig{}, err
	}

	bazel, err := mappingFields(top["bazel"], "bazel", map[string]bool{
		"version":       true,
		"platform":      true,
		"analysisFlags": true,
	})
	if err != nil {
		return rawDiscoveryConfig{}, err
	}
	for _, field := range []string{"version", "platform"} {
		if _, ok := bazel[field]; !ok {
			return rawDiscoveryConfig{}, fmt.Errorf("bazel.%s is required", field)
		}
		if err := requireStringNode(bazel[field], "bazel."+field); err != nil {
			return rawDiscoveryConfig{}, err
		}
	}
	if flags, ok := bazel["analysisFlags"]; ok {
		if flags.Kind != yaml.SequenceNode {
			return rawDiscoveryConfig{}, fmt.Errorf("bazel.analysisFlags must be a sequence")
		}
		for index, flag := range flags.Content {
			if err := requireStringNode(flag, fmt.Sprintf("bazel.analysisFlags[%d]", index)); err != nil {
				return rawDiscoveryConfig{}, err
			}
		}
	}

	discovery, err := mappingFields(top["discovery"], "discovery", map[string]bool{"scope": true})
	if err != nil {
		return rawDiscoveryConfig{}, err
	}
	if _, ok := discovery["scope"]; !ok {
		return rawDiscoveryConfig{}, fmt.Errorf("discovery.scope is required")
	}
	if err := requireStringNode(discovery["scope"], "discovery.scope"); err != nil {
		return rawDiscoveryConfig{}, err
	}

	var raw rawDiscoveryConfig
	if err := root.Decode(&raw); err != nil {
		return rawDiscoveryConfig{}, fmt.Errorf("keystone.yaml: typed configuration is invalid")
	}
	if raw.Bazel.AnalysisFlags == nil {
		raw.Bazel.AnalysisFlags = []string{}
	}
	return raw, nil
}

func mappingFields(node *yaml.Node, location string, allowed map[string]bool) (map[string]*yaml.Node, error) {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s must be a mapping", location)
	}
	fields := make(map[string]*yaml.Node, len(node.Content)/2)
	for index := 0; index < len(node.Content); index += 2 {
		key := node.Content[index]
		if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || key.Value == "" {
			return nil, fmt.Errorf("%s contains an invalid field name", location)
		}
		name := key.Value
		if !allowed[name] {
			return nil, fmt.Errorf("%s: unknown field %q", name, name)
		}
		if _, exists := fields[name]; exists {
			return nil, fmt.Errorf("%s: duplicate field %q", location, name)
		}
		fields[name] = node.Content[index+1]
	}
	return fields, nil
}

func requireStringNode(node *yaml.Node, location string) error {
	if node == nil || node.Kind != yaml.ScalarNode || node.Tag != "!!str" || node.Value == "" {
		return fmt.Errorf("%s must be a non-empty string", location)
	}
	return nil
}

func validateConfig(root string, raw rawDiscoveryConfig) (DiscoveryConfig, error) {
	if raw.APIVersion != "keystone/v1alpha1" {
		return DiscoveryConfig{}, fmt.Errorf("apiVersion %q is unsupported", raw.APIVersion)
	}
	workspaceRoot, err := normalizeRepositoryRelativePath(raw.WorkspaceRoot, "workspaceRoot")
	if err != nil {
		return DiscoveryConfig{}, err
	}
	workspacePath, err := resolveWithinRepository(root, workspaceRoot, "workspaceRoot")
	if err != nil {
		return DiscoveryConfig{}, err
	}
	if err := requireModuleMarker(root, workspacePath); err != nil {
		return DiscoveryConfig{}, err
	}

	if !bazelVersionPattern.MatchString(raw.Bazel.Version) {
		return DiscoveryConfig{}, fmt.Errorf("bazel.version %q is invalid", raw.Bazel.Version)
	}
	if !validPlatform(raw.Bazel.Platform) {
		return DiscoveryConfig{}, fmt.Errorf("bazel.platform %q is invalid", raw.Bazel.Platform)
	}
	flags := append([]string(nil), raw.Bazel.AnalysisFlags...)
	if len(flags) > 1 {
		return DiscoveryConfig{}, fmt.Errorf("bazel.analysisFlags accepts at most one flag")
	}
	for _, flag := range flags {
		if flag != "--define=fixture_flavor=changed" && flag != "--define=fixture_flavor=default" {
			return DiscoveryConfig{}, fmt.Errorf("bazel.analysisFlags contains an unsupported flag %q", flag)
		}
	}
	if !validScope(raw.Discovery.Scope) {
		return DiscoveryConfig{}, fmt.Errorf("discovery.scope %q is invalid", raw.Discovery.Scope)
	}

	if flags == nil {
		flags = []string{}
	}
	return DiscoveryConfig{
		APIVersion:    raw.APIVersion,
		WorkspaceRoot: workspaceRoot,
		Bazel: BazelConfig{
			Version:       raw.Bazel.Version,
			Platform:      raw.Bazel.Platform,
			AnalysisFlags: flags,
		},
		Discovery: DiscoveryValues{Scope: raw.Discovery.Scope},
	}, nil
}

func normalizeRepositoryRelativePath(value, field string) (string, error) {
	if value == "" || strings.Contains(value, "\\") || filepath.IsAbs(value) || strings.HasPrefix(value, "/") || (len(value) >= 2 && value[1] == ':') {
		return "", fmt.Errorf("%s %q must be repository-relative", field, value)
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == ".." {
			return "", fmt.Errorf("%s %q contains parent traversal", field, value)
		}
	}
	clean := path.Clean(value)
	if clean == ".." || strings.HasPrefix(clean, "../") || clean == "." {
		return ".", nil
	}
	return clean, nil
}

func resolveWithinRepository(root, relative, field string) (string, error) {
	candidate := filepath.Join(root, filepath.FromSlash(relative))
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", fmt.Errorf("%s %q is unavailable", field, relative)
	}
	if !isWithin(root, resolved) {
		return "", fmt.Errorf("%s %q resolves outside repository to %q", field, relative, resolved)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("%s %q must be a directory", field, relative)
	}
	return resolved, nil
}

func requireModuleMarker(root, workspace string) error {
	marker := filepath.Join(workspace, "MODULE.bazel")
	resolved, err := filepath.EvalSymlinks(marker)
	if err != nil {
		return fmt.Errorf("MODULE.bazel is unavailable")
	}
	if !isWithin(root, resolved) {
		return fmt.Errorf("MODULE.bazel resolves outside repository to %q", resolved)
	}
	info, err := os.Lstat(marker)
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("MODULE.bazel must be a regular file")
	}
	return nil
}

func isWithin(root, target string) bool {
	relative, err := filepath.Rel(root, target)
	if err != nil || relative == ".." {
		return false
	}
	return !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func validPlatform(value string) bool {
	if value == "host" {
		return true
	}
	if strings.HasPrefix(value, "@") {
		separator := strings.Index(value, "//")
		if separator < 2 || !identifierPattern.MatchString(value[1:separator]) {
			return false
		}
		return validAbsoluteLabel("//" + value[separator+2:])
	}
	return validAbsoluteLabel(value)
}

func validScope(value string) bool {
	if value == "//..." {
		return true
	}
	if strings.HasSuffix(value, "/...") {
		packagePath := strings.TrimSuffix(value, "/...")
		if !strings.HasPrefix(packagePath, "//") {
			return false
		}
		return validPackagePath(strings.TrimPrefix(packagePath, "//"), false)
	}
	return validAbsoluteLabel(value)
}

func validAbsoluteLabel(value string) bool {
	if !strings.HasPrefix(value, "//") || strings.Count(value, ":") != 1 || strings.ContainsAny(value, "\\*?,()[]{}\t\r\n ") {
		return false
	}
	body := strings.TrimPrefix(value, "//")
	separator := strings.IndexByte(body, ':')
	if separator < 0 {
		return false
	}
	packagePath := body[:separator]
	target := body[separator+1:]
	if target == "" || strings.Contains(target, "...") || !validTargetPath(target) {
		return false
	}
	return validPackagePath(packagePath, true)
}

func validPackagePath(value string, allowEmpty bool) bool {
	if value == "" {
		return allowEmpty
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || segment == "." || segment == ".." || segment == "..." || !identifierPattern.MatchString(segment) {
			return false
		}
	}
	return true
}

func validTargetPath(value string) bool {
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || segment == "." || segment == ".." || !identifierPattern.MatchString(segment) {
			return false
		}
	}
	return true
}
