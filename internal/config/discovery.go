package config

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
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
	bazelVersionPattern     = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	repositoryNamePattern   = regexp.MustCompile(`^[A-Za-z0-9._+~-]+$`)
	maxDiagnosticFieldBytes = 128
)

// LoadDiscoveryConfig reads and validates the repository-local discovery
// configuration. It returns a zero config whenever validation fails.
func LoadDiscoveryConfig(repoRoot string) (DiscoveryConfig, error) {
	if repoRoot == "" {
		return DiscoveryConfig{}, fmt.Errorf("repository root is empty")
	}
	root, err := os.OpenRoot(repoRoot)
	if err != nil {
		return DiscoveryConfig{}, fmt.Errorf("repository root is not a directory")
	}
	defer root.Close()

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

func readConfigFile(root *os.Root) ([]byte, error) {
	file, err := openRegularRootFile(root, "keystone.yaml")
	if err != nil {
		return nil, fmt.Errorf("keystone.yaml: configuration file is unavailable")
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

func openRegularRootFile(root *os.Root, name string) (*os.File, error) {
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("file is not regular")
	}
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("file cannot be opened")
	}
	openedInfo, err := file.Stat()
	if err != nil || !openedInfo.Mode().IsRegular() {
		file.Close()
		return nil, fmt.Errorf("opened file is not regular")
	}
	return file, nil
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
			keyLocation := location + "." + quoteDiagnostic(key.Value)
			if err := rejectYAMLFeatures(key, keyLocation); err != nil {
				return err
			}
			if err := rejectYAMLFeatures(value, keyLocation); err != nil {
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
			return nil, fmt.Errorf("%s: unknown field %s", location, quoteDiagnostic(name))
		}
		if _, exists := fields[name]; exists {
			return nil, fmt.Errorf("%s: duplicate field %s", location, quoteDiagnostic(name))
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

func validateConfig(root *os.Root, raw rawDiscoveryConfig) (DiscoveryConfig, error) {
	if raw.APIVersion != "keystone/v1alpha1" {
		return DiscoveryConfig{}, fmt.Errorf("apiVersion %s is unsupported", quoteDiagnostic(raw.APIVersion))
	}
	workspaceRoot, err := normalizeRepositoryRelativePath(raw.WorkspaceRoot, "workspaceRoot")
	if err != nil {
		return DiscoveryConfig{}, err
	}
	workspacePath, err := openWorkspaceRoot(root, workspaceRoot)
	if err != nil {
		return DiscoveryConfig{}, err
	}
	defer workspacePath.Close()
	if err := requireModuleMarker(workspacePath); err != nil {
		return DiscoveryConfig{}, err
	}

	if !bazelVersionPattern.MatchString(raw.Bazel.Version) {
		return DiscoveryConfig{}, fmt.Errorf("bazel.version %s is invalid", quoteDiagnostic(raw.Bazel.Version))
	}
	if !validPlatform(raw.Bazel.Platform) {
		return DiscoveryConfig{}, fmt.Errorf("bazel.platform %s is invalid", quoteDiagnostic(raw.Bazel.Platform))
	}
	flags := append([]string(nil), raw.Bazel.AnalysisFlags...)
	if len(flags) > 1 {
		return DiscoveryConfig{}, fmt.Errorf("bazel.analysisFlags accepts at most one flag")
	}
	for _, flag := range flags {
		if flag != "--define=fixture_flavor=changed" && flag != "--define=fixture_flavor=default" {
			return DiscoveryConfig{}, fmt.Errorf("bazel.analysisFlags contains an unsupported flag %s", quoteDiagnostic(flag))
		}
	}
	if !validScope(raw.Discovery.Scope) {
		return DiscoveryConfig{}, fmt.Errorf("discovery.scope %s is invalid", quoteDiagnostic(raw.Discovery.Scope))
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
		return "", fmt.Errorf("%s %s must be repository-relative", field, quoteDiagnostic(value))
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == ".." {
			return "", fmt.Errorf("%s %s contains parent traversal", field, quoteDiagnostic(value))
		}
	}
	clean := path.Clean(value)
	if clean == ".." || strings.HasPrefix(clean, "../") || clean == "." {
		return ".", nil
	}
	return clean, nil
}

func openWorkspaceRoot(root *os.Root, relative string) (*os.Root, error) {
	workspace, err := root.OpenRoot(filepath.FromSlash(relative))
	if err != nil {
		return nil, fmt.Errorf("workspaceRoot %s is unavailable", quoteDiagnostic(relative))
	}
	return workspace, nil
}

func requireModuleMarker(workspace *os.Root) error {
	marker, err := openRegularRootFile(workspace, "MODULE.bazel")
	if err != nil {
		return fmt.Errorf("MODULE.bazel must be a regular file")
	}
	defer marker.Close()
	return nil
}

func validPlatform(value string) bool {
	if value == "host" {
		return true
	}
	if strings.HasPrefix(value, "@") {
		separator := strings.Index(value, "//")
		if separator < 2 || !validRepositoryName(value[1:separator]) {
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
	if !strings.HasPrefix(value, "//") || strings.Count(value, ":") != 1 {
		return false
	}
	body := strings.TrimPrefix(value, "//")
	separator := strings.IndexByte(body, ':')
	if separator < 0 {
		return false
	}
	packagePath := body[:separator]
	target := body[separator+1:]
	if target == "" || target == "all-targets" || !validTargetPath(target) {
		return false
	}
	return validPackagePath(packagePath, true)
}

func validPackagePath(value string, allowEmpty bool) bool {
	if value == "" {
		return allowEmpty
	}
	for _, segment := range strings.Split(value, "/") {
		if !validPackageSegment(segment) {
			return false
		}
	}
	return true
}

func validTargetPath(value string) bool {
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || segment == "." || segment == ".." || strings.Trim(segment, ".") == "" || !validBazelTargetName(segment) {
			return false
		}
	}
	return true
}

func validRepositoryName(value string) bool {
	return value != "" && repositoryNamePattern.MatchString(value) && strings.Trim(value, ".") != ""
}

func validPackageSegment(value string) bool {
	return value != "" && strings.Trim(value, ".") != "" && validBazelPackageName(value)
}

func validBazelPackageName(value string) bool {
	for _, character := range value {
		if character == '/' || character == ':' || character == '*' || character == '\\' || character == '\t' || character == '\r' || character == '\n' || character == ' ' || character == 0 {
			return false
		}
		if character < 0x20 || character == 0x7f {
			return false
		}
	}
	return true
}

func validBazelTargetName(value string) bool {
	for _, character := range value {
		if character == '/' || character == ':' || character == '*' || character == '\\' || character == '\t' || character == '\r' || character == '\n' || character == ' ' || character == 0 {
			return false
		}
		if character < 0x20 || character == 0x7f {
			return false
		}
	}
	return true
}

func quoteDiagnostic(value string) string {
	value = strings.ToValidUTF8(value, "\uFFFD")
	value = truncateDiagnostic(value, maxDiagnosticFieldBytes)
	return strconv.Quote(value)
}

func truncateDiagnostic(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	cut := value[:maxBytes]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut + "..."
}
