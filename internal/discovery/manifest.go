package discovery

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
)

const (
	manifestAPIVersion = "keystone/v1alpha1"
	manifestKind       = "SelectionManifest"
	maxRepositoryIDLen = 128
)

var (
	repositoryIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	digestPattern       = regexp.MustCompile(`^[0-9a-f]{64}$`)
	reasonPattern       = regexp.MustCompile(`^[a-z_]+$`)
)

// Manifest is the selection contract consumed by the build and test phases. It
// has no timestamps, scratch paths or raw tool output, so equal inputs produce
// identical bytes.
type Manifest struct {
	APIVersion    string              `json:"apiVersion"`
	Kind          string              `json:"kind"`
	RepositoryID  string              `json:"repositoryId"`
	Comparison    string              `json:"comparison"`
	HeadSHA       string              `json:"headSha"`
	BaseSHA       *string             `json:"baseSha"`
	Baseline      Baseline            `json:"baseline"`
	Configuration ConfigurationRecord `json:"configuration"`
	Tools         ToolsRecord         `json:"tools"`
	Selection     SelectionRecord     `json:"selection"`
}

type Baseline struct {
	Outcome      string  `json:"outcome"`
	Reason       string  `json:"reason"`
	CandidateSHA *string `json:"candidateSha"`
}

type ConfigurationRecord struct {
	SHA256        string   `json:"sha256"`
	WorkspaceRoot string   `json:"workspaceRoot"`
	Platform      string   `json:"platform"`
	AnalysisFlags []string `json:"analysisFlags"`
	Scope         string   `json:"scope"`
}

type ToolsRecord struct {
	Bazel              ToolRecord `json:"bazel"`
	TargetDeterminator ToolRecord `json:"targetDeterminator"`
}

type ToolRecord struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

type SelectionRecord struct {
	Mode       string   `json:"mode"`
	Reason     string   `json:"reason"`
	ScopeCount int      `json:"scopeCount"`
	Labels     []string `json:"labels"`
}

// MarshalCanonical validates the manifest and returns its canonical bytes. The
// output is indented JSON with a final newline and fields in declaration order.
func (m Manifest) MarshalCanonical() ([]byte, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// Validate checks the manifest against the fields and invariants in the
// ValidateRepositoryID reports whether id can name a repository in a manifest.
// The CLI and the manifest share this rule.
func ValidateRepositoryID(id string) error {
	if len(id) == 0 || len(id) > maxRepositoryIDLen || !repositoryIDPattern.MatchString(id) {
		return errors.New("repository identity must be 1 to 128 letters, digits, '.', '_' or '-'")
	}
	return nil
}

// specification. Labels must be canonical, sorted and unique, and a full
// selection must name the whole scope.
func (m Manifest) Validate() error {
	if m.APIVersion != manifestAPIVersion || m.Kind != manifestKind {
		return errors.New("manifest has an unsupported apiVersion or kind")
	}
	if ValidateRepositoryID(m.RepositoryID) != nil {
		return errors.New("manifest repository identity is invalid")
	}
	if m.Comparison != "pull_request" {
		return errors.New("manifest comparison is unsupported")
	}
	if !validFullObjectID(m.HeadSHA) {
		return errors.New("manifest head is not a full lowercase object ID")
	}
	if m.BaseSHA != nil && !validFullObjectID(*m.BaseSHA) {
		return errors.New("manifest base is not a full lowercase object ID")
	}
	if !reasonPattern.MatchString(m.Baseline.Outcome) || !reasonPattern.MatchString(m.Baseline.Reason) {
		return errors.New("manifest baseline outcome or reason is invalid")
	}
	if m.Baseline.Outcome == "usable_base" && m.BaseSHA == nil {
		return errors.New("usable base requires a base revision")
	}
	if m.Baseline.CandidateSHA != nil && !validFullObjectID(*m.Baseline.CandidateSHA) {
		return errors.New("manifest candidate is not a full lowercase object ID")
	}
	if !digestPattern.MatchString(m.Configuration.SHA256) || m.Configuration.WorkspaceRoot == "" ||
		m.Configuration.Platform == "" || m.Configuration.AnalysisFlags == nil || m.Configuration.Scope == "" {
		return errors.New("manifest configuration is incomplete")
	}
	for _, tool := range []ToolRecord{m.Tools.Bazel, m.Tools.TargetDeterminator} {
		if tool.Version == "" || !digestPattern.MatchString(tool.SHA256) {
			return errors.New("manifest tool identity is incomplete")
		}
	}
	if m.Selection.Mode != "affected" && m.Selection.Mode != "full" {
		return errors.New("manifest selection mode is unsupported")
	}
	if !reasonPattern.MatchString(m.Selection.Reason) {
		return errors.New("manifest selection reason is invalid")
	}
	if m.Selection.ScopeCount < 1 {
		return errors.New("manifest scope count must be positive")
	}
	if m.Selection.Labels == nil {
		return errors.New("manifest labels must be an array")
	}
	if len(m.Selection.Labels) > m.Selection.ScopeCount {
		return errors.New("manifest selects more labels than its scope")
	}
	if m.Selection.Mode == "full" && len(m.Selection.Labels) != m.Selection.ScopeCount {
		return errors.New("full selection must list the whole scope")
	}
	for index, label := range m.Selection.Labels {
		canonical, err := normalizeSelectionLabel(label)
		if err != nil || canonical != label {
			return fmt.Errorf("manifest label %d is not canonical", index)
		}
		if index > 0 && !(m.Selection.Labels[index-1] < label) {
			return errors.New("manifest labels must be sorted and unique")
		}
	}
	return nil
}

func validFullObjectID(value string) bool {
	return validObjectID(value, 40) || validObjectID(value, 64)
}

// WriteManifest publishes the canonical manifest at path and returns its SHA-256.
// The bytes go to a temporary file in the same directory and are synced before
// they are linked into place. The link fails if path exists, so an existing
// manifest is never replaced, and a failed write leaves no file at path.
func WriteManifest(path string, manifest Manifest) (string, error) {
	data, err := manifest.MarshalCanonical()
	if err != nil {
		return "", err
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if _, err := os.Lstat(absolute); err == nil {
		return "", fmt.Errorf("manifest %s already exists", filepath.Base(absolute))
	} else if !os.IsNotExist(err) {
		return "", err
	}
	temp, err := os.CreateTemp(filepath.Dir(absolute), ".keystone-manifest-*.tmp")
	if err != nil {
		return "", fmt.Errorf("cannot create manifest temporary file: %w", err)
	}
	tempName := temp.Name()
	published := false
	defer func() {
		if !published {
			_ = os.Remove(tempName)
		}
	}()
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return "", fmt.Errorf("cannot write manifest: %w", err)
	}
	if err := temp.Chmod(0o644); err != nil {
		_ = temp.Close()
		return "", err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return "", fmt.Errorf("cannot sync manifest: %w", err)
	}
	if err := temp.Close(); err != nil {
		return "", err
	}
	if err := os.Link(tempName, absolute); err != nil {
		if os.IsExist(err) {
			return "", fmt.Errorf("manifest %s already exists", filepath.Base(absolute))
		}
		return "", fmt.Errorf("cannot publish manifest: %w", err)
	}
	published = true
	_ = os.Remove(tempName)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// sortedLabels returns a sorted, non-nil copy of labels. The selector uses it
// before validation, so an empty selection still encodes as an array.
func sortedLabels(labels []string) []string {
	copied := make([]string, len(labels))
	copy(copied, labels)
	sort.Strings(copied)
	return copied
}
