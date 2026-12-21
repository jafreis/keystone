package discovery

import (
	"context"
	"errors"
	"fmt"
)

// Resolve verifies the pinned head and the request's typed comparison context.
// Expected discovery outcomes, including full-scope fallback, failure and
// cancellation, are returned in ResolutionResult without an error. An error is
// reserved for invalid resolver requests or policy values that cannot be
// evaluated.
func (r Resolver) Resolve(ctx context.Context, req Request) (ResolutionResult, error) {
	if ctx == nil {
		return ResolutionResult{}, errors.New("resolution context is nil")
	}
	policy, err := defaultHistoryPolicy(req.Policy)
	if err != nil {
		return ResolutionResult{}, err
	}
	if r.Runner == nil {
		r.Runner = ExecGitRunner{MaxOutputBytes: policy.MaxOutputBytes}
	}
	if req.RepositoryID == "" || req.GitDir == "" || req.Comparison == nil {
		return ResolutionResult{}, errors.New("repository identity, Git directory and comparison are required")
	}
	result := ResolutionResult{
		Comparison: req.Comparison.comparisonKind(),
		Fetch:      FetchMetadata{Termination: FetchNotAttempted},
	}
	if err := ctx.Err(); err != nil {
		result.Outcome = OutcomeCanceled
		result.Reason = ReasonCanceled
		result.Diagnostic = sanitizeDiagnostic(err.Error())
		return result, nil
	}
	format, err := r.readObjectFormat(ctx, req.GitDir)
	if err != nil {
		if ctx.Err() != nil {
			result.Outcome = OutcomeCanceled
			result.Reason = ReasonCanceled
			result.Diagnostic = sanitizeDiagnostic(ctx.Err().Error())
			return result, nil
		}
		result.Outcome = OutcomeFailed
		result.Reason = ReasonGitUnavailable
		result.Diagnostic = sanitizeDiagnostic(err.Error())
		return result, nil
	}
	if !validObjectID(req.HeadSHA, format.length) {
		result.Outcome = OutcomeFailed
		result.Reason = ReasonInvalidHead
		result.Diagnostic = "head is not a full " + format.name + " object ID"
		return result, nil
	}
	headPresent, err := r.verifyCommit(ctx, req.GitDir, req.HeadSHA)
	if err != nil {
		if ctx.Err() != nil {
			result.Outcome = OutcomeCanceled
			result.Reason = ReasonCanceled
			result.Diagnostic = sanitizeDiagnostic(ctx.Err().Error())
			return result, nil
		}
		result.Outcome = OutcomeFailed
		result.Reason = ReasonHeadUnreadable
		result.Diagnostic = sanitizeDiagnostic(err.Error())
		return result, nil
	}
	if !headPresent {
		result.Outcome = OutcomeFailed
		result.Reason = ReasonHeadUnreadable
		result.Diagnostic = "pinned head is not a commit in the configured repository"
		return result, nil
	}
	result.HeadSHA = req.HeadSHA

	switch comparison := req.Comparison.(type) {
	case PullRequestContext:
		return r.resolvePullRequest(ctx, req, policy, format, result, comparison)
	case *PullRequestContext:
		if comparison == nil {
			return ResolutionResult{}, errors.New("pull-request comparison is nil")
		}
		return r.resolvePullRequest(ctx, req, policy, format, result, *comparison)
	case ProtectedBranchContext:
		return r.resolveProtectedBranch(ctx, req, policy, format, result, comparison)
	case *ProtectedBranchContext:
		if comparison == nil {
			return ResolutionResult{}, errors.New("protected-branch comparison is nil")
		}
		return r.resolveProtectedBranch(ctx, req, policy, format, result, *comparison)
	default:
		result.Outcome = OutcomeFailed
		result.Reason = ReasonInvalidComparison
		result.Diagnostic = "unsupported comparison context"
		return result, nil
	}
}

func (r Resolver) resolvePullRequest(
	ctx context.Context,
	req Request,
	policy HistoryPolicy,
	format objectFormat,
	result ResolutionResult,
	comparison PullRequestContext,
) (ResolutionResult, error) {
	if !validObjectID(comparison.DestinationSHA, format.length) {
		result.Outcome = OutcomeFailed
		result.Reason = ReasonInvalidComparison
		result.Diagnostic = "destination is not a full " + format.name + " object ID"
		return result, nil
	}
	if comparison.DestinationSHA == req.HeadSHA {
		result.Outcome = OutcomeUsableBase
		result.BaseSHA = req.HeadSHA
		result.Reason = ReasonEqualRevision
		return result, nil
	}

	proof, err := r.pullRequestProof(ctx, req, format, comparison.DestinationSHA)
	if err != nil {
		if ctx.Err() != nil {
			result.Outcome = OutcomeCanceled
			result.Reason = ReasonCanceled
			result.Diagnostic = sanitizeDiagnostic(ctx.Err().Error())
			return result, nil
		}
		result.Outcome = OutcomeFailed
		result.Reason = ReasonGraphError
		result.Diagnostic = sanitizeDiagnostic(err.Error())
		return result, nil
	}
	if !proof.incomplete {
		return applyProof(result, proof), nil
	}
	source, hasSource, sourceErr := requestRecoverySource(req)
	if !hasSource {
		proof.outcome = OutcomeFullScope
		proof.reason = ReasonPRHistoryIncomplete
		return applyProof(result, proof), nil
	}
	if sourceErr != nil {
		result.Outcome = OutcomeFullScope
		result.Reason = ReasonHistoryUnavailable
		result.Diagnostic = sanitizeDiagnostic(sourceErr.Error())
		return result, nil
	}
	recovered, metadata := r.recoverHistory(ctx, req, policy, source, []string{req.HeadSHA, comparison.DestinationSHA}, func(proofContext context.Context) (proofResult, error) {
		return r.pullRequestProof(proofContext, req, format, comparison.DestinationSHA)
	})
	result.Fetch = metadata
	if recovered.outcome == OutcomeCanceled {
		return applyProof(result, recovered), nil
	}
	if recovered.incomplete || recovered.reason == ReasonHistoryBudgetExhausted {
		recovered.outcome = OutcomeFullScope
		recovered.reason = ReasonPRHistoryIncomplete
	}
	return applyProof(result, recovered), nil
}

func (r Resolver) pullRequestProof(ctx context.Context, req Request, format objectFormat, destination string) (proofResult, error) {
	if err := ctx.Err(); err != nil {
		return proofResult{outcome: OutcomeCanceled, reason: ReasonCanceled, diagnostic: sanitizeDiagnostic(err.Error()), fatal: true}, err
	}
	headPresent, err := r.verifyCommit(ctx, req.GitDir, req.HeadSHA)
	if err != nil {
		return proofResult{}, err
	}
	if !headPresent {
		return proofResult{outcome: OutcomeFailed, reason: ReasonHeadUnreadable, diagnostic: "pinned head is not a commit after history recovery", fatal: true}, nil
	}
	destinationPresent, err := r.verifyCommit(ctx, req.GitDir, destination)
	if err != nil {
		return proofResult{}, err
	}
	if !destinationPresent {
		return proofResult{outcome: OutcomeFullScope, reason: ReasonDestinationUnreadable, diagnostic: "pinned destination is not a commit in the configured repository", incomplete: true}, nil
	}
	shallow, err := r.shallowRepository(ctx, req.GitDir)
	if err != nil {
		return proofResult{}, err
	}
	if shallow {
		return proofResult{outcome: OutcomeFullScope, reason: ReasonPRHistoryIncomplete, diagnostic: "repository history is shallow", incomplete: true}, nil
	}
	bases, err := r.mergeBases(ctx, req.GitDir, req.HeadSHA, destination, format)
	if err != nil {
		return proofResult{outcome: OutcomeFailed, reason: ReasonGraphError, diagnostic: sanitizeDiagnostic(err.Error()), fatal: true}, nil
	}
	switch len(bases) {
	case 0:
		return proofResult{outcome: OutcomeFullScope, reason: ReasonPRNoCommonAncestor, diagnostic: "pinned revisions have no common ancestor"}, nil
	case 1:
		return proofResult{outcome: OutcomeUsableBase, reason: ReasonPRMergeBase, base: bases[0]}, nil
	default:
		return proofResult{outcome: OutcomeFullScope, reason: ReasonPRAmbiguousMergeBase, diagnostic: "pinned revisions have multiple best common ancestors"}, nil
	}
}

func (r Resolver) resolveProtectedBranch(
	ctx context.Context,
	req Request,
	policy HistoryPolicy,
	format objectFormat,
	result ResolutionResult,
	comparison ProtectedBranchContext,
) (ResolutionResult, error) {
	if comparison.Ref == "" || comparison.ConfigurationID == "" {
		result.Outcome = OutcomeFailed
		result.Reason = ReasonInvalidComparison
		result.Diagnostic = "protected branch ref and configuration identity are required"
		return result, nil
	}
	evidence := comparison.ReleaseEvidence
	switch evidence.Status {
	case ReleaseEvidenceFirst:
		result.Outcome = OutcomeFullScope
		result.Reason = ReasonProtectedFirstRelease
		return result, nil
	case ReleaseEvidenceMissing:
		result.Outcome = OutcomeFullScope
		result.Reason = ReasonProtectedBaselineMissing
		result.Diagnostic = sanitizeDiagnostic(evidence.Reason)
		return result, nil
	case ReleaseEvidenceUnavailable:
		result.Outcome = OutcomeFullScope
		result.Reason = ReasonProtectedBaselineUnavailable
		result.Diagnostic = sanitizeDiagnostic(evidence.Reason)
		return result, nil
	case ReleaseEvidenceAvailable:
		// Continue below after validating the caller-provided identity.
	default:
		result.Outcome = OutcomeFailed
		result.Reason = ReasonInvalidComparison
		result.Diagnostic = "unknown release evidence status"
		return result, nil
	}
	snapshot := evidence.Snapshot
	if snapshot == nil || snapshot.ReleaseID == "" || !snapshot.Authoritative || !snapshot.Successful || snapshot.RepositoryID == "" || snapshot.Ref == "" || snapshot.ConfigurationID == "" {
		result.Outcome = OutcomeFullScope
		result.Reason = ReasonProtectedEvidenceInvalid
		result.Diagnostic = "release evidence is incomplete or not authoritative and successful"
		return result, nil
	}
	result.CandidateRelease = snapshot.ReleaseID
	if snapshot.RepositoryID != req.RepositoryID {
		result.Outcome = OutcomeFullScope
		result.Reason = ReasonProtectedRepositoryMismatch
		return result, nil
	}
	if snapshot.Ref != comparison.Ref {
		result.Outcome = OutcomeFullScope
		result.Reason = ReasonProtectedRefMismatch
		return result, nil
	}
	if snapshot.ConfigurationID != comparison.ConfigurationID {
		result.Outcome = OutcomeFullScope
		result.Reason = ReasonProtectedConfigChanged
		return result, nil
	}
	if !validObjectID(snapshot.CommitSHA, format.length) {
		result.Outcome = OutcomeFullScope
		result.Reason = ReasonProtectedEvidenceInvalid
		result.Diagnostic = "released commit is not a full object ID"
		return result, nil
	}
	result.CandidateSHA = snapshot.CommitSHA

	proof, err := r.protectedBranchProof(ctx, req, format, snapshot.CommitSHA)
	if err != nil {
		if ctx.Err() != nil {
			result.Outcome = OutcomeCanceled
			result.Reason = ReasonCanceled
			result.Diagnostic = sanitizeDiagnostic(ctx.Err().Error())
			return result, nil
		}
		result.Outcome = OutcomeFailed
		result.Reason = ReasonGraphError
		result.Diagnostic = sanitizeDiagnostic(err.Error())
		return result, nil
	}
	if !proof.incomplete {
		return applyProof(result, proof), nil
	}
	source, hasSource, sourceErr := requestRecoverySource(req)
	if !hasSource {
		proof.outcome = OutcomeFullScope
		proof.reason = ReasonProtectedHistoryIncomplete
		return applyProof(result, proof), nil
	}
	if sourceErr != nil {
		result.Outcome = OutcomeFullScope
		result.Reason = ReasonHistoryUnavailable
		result.Diagnostic = sanitizeDiagnostic(sourceErr.Error())
		return result, nil
	}
	recovered, metadata := r.recoverHistory(ctx, req, policy, source, []string{req.HeadSHA, snapshot.CommitSHA}, func(proofContext context.Context) (proofResult, error) {
		return r.protectedBranchProof(proofContext, req, format, snapshot.CommitSHA)
	})
	result.Fetch = metadata
	if recovered.outcome == OutcomeCanceled {
		return applyProof(result, recovered), nil
	}
	if recovered.incomplete || recovered.reason == ReasonHistoryBudgetExhausted {
		recovered.outcome = OutcomeFullScope
		recovered.reason = ReasonProtectedHistoryIncomplete
	}
	return applyProof(result, recovered), nil
}

func (r Resolver) protectedBranchProof(ctx context.Context, req Request, format objectFormat, candidate string) (proofResult, error) {
	if err := ctx.Err(); err != nil {
		return proofResult{outcome: OutcomeCanceled, reason: ReasonCanceled, diagnostic: sanitizeDiagnostic(err.Error()), fatal: true}, err
	}
	headPresent, err := r.verifyCommit(ctx, req.GitDir, req.HeadSHA)
	if err != nil {
		return proofResult{}, err
	}
	if !headPresent {
		return proofResult{outcome: OutcomeFailed, reason: ReasonHeadUnreadable, diagnostic: "pinned head is not a commit after history recovery", fatal: true}, nil
	}
	candidatePresent, err := r.verifyCommit(ctx, req.GitDir, candidate)
	if err != nil {
		return proofResult{}, err
	}
	if !candidatePresent {
		return proofResult{outcome: OutcomeFullScope, reason: ReasonProtectedBaselineUnavailable, diagnostic: "released commit is not available in the configured repository", incomplete: true}, nil
	}
	shallow, err := r.shallowRepository(ctx, req.GitDir)
	if err != nil {
		return proofResult{}, err
	}
	if shallow {
		return proofResult{outcome: OutcomeFullScope, reason: ReasonProtectedHistoryIncomplete, diagnostic: "repository history is shallow", incomplete: true}, nil
	}
	ancestor, err := r.isAncestor(ctx, req.GitDir, candidate, req.HeadSHA)
	if err != nil {
		return proofResult{outcome: OutcomeFailed, reason: ReasonGraphError, diagnostic: sanitizeDiagnostic(err.Error()), fatal: true}, nil
	}
	if !ancestor {
		return proofResult{outcome: OutcomeFullScope, reason: ReasonProtectedNotAncestor, diagnostic: "released commit is not an ancestor of the pinned head"}, nil
	}
	return proofResult{outcome: OutcomeUsableBase, reason: ReasonProtectedReleaseAncestor, base: candidate, candidate: candidate}, nil
}

func applyProof(result ResolutionResult, proof proofResult) ResolutionResult {
	result.Outcome = proof.outcome
	result.Reason = proof.reason
	result.BaseSHA = proof.base
	if proof.candidate != "" {
		result.CandidateSHA = proof.candidate
	}
	result.Diagnostic = sanitizeDiagnostic(proof.diagnostic)
	if result.Outcome == OutcomeCanceled {
		result.BaseSHA = ""
	}
	return result
}

func (r ResolutionResult) Validate() error {
	if r.Reason == "" {
		return fmt.Errorf("resolution reason is empty")
	}
	if r.Outcome == OutcomeUsableBase && r.BaseSHA == "" {
		return fmt.Errorf("usable-base resolution has no base")
	}
	if r.Outcome != OutcomeUsableBase && r.BaseSHA != "" {
		return fmt.Errorf("non-usable resolution has a base")
	}
	return nil
}
