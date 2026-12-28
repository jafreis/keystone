// Package discovery selects the Bazel targets affected by a pull request.
//
// Resolver turns a pinned head and destination into a typed revision result. The
// selector then verifies the pinned Bazel and Target Determinator binaries, runs
// Target Determinator in a disposable checkout of the head, validates its labels
// against the compatible head scope and writes a canonical manifest. Caller
// repositories are only read. Tool stdout is never used after a failure, and a
// failed comparison selects the full head scope.
package discovery

import (
	"context"
	"time"
)

type ComparisonKind string

const (
	ComparisonPullRequest     ComparisonKind = "pull_request"
	ComparisonProtectedBranch ComparisonKind = "protected_branch"
)

type ComparisonContext interface {
	comparisonKind() ComparisonKind
}

type PullRequestContext struct {
	DestinationSHA string
}

func (PullRequestContext) comparisonKind() ComparisonKind { return ComparisonPullRequest }

type ProtectedBranchContext struct {
	Ref             string
	ConfigurationID string
	ReleaseEvidence ReleaseEvidence
}

func (ProtectedBranchContext) comparisonKind() ComparisonKind { return ComparisonProtectedBranch }

type ReleaseEvidenceStatus string

const (
	ReleaseEvidenceAvailable   ReleaseEvidenceStatus = "available"
	ReleaseEvidenceFirst       ReleaseEvidenceStatus = "first_release"
	ReleaseEvidenceMissing     ReleaseEvidenceStatus = "missing"
	ReleaseEvidenceUnavailable ReleaseEvidenceStatus = "unavailable"
)

type ReleaseEvidence struct {
	Status   ReleaseEvidenceStatus
	Snapshot *ReleaseSnapshot
	Reason   string
}

type ReleaseSnapshot struct {
	ReleaseID       string
	RepositoryID    string
	Ref             string
	ConfigurationID string
	CommitSHA       string
	ReleaseOrder    uint64
	Authoritative   bool
	Successful      bool
}

type HistorySource struct {
	Location         string
	AllowedProtocols []string
}

type HistoryPolicy struct {
	MaxRounds       int
	Depths          []int
	RecoveryTimeout time.Duration
	MaxOutputBytes  int
	MaxScratchBytes int64
	ScratchRoot     string
}

type Request struct {
	RepositoryID  string
	GitDir        string
	HeadSHA       string
	Comparison    ComparisonContext
	HistorySource *HistorySource
	Policy        HistoryPolicy
}

type ResolutionOutcome string

const (
	OutcomeUsableBase ResolutionOutcome = "usable_base"
	OutcomeFullScope  ResolutionOutcome = "full_scope"
	OutcomeFailed     ResolutionOutcome = "failed"
	OutcomeCanceled   ResolutionOutcome = "canceled"
)

type SelectionReason string

const (
	ReasonPRMergeBase                  SelectionReason = "pr_merge_base"
	ReasonEqualRevision                SelectionReason = "equal_revision"
	ReasonPRNoCommonAncestor           SelectionReason = "pr_no_common_ancestor"
	ReasonPRAmbiguousMergeBase         SelectionReason = "pr_ambiguous_merge_base"
	ReasonPRHistoryIncomplete          SelectionReason = "pr_history_incomplete"
	ReasonProtectedReleaseAncestor     SelectionReason = "protected_release_ancestor"
	ReasonProtectedFirstRelease        SelectionReason = "protected_first_release"
	ReasonProtectedBaselineMissing     SelectionReason = "protected_baseline_missing"
	ReasonProtectedBaselineUnavailable SelectionReason = "protected_baseline_unavailable"
	ReasonProtectedConfigChanged       SelectionReason = "protected_configuration_changed"
	ReasonProtectedRepositoryMismatch  SelectionReason = "protected_repository_mismatch"
	ReasonProtectedRefMismatch         SelectionReason = "protected_ref_mismatch"
	ReasonProtectedEvidenceInvalid     SelectionReason = "protected_evidence_invalid"
	ReasonProtectedNotAncestor         SelectionReason = "protected_release_not_ancestor"
	ReasonProtectedHistoryIncomplete   SelectionReason = "protected_history_incomplete"
	ReasonPRInvalidBaseline            SelectionReason = "pr_invalid_baseline"
	ReasonProtectedInvalidBaseline     SelectionReason = "protected_invalid_baseline"
	ReasonDestinationUnreadable        SelectionReason = "destination_unreadable"
	ReasonHeadUnreadable               SelectionReason = "head_unreadable"
	ReasonInvalidHead                  SelectionReason = "invalid_head"
	ReasonInvalidComparison            SelectionReason = "invalid_comparison"
	ReasonGitUnavailable               SelectionReason = "git_unavailable"
	ReasonHistoryUnavailable           SelectionReason = "history_unavailable"
	ReasonHistoryBudgetExhausted       SelectionReason = "history_budget_exhausted"
	ReasonGraphError                   SelectionReason = "graph_error"
	ReasonCanceled                     SelectionReason = "canceled"
	ReasonUnsupported                  SelectionReason = "unsupported"

	// Full-selection reasons from the Target Determinator execution path.
	ReasonBaseUnavailable         SelectionReason = "base_unavailable"
	ReasonConfigurationChanged    SelectionReason = "configuration_changed"
	ReasonSubmodulesUnsupported   SelectionReason = "submodules_unsupported"
	ReasonComparisonFailed        SelectionReason = "comparison_failed"
	ReasonComparisonTimeout       SelectionReason = "comparison_timeout"
	ReasonComparisonOutputInvalid SelectionReason = "comparison_output_invalid"
)

type FetchTermination string

const (
	FetchNotAttempted    FetchTermination = "not_attempted"
	FetchCompleted       FetchTermination = "completed"
	FetchUnavailable     FetchTermination = "unavailable"
	FetchBudgetExhausted FetchTermination = "budget_exhausted"
	FetchCanceled        FetchTermination = "canceled"
	FetchDeadline        FetchTermination = "deadline"
)

type FetchMetadata struct {
	Attempts    int
	Depths      []int
	Termination FetchTermination
}

type ResolutionResult struct {
	Outcome          ResolutionOutcome
	Comparison       ComparisonKind
	HeadSHA          string
	BaseSHA          string
	Reason           SelectionReason
	CandidateRelease string
	CandidateSHA     string
	Fetch            FetchMetadata
	Diagnostic       string
}

type CommandResult struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
	Err      error
	// StderrTail holds the last bytes of stderr when the spec asked for them. It
	// is separate from Stderr, which keeps the head.
	StderrTail []byte
	// OutputTruncated is true when either stream exceeded its limit. Callers
	// that parse stdout must check StdoutTruncated instead, so noisy diagnostics
	// cannot invalidate complete output.
	OutputTruncated bool
	StdoutTruncated bool
	StderrTruncated bool
	// PipeWaitExpired reports that the process exited while a descendant still
	// held an output pipe. Its output may be incomplete.
	PipeWaitExpired bool
}

type GitRunner interface {
	Run(context.Context, string, []string) CommandResult
}

type Resolver struct {
	Runner GitRunner
}

func NewResolver(runner GitRunner) Resolver {
	return Resolver{Runner: runner}
}
