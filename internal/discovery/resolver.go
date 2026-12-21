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
	comparison, err := normalizeComparison(req.Comparison)
	if err != nil {
		return ResolutionResult{}, err
	}
	req.Comparison = comparison
	result := ResolutionResult{
		Comparison: comparison.comparisonKind(),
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
		return r.resolveMissingHead(ctx, req, policy, format, result, comparison)
	}
	result.HeadSHA = req.HeadSHA
	return r.resolveComparison(ctx, req, policy, format, result, comparison)
}

func normalizeComparison(comparison ComparisonContext) (ComparisonContext, error) {
	switch value := comparison.(type) {
	case PullRequestContext:
		return value, nil
	case *PullRequestContext:
		if value == nil {
			return nil, errors.New("pull-request comparison is nil")
		}
		return *value, nil
	case ProtectedBranchContext:
		return value, nil
	case *ProtectedBranchContext:
		if value == nil {
			return nil, errors.New("protected-branch comparison is nil")
		}
		return *value, nil
	default:
		return nil, errors.New("unsupported comparison context")
	}
}

func (r Resolver) resolveComparison(ctx context.Context, req Request, policy HistoryPolicy, format objectFormat, result ResolutionResult, comparison ComparisonContext) (ResolutionResult, error) {
	switch value := comparison.(type) {
	case PullRequestContext:
		return r.resolvePullRequest(ctx, req, policy, format, result, value)
	case ProtectedBranchContext:
		return r.resolveProtectedBranch(ctx, req, policy, format, result, value)
	default:
		result.Outcome = OutcomeFailed
		result.Reason = ReasonInvalidComparison
		result.Diagnostic = "unsupported comparison context"
		return result, nil
	}
}

func (r Resolver) resolveMissingHead(ctx context.Context, req Request, policy HistoryPolicy, format objectFormat, result ResolutionResult, comparison ComparisonContext) (ResolutionResult, error) {
	ids, err := recoveryIDs(req.HeadSHA, comparison, format)
	if err != nil {
		result.Outcome = OutcomeFailed
		result.Reason = ReasonInvalidComparison
		result.Diagnostic = sanitizeDiagnostic(err.Error())
		return result, nil
	}
	source, hasSource, sourceErr := requestRecoverySource(req)
	if !hasSource || sourceErr != nil {
		result.Outcome = OutcomeFailed
		result.Reason = ReasonHeadUnreadable
		if sourceErr != nil {
			result.Diagnostic = sanitizeDiagnostic(sourceErr.Error())
		} else {
			result.Diagnostic = "pinned head is not a commit in the configured repository"
		}
		return result, nil
	}
	recovered, metadata := r.recoverHistory(ctx, req, policy, source, ids, format, func(proofContext context.Context, recoveryRequest Request) (proofResult, error) {
		headPresent, verifyErr := r.verifyCommit(proofContext, recoveryRequest.GitDir, req.HeadSHA)
		if verifyErr != nil {
			return proofResult{}, verifyErr
		}
		if !headPresent {
			return proofResult{outcome: OutcomeFailed, reason: ReasonHeadUnreadable, diagnostic: "pinned head remains unreadable after recovery", incomplete: true}, nil
		}
		proof, proofErr := r.comparisonProof(proofContext, recoveryRequest, format, comparison)
		proof.headVerified = true
		return proof, proofErr
	})
	result.Fetch = metadata
	if recovered.outcome == OutcomeCanceled {
		return applyProof(result, recovered), nil
	}
	if !recovered.headVerified {
		result.Outcome = OutcomeFailed
		result.Reason = ReasonHeadUnreadable
		result.Diagnostic = "pinned head is not a commit after bounded recovery"
		return result, nil
	}
	result.HeadSHA = req.HeadSHA
	if recovered.incomplete || recovered.reason == ReasonHistoryBudgetExhausted {
		recovered.outcome = OutcomeFullScope
		if comparison.comparisonKind() == ComparisonPullRequest {
			recovered.reason = ReasonPRHistoryIncomplete
		} else {
			recovered.reason = ReasonProtectedHistoryIncomplete
		}
	}
	return applyProof(result, recovered), nil
}

func recoveryIDs(head string, comparison ComparisonContext, format objectFormat) ([]string, error) {
	ids := []string{head}
	switch value := comparison.(type) {
	case PullRequestContext:
		if !validObjectID(value.DestinationSHA, format.length) {
			return nil, errors.New("destination is not a full object ID")
		}
		return append(ids, value.DestinationSHA), nil
	case ProtectedBranchContext:
		if value.ReleaseEvidence.Status == ReleaseEvidenceAvailable && value.ReleaseEvidence.Snapshot != nil && validObjectID(value.ReleaseEvidence.Snapshot.CommitSHA, format.length) {
			ids = append(ids, value.ReleaseEvidence.Snapshot.CommitSHA)
		}
		return ids, nil
	default:
		return nil, errors.New("unsupported comparison context")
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
	recovered, metadata := r.recoverHistory(ctx, req, policy, source, []string{req.HeadSHA, comparison.DestinationSHA}, format, func(proofContext context.Context, recoveryRequest Request) (proofResult, error) {
		return r.pullRequestProof(proofContext, recoveryRequest, format, comparison.DestinationSHA)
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
	proof := proofResult{headVerified: true}
	destinationPresent, err := r.verifyCommit(ctx, req.GitDir, destination)
	if err != nil {
		proof.outcome = OutcomeFullScope
		proof.reason = ReasonPRInvalidBaseline
		proof.diagnostic = sanitizeDiagnostic(err.Error())
		return proof, nil
	}
	if !destinationPresent {
		proof.outcome = OutcomeFullScope
		proof.reason = ReasonDestinationUnreadable
		proof.diagnostic = "pinned destination is not a commit in the configured repository"
		proof.incomplete = true
		return proof, nil
	}
	completeHead, err := r.reachableHistoryComplete(ctx, req.GitDir, req.HeadSHA, format)
	if err != nil {
		proof.outcome = OutcomeFullScope
		proof.reason = ReasonPRInvalidBaseline
		proof.diagnostic = sanitizeDiagnostic(err.Error())
		return proof, nil
	}
	completeDestination, err := r.reachableHistoryComplete(ctx, req.GitDir, destination, format)
	if err != nil {
		proof.outcome = OutcomeFullScope
		proof.reason = ReasonPRInvalidBaseline
		proof.diagnostic = sanitizeDiagnostic(err.Error())
		return proof, nil
	}
	if !completeHead || !completeDestination {
		proof.outcome = OutcomeFullScope
		proof.reason = ReasonPRHistoryIncomplete
		proof.diagnostic = "a pinned revision reaches a shallow-history boundary"
		proof.incomplete = true
		return proof, nil
	}
	bases, err := r.mergeBases(ctx, req.GitDir, req.HeadSHA, destination, format)
	if err != nil {
		proof.outcome = OutcomeFullScope
		proof.reason = ReasonPRInvalidBaseline
		proof.diagnostic = sanitizeDiagnostic(err.Error())
		return proof, nil
	}
	switch len(bases) {
	case 0:
		proof.outcome = OutcomeFullScope
		proof.reason = ReasonPRNoCommonAncestor
		proof.diagnostic = "pinned revisions have no common ancestor"
		return proof, nil
	case 1:
		proof.outcome = OutcomeUsableBase
		proof.reason = ReasonPRMergeBase
		proof.base = bases[0]
		return proof, nil
	default:
		proof.outcome = OutcomeFullScope
		proof.reason = ReasonPRAmbiguousMergeBase
		proof.diagnostic = "pinned revisions have multiple best common ancestors"
		return proof, nil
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
	proof, err := r.protectedComparisonProof(ctx, req, format, comparison)
	if err != nil {
		if ctx.Err() != nil {
			result.Outcome = OutcomeCanceled
			result.Reason = ReasonCanceled
			result.Diagnostic = sanitizeDiagnostic(ctx.Err().Error())
			return result, nil
		}
		result.Outcome = OutcomeFullScope
		result.Reason = ReasonProtectedInvalidBaseline
		result.Diagnostic = sanitizeDiagnostic(err.Error())
		return result, nil
	}
	result.CandidateRelease = proof.candidateRelease
	if proof.candidate != "" {
		result.CandidateSHA = proof.candidate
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
	ids, idsErr := recoveryIDs(req.HeadSHA, comparison, format)
	if idsErr != nil {
		result.Outcome = OutcomeFullScope
		result.Reason = ReasonProtectedInvalidBaseline
		result.Diagnostic = sanitizeDiagnostic(idsErr.Error())
		return result, nil
	}
	recovered, metadata := r.recoverHistory(ctx, req, policy, source, ids, format, func(proofContext context.Context, recoveryRequest Request) (proofResult, error) {
		return r.protectedComparisonProof(proofContext, recoveryRequest, format, comparison)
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

func (r Resolver) comparisonProof(ctx context.Context, req Request, format objectFormat, comparison ComparisonContext) (proofResult, error) {
	switch value := comparison.(type) {
	case PullRequestContext:
		if !validObjectID(value.DestinationSHA, format.length) {
			return proofResult{outcome: OutcomeFullScope, reason: ReasonPRInvalidBaseline, diagnostic: "destination is not a full object ID"}, nil
		}
		if value.DestinationSHA == req.HeadSHA {
			return proofResult{outcome: OutcomeUsableBase, reason: ReasonEqualRevision, base: req.HeadSHA, headVerified: true}, nil
		}
		return r.pullRequestProof(ctx, req, format, value.DestinationSHA)
	case ProtectedBranchContext:
		return r.protectedComparisonProof(ctx, req, format, value)
	default:
		return proofResult{outcome: OutcomeFullScope, reason: ReasonProtectedInvalidBaseline, diagnostic: "unsupported comparison context"}, nil
	}
}

func (r Resolver) protectedComparisonProof(ctx context.Context, req Request, format objectFormat, comparison ProtectedBranchContext) (proofResult, error) {
	if comparison.Ref == "" || comparison.ConfigurationID == "" {
		return proofResult{outcome: OutcomeFailed, reason: ReasonInvalidComparison, diagnostic: "protected branch ref and configuration identity are required"}, nil
	}
	evidence := comparison.ReleaseEvidence
	switch evidence.Status {
	case ReleaseEvidenceFirst:
		return proofResult{outcome: OutcomeFullScope, reason: ReasonProtectedFirstRelease}, nil
	case ReleaseEvidenceMissing:
		return proofResult{outcome: OutcomeFullScope, reason: ReasonProtectedBaselineMissing, diagnostic: sanitizeDiagnostic(evidence.Reason)}, nil
	case ReleaseEvidenceUnavailable:
		return proofResult{outcome: OutcomeFullScope, reason: ReasonProtectedBaselineUnavailable, diagnostic: sanitizeDiagnostic(evidence.Reason)}, nil
	case ReleaseEvidenceAvailable:
	default:
		return proofResult{outcome: OutcomeFailed, reason: ReasonInvalidComparison, diagnostic: "unknown release evidence status"}, nil
	}
	snapshot := evidence.Snapshot
	if snapshot == nil || snapshot.ReleaseID == "" || !snapshot.Authoritative || !snapshot.Successful || snapshot.RepositoryID == "" || snapshot.Ref == "" || snapshot.ConfigurationID == "" {
		return proofResult{outcome: OutcomeFullScope, reason: ReasonProtectedEvidenceInvalid, diagnostic: "release evidence is incomplete or not authoritative and successful"}, nil
	}
	proof := proofResult{candidate: snapshot.CommitSHA, candidateRelease: snapshot.ReleaseID}
	if snapshot.RepositoryID != req.RepositoryID {
		proof.outcome = OutcomeFullScope
		proof.reason = ReasonProtectedRepositoryMismatch
		return proof, nil
	}
	if snapshot.Ref != comparison.Ref {
		proof.outcome = OutcomeFullScope
		proof.reason = ReasonProtectedRefMismatch
		return proof, nil
	}
	if snapshot.ConfigurationID != comparison.ConfigurationID {
		proof.outcome = OutcomeFullScope
		proof.reason = ReasonProtectedConfigChanged
		return proof, nil
	}
	if !validObjectID(snapshot.CommitSHA, format.length) {
		proof.outcome = OutcomeFullScope
		proof.reason = ReasonProtectedEvidenceInvalid
		proof.diagnostic = "released commit is not a full object ID"
		return proof, nil
	}
	graphProof, err := r.protectedBranchProof(ctx, req, format, snapshot.CommitSHA)
	if err != nil {
		return proof, err
	}
	graphProof.candidate = snapshot.CommitSHA
	graphProof.candidateRelease = snapshot.ReleaseID
	return graphProof, nil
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
	proof := proofResult{headVerified: true}
	candidatePresent, err := r.verifyCommit(ctx, req.GitDir, candidate)
	if err != nil {
		proof.outcome = OutcomeFullScope
		proof.reason = ReasonProtectedInvalidBaseline
		proof.diagnostic = sanitizeDiagnostic(err.Error())
		return proof, nil
	}
	if !candidatePresent {
		proof.outcome = OutcomeFullScope
		proof.reason = ReasonProtectedBaselineUnavailable
		proof.diagnostic = "released commit is not available in the configured repository"
		proof.incomplete = true
		return proof, nil
	}
	ancestor, err := r.isAncestor(ctx, req.GitDir, candidate, req.HeadSHA)
	if err != nil {
		proof.outcome = OutcomeFullScope
		proof.reason = ReasonProtectedInvalidBaseline
		proof.diagnostic = sanitizeDiagnostic(err.Error())
		return proof, nil
	}
	if ancestor {
		proof.outcome = OutcomeUsableBase
		proof.reason = ReasonProtectedReleaseAncestor
		proof.base = candidate
		proof.candidate = candidate
		return proof, nil
	}
	completeHead, err := r.reachableHistoryComplete(ctx, req.GitDir, req.HeadSHA, format)
	if err != nil {
		proof.outcome = OutcomeFullScope
		proof.reason = ReasonProtectedInvalidBaseline
		proof.diagnostic = sanitizeDiagnostic(err.Error())
		return proof, nil
	}
	completeCandidate, err := r.reachableHistoryComplete(ctx, req.GitDir, candidate, format)
	if err != nil {
		proof.outcome = OutcomeFullScope
		proof.reason = ReasonProtectedInvalidBaseline
		proof.diagnostic = sanitizeDiagnostic(err.Error())
		return proof, nil
	}
	if !completeHead || !completeCandidate {
		proof.outcome = OutcomeFullScope
		proof.reason = ReasonProtectedHistoryIncomplete
		proof.diagnostic = "a protected revision reaches a shallow-history boundary"
		proof.incomplete = true
		return proof, nil
	}
	proof.outcome = OutcomeFullScope
	proof.reason = ReasonProtectedNotAncestor
	proof.diagnostic = "released commit is not an ancestor of the pinned head"
	return proof, nil
}

func applyProof(result ResolutionResult, proof proofResult) ResolutionResult {
	result.Outcome = proof.outcome
	result.Reason = proof.reason
	result.BaseSHA = proof.base
	if proof.candidate != "" {
		result.CandidateSHA = proof.candidate
	}
	if proof.candidateRelease != "" {
		result.CandidateRelease = proof.candidateRelease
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
