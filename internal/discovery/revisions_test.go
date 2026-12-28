package discovery

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestResolvePullRequestUsesPinnedDestinationWithoutFetching(t *testing.T) {
	repo := newRevisionRepo(t)
	base := commitRevision(t, repo, "base")
	if err := runGitTest(repo, "branch", "main"); err != nil {
		t.Fatal(err)
	}
	if err := runGitTest(repo, "checkout", "-q", "-b", "feature"); err != nil {
		t.Fatal(err)
	}
	head := commitRevision(t, repo, "head")
	if err := runGitTest(repo, "checkout", "-q", "main"); err != nil {
		t.Fatal(err)
	}
	_ = commitRevision(t, repo, "destination moved after event")

	result, err := NewResolver(nil).Resolve(t.Context(), Request{
		RepositoryID: "repo-1",
		GitDir:       filepath.Join(repo, ".git"),
		HeadSHA:      head,
		Comparison:   PullRequestContext{DestinationSHA: base},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeUsableBase || result.HeadSHA != head || result.BaseSHA != base || result.Reason != ReasonPRMergeBase {
		t.Fatalf("result = %#v", result)
	}
	if result.Fetch.Attempts != 0 {
		t.Fatalf("fetch attempts = %d, want 0", result.Fetch.Attempts)
	}
}

func TestResolveMissingHeadRecoversFromApprovedSourceWithinBaselineBudget(t *testing.T) {
	source := newRevisionRepo(t)
	base := commitRevision(t, source, "base")
	if err := runGitTest(source, "branch", "main"); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "checkout")
	if err := runGitTest(filepath.Dir(target), "clone", "--no-local", source, target); err != nil {
		t.Fatal(err)
	}
	head := commitRevision(t, source, "head missing from checkout")

	result, err := NewResolver(nil).Resolve(t.Context(), Request{
		RepositoryID:  "repo-1",
		GitDir:        filepath.Join(target, ".git"),
		HeadSHA:       head,
		HistorySource: &HistorySource{Location: source},
		Comparison:    PullRequestContext{DestinationSHA: base},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeUsableBase || result.HeadSHA != head || result.BaseSHA != base || result.Fetch.Attempts != 1 || result.Reason != ReasonPRMergeBase {
		t.Fatalf("result = %#v", result)
	}
}

func TestResolveRejectsTypedNilComparisonPointers(t *testing.T) {
	repo := newRevisionRepo(t)
	head := commitRevision(t, repo, "head")
	var pullRequest *PullRequestContext
	var protected *ProtectedBranchContext
	for name, comparison := range map[string]ComparisonContext{"pull request": pullRequest, "protected branch": protected} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recovered := recover(); recovered != nil {
					t.Fatalf("Resolve panicked: %v", recovered)
				}
			}()
			if _, err := NewResolver(nil).Resolve(t.Context(), Request{
				RepositoryID: "repo-1",
				GitDir:       filepath.Join(repo, ".git"),
				HeadSHA:      head,
				Comparison:   comparison,
			}); err == nil {
				t.Fatal("Resolve() error = nil, want typed-nil comparison error")
			}
		})
	}
}

func TestResolveUsesOnlyFullPinnedObjectIDsAndExplicitGitStorage(t *testing.T) {
	repo := newRevisionRepo(t)
	base := commitRevision(t, repo, "base")
	head := commitRevision(t, repo, "head")
	other := newRevisionRepo(t)
	_ = commitRevision(t, other, "outside")

	recording := &recordingGitRunner{delegate: ExecGitRunner{}}
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	result, err := NewResolver(recording).Resolve(t.Context(), Request{
		RepositoryID: "repo-1",
		GitDir:       filepath.Join(repo, ".git"),
		HeadSHA:      head,
		Comparison:   PullRequestContext{DestinationSHA: base},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeUsableBase || result.BaseSHA != base {
		t.Fatalf("result = %#v", result)
	}
	for _, command := range recording.commands {
		for _, argument := range command {
			if strings.Contains(argument, base) || strings.Contains(argument, head) {
				if argument != base && argument != head {
					t.Fatalf("revision argument %q was not a bare full object ID", argument)
				}
			}
		}
	}
	if len(recording.commands) == 0 {
		t.Fatal("resolver did not invoke Git")
	}
}

func TestResolveProtectedBranchUsesReleasedAncestorAcrossFailedRuns(t *testing.T) {
	repo := newRevisionRepo(t)
	release := commitRevision(t, repo, "released")
	_ = commitRevision(t, repo, "failed run one")
	_ = commitRevision(t, repo, "failed run two")
	head := commitRevision(t, repo, "current head")

	result, err := NewResolver(nil).Resolve(t.Context(), Request{
		RepositoryID: "repo-1",
		GitDir:       filepath.Join(repo, ".git"),
		HeadSHA:      head,
		Comparison: ProtectedBranchContext{
			Ref:             "refs/heads/main",
			ConfigurationID: "config-a",
			ReleaseEvidence: ReleaseEvidence{
				Status: ReleaseEvidenceAvailable,
				Snapshot: &ReleaseSnapshot{
					ReleaseID:       "release-7",
					RepositoryID:    "repo-1",
					Ref:             "refs/heads/main",
					ConfigurationID: "config-a",
					CommitSHA:       release,
					ReleaseOrder:    7,
					Authoritative:   true,
					Successful:      true,
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeUsableBase || result.BaseSHA != release || result.CandidateRelease != "release-7" || result.Reason != ReasonProtectedReleaseAncestor {
		t.Fatalf("result = %#v", result)
	}
}

func TestResolveEqualPullRequestRevisionIsAValidBase(t *testing.T) {
	repo := newRevisionRepo(t)
	head := commitRevision(t, repo, "same")

	result, err := NewResolver(nil).Resolve(t.Context(), Request{
		RepositoryID: "repo-1",
		GitDir:       filepath.Join(repo, ".git"),
		HeadSHA:      head,
		Comparison:   PullRequestContext{DestinationSHA: head},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeUsableBase || result.BaseSHA != head || result.Reason != ReasonEqualRevision {
		t.Fatalf("result = %#v", result)
	}
}

func TestResolvePullRequestWithUnrelatedCompleteHistoriesUsesFullScope(t *testing.T) {
	repo := newRevisionRepo(t)
	destination := commitRevision(t, repo, "destination root")
	if err := runGitTest(repo, "checkout", "-q", "--orphan", "unrelated"); err != nil {
		t.Fatal(err)
	}
	if err := runGitTest(repo, "rm", "-q", "-r", "--cached", "."); err != nil {
		t.Fatal(err)
	}
	head := commitRevision(t, repo, "unrelated root")

	result, err := NewResolver(nil).Resolve(t.Context(), Request{
		RepositoryID: "repo-1",
		GitDir:       filepath.Join(repo, ".git"),
		HeadSHA:      head,
		Comparison:   PullRequestContext{DestinationSHA: destination},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeFullScope || result.Reason != ReasonPRNoCommonAncestor || result.BaseSHA != "" {
		t.Fatalf("result = %#v", result)
	}
}

func TestResolvePullRequestWithCrissCrossHistoryWidening(t *testing.T) {
	repo := newRevisionRepo(t)
	root := commitRevision(t, repo, "root")
	left := commitTreeWithParents(t, repo, "left", root)
	right := commitTreeWithParents(t, repo, "right", root)
	head := commitTreeWithParents(t, repo, "head", left, right)
	destination := commitTreeWithParents(t, repo, "destination", right, left)

	result, err := NewResolver(nil).Resolve(t.Context(), Request{
		RepositoryID: "repo-1",
		GitDir:       filepath.Join(repo, ".git"),
		HeadSHA:      head,
		Comparison:   PullRequestContext{DestinationSHA: destination},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeFullScope || result.Reason != ReasonPRAmbiguousMergeBase || result.BaseSHA != "" {
		t.Fatalf("result = %#v", result)
	}
}

func TestResolveProtectedCompleteHistoryNonAncestorUsesFullScope(t *testing.T) {
	repo := newRevisionRepo(t)
	release := commitRevision(t, repo, "released")
	if err := runGitTest(repo, "checkout", "-q", "--orphan", "rewritten"); err != nil {
		t.Fatal(err)
	}
	if err := runGitTest(repo, "rm", "-q", "-r", "--cached", "."); err != nil {
		t.Fatal(err)
	}
	head := commitRevision(t, repo, "rewritten head")

	result, err := NewResolver(nil).Resolve(t.Context(), protectedRequest(repo, head, release, nil))
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeFullScope || result.Reason != ReasonProtectedNotAncestor || result.BaseSHA != "" {
		t.Fatalf("result = %#v", result)
	}
}

func TestResolveProtectedReleaseEqualToHeadIsUsable(t *testing.T) {
	repo := newRevisionRepo(t)
	head := commitRevision(t, repo, "released and current")

	result, err := NewResolver(nil).Resolve(t.Context(), protectedRequest(repo, head, head, nil))
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeUsableBase || result.BaseSHA != head || result.Reason != ReasonProtectedReleaseAncestor {
		t.Fatalf("result = %#v", result)
	}
}

func TestResolveMalformedMergeBaseOutputFailsClosed(t *testing.T) {
	repo := newRevisionRepo(t)
	base := commitRevision(t, repo, "base")
	head := commitRevision(t, repo, "head")
	runner := &malformedMergeBaseRunner{delegate: ExecGitRunner{}}

	result, err := NewResolver(runner).Resolve(t.Context(), Request{
		RepositoryID: "repo-1",
		GitDir:       filepath.Join(repo, ".git"),
		HeadSHA:      head,
		Comparison:   PullRequestContext{DestinationSHA: base},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeFullScope || result.Reason != ReasonPRInvalidBaseline || result.BaseSHA != "" {
		t.Fatalf("result = %#v", result)
	}
}

func TestResolveProtectedGraphFailureUsesFullScopeInvalidBaseline(t *testing.T) {
	repo := newRevisionRepo(t)
	release := commitRevision(t, repo, "released")
	head := commitRevision(t, repo, "head")
	runner := &ancestryFailureRunner{delegate: ExecGitRunner{}}

	result, err := NewResolver(runner).Resolve(t.Context(), protectedRequest(repo, head, release, nil))
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeFullScope || result.Reason != ReasonProtectedInvalidBaseline || result.BaseSHA != "" {
		t.Fatalf("result = %#v", result)
	}
}

func TestResolveUnreadableHeadAfterHistoryRecoveryFailsClosed(t *testing.T) {
	source := newRevisionRepo(t)
	release := commitRevision(t, source, "released")
	_ = commitRevision(t, source, "failed run")
	head := commitRevision(t, source, "head")
	target := filepath.Join(t.TempDir(), "checkout")
	if err := runGitTest(source, "branch", "main"); err != nil {
		t.Fatal(err)
	}
	if err := runGitTest(filepath.Dir(target), "clone", "--no-local", "--depth=1", source, target); err != nil {
		t.Fatal(err)
	}
	runner := &headDisappearsAfterFetchRunner{delegate: ExecGitRunner{}, head: head}
	result, err := NewResolver(runner).Resolve(t.Context(), protectedRequest(target, head, release, &HistorySource{Location: source}))
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeFailed || result.Reason != ReasonHeadUnreadable || result.BaseSHA != "" {
		t.Fatalf("result = %#v", result)
	}
}

func TestResolveProtectedEvidenceWideningReasonsAreDistinct(t *testing.T) {
	repo := newRevisionRepo(t)
	head := commitRevision(t, repo, "head")
	release := commitRevision(t, repo, "release")
	base := func(evidence ReleaseEvidence) ResolutionResult {
		t.Helper()
		result, err := NewResolver(nil).Resolve(t.Context(), Request{
			RepositoryID: "repo-1",
			GitDir:       filepath.Join(repo, ".git"),
			HeadSHA:      head,
			Comparison: ProtectedBranchContext{
				Ref:             "refs/heads/main",
				ConfigurationID: "config-a",
				ReleaseEvidence: evidence,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	available := func(repository, ref, configuration string) ReleaseEvidence {
		return ReleaseEvidence{
			Status: ReleaseEvidenceAvailable,
			Snapshot: &ReleaseSnapshot{
				ReleaseID:       "release-1",
				RepositoryID:    repository,
				Ref:             ref,
				ConfigurationID: configuration,
				CommitSHA:       release,
				Authoritative:   true,
				Successful:      true,
			},
		}
	}

	cases := []struct {
		name   string
		event  ReleaseEvidence
		reason SelectionReason
	}{
		{name: "missing", event: ReleaseEvidence{Status: ReleaseEvidenceMissing}, reason: ReasonProtectedBaselineMissing},
		{name: "unavailable", event: ReleaseEvidence{Status: ReleaseEvidenceUnavailable, Reason: "ledger unavailable"}, reason: ReasonProtectedBaselineUnavailable},
		{name: "wrong repository", event: available("other", "refs/heads/main", "config-a"), reason: ReasonProtectedRepositoryMismatch},
		{name: "wrong ref", event: available("repo-1", "refs/heads/release", "config-a"), reason: ReasonProtectedRefMismatch},
		{name: "changed configuration", event: available("repo-1", "refs/heads/main", "config-b"), reason: ReasonProtectedConfigChanged},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			result := base(test.event)
			if result.Outcome != OutcomeFullScope || result.Reason != test.reason || result.BaseSHA != "" {
				t.Fatalf("result = %#v", result)
			}
		})
	}
}

func TestResolveUnreadableHeadFailsWithoutAUsableBase(t *testing.T) {
	repo := newRevisionRepo(t)
	commitRevision(t, repo, "present")

	result, err := NewResolver(nil).Resolve(t.Context(), Request{
		RepositoryID: "repo-1",
		GitDir:       filepath.Join(repo, ".git"),
		HeadSHA:      strings.Repeat("a", 40),
		Comparison:   PullRequestContext{DestinationSHA: strings.Repeat("b", 40)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeFailed || result.BaseSHA != "" || result.Reason != ReasonHeadUnreadable {
		t.Fatalf("result = %#v", result)
	}
}

func TestResolveProtectedFirstReleaseRequiresFullScope(t *testing.T) {
	repo := newRevisionRepo(t)
	head := commitRevision(t, repo, "first")

	result, err := NewResolver(nil).Resolve(t.Context(), Request{
		RepositoryID: "repo-1",
		GitDir:       filepath.Join(repo, ".git"),
		HeadSHA:      head,
		Comparison: ProtectedBranchContext{
			Ref:             "refs/heads/main",
			ConfigurationID: "config-a",
			ReleaseEvidence: ReleaseEvidence{Status: ReleaseEvidenceFirst},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeFullScope || result.HeadSHA != head || result.BaseSHA != "" || result.Reason != ReasonProtectedFirstRelease {
		t.Fatalf("result = %#v", result)
	}
}

func TestResolveProtectedShallowHistoryRecoversPinnedRelease(t *testing.T) {
	source := newRevisionRepo(t)
	release := commitRevision(t, source, "released")
	_ = commitRevision(t, source, "failed run")
	head := commitRevision(t, source, "head")
	target := filepath.Join(t.TempDir(), "checkout")
	if err := runGitTest(source, "branch", "main"); err != nil {
		t.Fatal(err)
	}
	if err := runGitTest(filepath.Dir(target), "clone", "--no-local", "--depth=1", source, target); err != nil {
		t.Fatal(err)
	}
	refsBefore, err := runGitOutputTest(target, "for-each-ref", "--format=%(refname)=%(objectname)")
	if err != nil {
		t.Fatal(err)
	}
	statusBefore, err := runGitOutputTest(target, "status", "--porcelain")
	if err != nil {
		t.Fatal(err)
	}

	result, err := NewResolver(nil).Resolve(t.Context(), Request{
		RepositoryID: "repo-1",
		GitDir:       filepath.Join(target, ".git"),
		HeadSHA:      head,
		HistorySource: &HistorySource{
			Location: source,
		},
		Comparison: ProtectedBranchContext{
			Ref:             "refs/heads/main",
			ConfigurationID: "config-a",
			ReleaseEvidence: ReleaseEvidence{
				Status: ReleaseEvidenceAvailable,
				Snapshot: &ReleaseSnapshot{
					ReleaseID:       "release-1",
					RepositoryID:    "repo-1",
					Ref:             "refs/heads/main",
					ConfigurationID: "config-a",
					CommitSHA:       release,
					Authoritative:   true,
					Successful:      true,
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeUsableBase || result.BaseSHA != release || result.Reason != ReasonProtectedReleaseAncestor {
		t.Fatalf("result = %#v", result)
	}
	if result.Fetch.Attempts == 0 || result.Fetch.Termination != FetchCompleted {
		t.Fatalf("fetch = %#v", result.Fetch)
	}
	refsAfter, err := runGitOutputTest(target, "for-each-ref", "--format=%(refname)=%(objectname)")
	if err != nil {
		t.Fatal(err)
	}
	statusAfter, err := runGitOutputTest(target, "status", "--porcelain")
	if err != nil {
		t.Fatal(err)
	}
	if refsAfter != refsBefore || statusAfter != statusBefore {
		t.Fatalf("fetch changed caller state: refs %q -> %q, status %q -> %q", refsBefore, refsAfter, statusBefore, statusAfter)
	}
}

func TestResolveProtectedShallowEqualReleaseIsUsable(t *testing.T) {
	source := newRevisionRepo(t)
	head := commitRevision(t, source, "released and current")
	target := filepath.Join(t.TempDir(), "checkout")
	if err := runGitTest(filepath.Dir(target), "clone", "--no-local", "--depth=1", source, target); err != nil {
		t.Fatal(err)
	}

	result, err := NewResolver(nil).Resolve(t.Context(), protectedRequest(target, head, head, nil))
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeUsableBase || result.BaseSHA != head || result.Reason != ReasonProtectedReleaseAncestor || result.Fetch.Attempts != 0 {
		t.Fatalf("result = %#v", result)
	}
}

func TestResolveProtectedShallowReachableReleaseIsUsable(t *testing.T) {
	source := newRevisionRepo(t)
	release := commitRevision(t, source, "released")
	head := commitRevision(t, source, "current")
	target := filepath.Join(t.TempDir(), "checkout")
	if err := runGitTest(filepath.Dir(target), "clone", "--no-local", "--depth=2", source, target); err != nil {
		t.Fatal(err)
	}

	result, err := NewResolver(nil).Resolve(t.Context(), protectedRequest(target, head, release, nil))
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeUsableBase || result.BaseSHA != release || result.Reason != ReasonProtectedReleaseAncestor || result.Fetch.Attempts != 0 {
		t.Fatalf("result = %#v", result)
	}
}

func TestResolvePRIgnoresUnrelatedShallowBoundary(t *testing.T) {
	repo := newRevisionRepo(t)
	destination := commitRevision(t, repo, "destination")
	head := commitRevision(t, repo, "head")
	unrelated := commitRevision(t, repo, "unrelated shallow boundary")
	shallowPath := filepath.Join(repo, ".git", "shallow")
	if err := os.WriteFile(shallowPath, []byte(unrelated+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	result, err := NewResolver(nil).Resolve(t.Context(), Request{
		RepositoryID: "repo-1",
		GitDir:       filepath.Join(repo, ".git"),
		HeadSHA:      head,
		Comparison:   PullRequestContext{DestinationSHA: destination},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeUsableBase || result.BaseSHA != destination || result.Reason != ReasonPRMergeBase || result.Fetch.Attempts != 0 {
		t.Fatalf("result = %#v", result)
	}
}

func TestResolveHistoryPolicyAllowsOneRoundWithDefaultDepth(t *testing.T) {
	source := newRevisionRepo(t)
	release := commitRevision(t, source, "released")
	_ = commitRevision(t, source, "failed run")
	head := commitRevision(t, source, "head")
	target := filepath.Join(t.TempDir(), "checkout")
	if err := runGitTest(source, "branch", "main"); err != nil {
		t.Fatal(err)
	}
	if err := runGitTest(filepath.Dir(target), "clone", "--no-local", "--depth=1", source, target); err != nil {
		t.Fatal(err)
	}
	request := protectedRequest(target, head, release, &HistorySource{Location: source})
	request.Policy = HistoryPolicy{MaxRounds: 1}
	result, err := NewResolver(nil).Resolve(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeUsableBase || result.BaseSHA != release || result.Fetch.Attempts != 1 || len(result.Fetch.Depths) != 1 || result.Fetch.Depths[0] != 32 {
		t.Fatalf("result = %#v", result)
	}
}

func TestIsAncestorAcceptsKnownAppleTemporaryWarning(t *testing.T) {
	runner := staticCommandRunner{result: CommandResult{
		ExitCode: 0,
		Stderr:   []byte("warning: unable to access '/var/folders/xx/T/git-temp': Operation not permitted\n"),
	}}
	got, err := (Resolver{Runner: runner}).isAncestor(t.Context(), "/approved/git", strings.Repeat("a", 40), strings.Repeat("b", 40))
	if err != nil || !got {
		t.Fatalf("isAncestor() = %v, %v; want true without error", got, err)
	}
}

func TestExecGitRunnerKillsDescendantProcessTreeOnCancellation(t *testing.T) {
	root := t.TempDir()
	gitBinary := filepath.Join(root, "git-helper")
	script := "#!/bin/sh\n(sleep 30) &\nwait\n"
	if err := os.WriteFile(gitBinary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	result := (ExecGitRunner{GitBinary: gitBinary}).Run(ctx, root, []string{"version"})
	if !errors.Is(result.Err, context.DeadlineExceeded) {
		t.Fatalf("result error = %v, want deadline exceeded", result.Err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("cancellation took %s; descendant process likely survived", elapsed)
	}
}

func TestRecoveryDeadlineDuringProofFallsBackToFullScope(t *testing.T) {
	source := newRevisionRepo(t)
	release := commitRevision(t, source, "released")
	head := commitRevision(t, source, "head")
	target := filepath.Join(t.TempDir(), "checkout")
	if err := runGitTest(filepath.Dir(target), "clone", "--no-local", "--depth=1", source, target); err != nil {
		t.Fatal(err)
	}
	request := protectedRequest(target, head, release, &HistorySource{Location: source})
	request.Policy = HistoryPolicy{MaxRounds: 1, Depths: []int{1}, RecoveryTimeout: 500 * time.Millisecond, MaxScratchBytes: 64 * 1024 * 1024}
	runner := &proofDeadlineRunner{delegate: ExecGitRunner{}}
	resolver := NewResolver(runner)
	format := objectFormat{name: "sha1", length: 40}
	proof, metadata := resolver.recoverHistory(t.Context(), request, request.Policy, *request.HistorySource, []string{head, release}, format, func(ctx context.Context, recoveryRequest Request) (proofResult, error) {
		<-ctx.Done()
		return proofResult{headVerified: true}, ctx.Err()
	})
	if proof.outcome != OutcomeFullScope || proof.reason != ReasonHistoryBudgetExhausted || metadata.Termination != FetchDeadline || !proof.headVerified {
		t.Fatalf("proof = %#v, metadata = %#v", proof, metadata)
	}
}

func TestExternalRecoveryRequiresApprovedProtocolAndScratchCap(t *testing.T) {
	source := newRevisionRepo(t)
	release := commitRevision(t, source, "released")
	head := commitRevision(t, source, "head")
	target := filepath.Join(t.TempDir(), "checkout")
	if err := runGitTest(filepath.Dir(target), "clone", "--no-local", "--depth=1", source, target); err != nil {
		t.Fatal(err)
	}
	request := protectedRequest(target, head, release, &HistorySource{Location: "https://example.invalid/repository"})
	result, err := NewResolver(nil).Resolve(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeFullScope || result.Reason != ReasonHistoryUnavailable || result.Fetch.Attempts != 0 {
		t.Fatalf("unapproved source result = %#v", result)
	}

	request.HistorySource = &HistorySource{Location: source}
	request.Policy = HistoryPolicy{MaxRounds: 1, Depths: []int{32}, MaxScratchBytes: 1}
	result, err = NewResolver(nil).Resolve(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeFullScope || result.Reason != ReasonHistoryUnavailable || result.Fetch.Termination != FetchUnavailable {
		t.Fatalf("scratch cap result = %#v", result)
	}
}

func TestRecoveryStorageCapStopsTransferAndCleansScratch(t *testing.T) {
	source := newRevisionRepo(t)
	release := commitRevision(t, source, "released")
	head := commitRevision(t, source, "head")
	target := filepath.Join(t.TempDir(), "checkout")
	if err := runGitTest(filepath.Dir(target), "clone", "--no-local", "--depth=1", source, target); err != nil {
		t.Fatal(err)
	}
	scratchRoot := filepath.Join(t.TempDir(), "scratch")
	if err := os.Mkdir(scratchRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	runner := &oversizedFetchRunner{delegate: ExecGitRunner{}, planned: 1 << 20}
	request := protectedRequest(target, head, release, &HistorySource{Location: source})
	request.Policy = HistoryPolicy{
		MaxRounds:       1,
		Depths:          []int{1},
		MaxScratchBytes: 4 * 1024,
		ScratchRoot:     scratchRoot,
	}
	result, err := NewResolver(runner).Resolve(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeFullScope || result.Reason != ReasonHistoryUnavailable || result.Fetch.Termination != FetchUnavailable {
		t.Fatalf("result = %#v", result)
	}
	if runner.written >= runner.planned {
		t.Fatalf("fetch wrote all %d bytes despite cap; wrote %d", runner.planned, runner.written)
	}
	entries, err := os.ReadDir(scratchRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("scratch entries remain after fallback: %#v", entries)
	}
}

func TestResolveShallowPRPlausibleMergeBaseNeedsProofRecovery(t *testing.T) {
	source := newRevisionRepo(t)
	base := commitRevision(t, source, "common base")
	if err := runGitTest(source, "branch", "destination"); err != nil {
		t.Fatal(err)
	}
	destination := commitRevision(t, source, "destination change")
	if err := runGitTest(source, "checkout", "-q", "-b", "feature", base); err != nil {
		t.Fatal(err)
	}
	head := commitRevision(t, source, "feature change")
	target := filepath.Join(t.TempDir(), "checkout")
	if err := runGitTest(filepath.Dir(target), "clone", "--no-local", source, target); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, ".git", "shallow"), []byte(base+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	plausible, err := runGitOutputTest(target, "merge-base", head, destination)
	if err != nil || strings.TrimSpace(plausible) != base {
		t.Fatalf("local merge base = %q, err=%v; want plausible base %s", plausible, err, base)
	}
	request := Request{
		RepositoryID: "repo-1",
		GitDir:       filepath.Join(target, ".git"),
		HeadSHA:      head,
		Comparison:   PullRequestContext{DestinationSHA: destination},
	}
	result, err := NewResolver(nil).Resolve(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeFullScope || result.Reason != ReasonPRHistoryIncomplete || result.BaseSHA != "" {
		t.Fatalf("unrecovered result = %#v", result)
	}

	request.HistorySource = &HistorySource{Location: source}
	result, err = NewResolver(nil).Resolve(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeUsableBase || result.BaseSHA != base || result.Reason != ReasonPRMergeBase || result.Fetch.Attempts == 0 {
		t.Fatalf("recovered result = %#v", result)
	}
}

func TestResolveProtectedShallowHistoryWithoutSourcePreservesIncompleteBaseline(t *testing.T) {
	source := newRevisionRepo(t)
	release := commitRevision(t, source, "released")
	_ = commitRevision(t, source, "failed run")
	head := commitRevision(t, source, "head")
	target := filepath.Join(t.TempDir(), "checkout")
	if err := runGitTest(source, "branch", "main"); err != nil {
		t.Fatal(err)
	}
	if err := runGitTest(filepath.Dir(target), "clone", "--no-local", "--depth=1", source, target); err != nil {
		t.Fatal(err)
	}

	result, err := NewResolver(nil).Resolve(t.Context(), protectedRequest(target, head, release, nil))
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeFullScope || result.Reason != ReasonProtectedHistoryIncomplete || result.BaseSHA != "" || result.Fetch.Attempts != 0 {
		t.Fatalf("result = %#v", result)
	}
}

func TestResolveProtectedShallowHistoryExhaustsBoundedFetchBudget(t *testing.T) {
	source := newRevisionRepo(t)
	release := commitRevision(t, source, "released")
	for index := 0; index < 5; index++ {
		commitRevision(t, source, "failed run "+string(rune('a'+index)))
	}
	head := commitRevision(t, source, "head")
	target := filepath.Join(t.TempDir(), "checkout")
	if err := runGitTest(source, "branch", "main"); err != nil {
		t.Fatal(err)
	}
	if err := runGitTest(filepath.Dir(target), "clone", "--no-local", "--depth=1", source, target); err != nil {
		t.Fatal(err)
	}

	request := protectedRequest(target, head, release, &HistorySource{Location: source})
	request.Policy = HistoryPolicy{MaxRounds: 2, Depths: []int{1, 2}}
	result, err := NewResolver(nil).Resolve(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeFullScope || result.Reason != ReasonProtectedHistoryIncomplete || result.Fetch.Attempts != 2 || result.Fetch.Termination != FetchBudgetExhausted {
		t.Fatalf("result = %#v", result)
	}
	if strings.Join(intStrings(result.Fetch.Depths), ",") != "1,2" {
		t.Fatalf("fetch depths = %#v", result.Fetch.Depths)
	}
}

func TestResolveProtectedShallowHistoryRecordsUnavailableSource(t *testing.T) {
	source := newRevisionRepo(t)
	release := commitRevision(t, source, "released")
	head := commitRevision(t, source, "head")
	target := filepath.Join(t.TempDir(), "checkout")
	if err := runGitTest(source, "branch", "main"); err != nil {
		t.Fatal(err)
	}
	if err := runGitTest(filepath.Dir(target), "clone", "--no-local", "--depth=1", source, target); err != nil {
		t.Fatal(err)
	}

	request := protectedRequest(target, head, release, &HistorySource{Location: filepath.Join(t.TempDir(), "missing")})
	result, err := NewResolver(nil).Resolve(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeFullScope || result.Reason != ReasonHistoryUnavailable || result.Fetch.Attempts != 1 || result.Fetch.Termination != FetchUnavailable {
		t.Fatalf("result = %#v", result)
	}
}

func TestResolveProtectedHistoryStopsOnCallerCancellationDuringFetch(t *testing.T) {
	source := newRevisionRepo(t)
	release := commitRevision(t, source, "released")
	head := commitRevision(t, source, "head")
	target := filepath.Join(t.TempDir(), "checkout")
	if err := runGitTest(source, "branch", "main"); err != nil {
		t.Fatal(err)
	}
	if err := runGitTest(filepath.Dir(target), "clone", "--no-local", "--depth=1", source, target); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	runner := cancelOnFetchRunner{delegate: ExecGitRunner{}, cancel: cancel}
	result, err := NewResolver(&runner).Resolve(ctx, protectedRequest(target, head, release, &HistorySource{Location: source}))
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeCanceled || result.Reason != ReasonCanceled || result.Fetch.Attempts != 1 || result.Fetch.Termination != FetchCanceled || runner.fetches != 1 {
		t.Fatalf("result = %#v, runner = %#v", result, runner)
	}
}

func TestGitTestHelpersIgnoreInheritedRepositoryEnvironment(t *testing.T) {
	repo := newRevisionRepo(t)
	_ = commitRevision(t, repo, "repo")
	other := newRevisionRepo(t)
	_ = commitRevision(t, other, "other")
	repoGitDir := filepath.Join(repo, ".git")
	otherGitDir := filepath.Join(other, ".git")
	otherRefs := gitDirOutputForTest(t, otherGitDir, "for-each-ref")
	otherConfig := gitDirOutputForTest(t, otherGitDir, "config", "--local", "--list")
	otherIndex, err := os.ReadFile(filepath.Join(otherGitDir, "index"))
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("GIT_DIR", otherGitDir)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(otherGitDir, "index"))

	head := commitRevision(t, repo, "inherited environment")
	if got := strings.TrimSpace(gitDirOutputForTest(t, repoGitDir, "rev-parse", "HEAD")); got != head {
		t.Fatalf("repository HEAD = %q, want helper commit %q", got, head)
	}
	if got := gitDirOutputForTest(t, otherGitDir, "for-each-ref"); got != otherRefs {
		t.Fatalf("other repository refs changed:\nbefore:\n%s\nafter:\n%s", otherRefs, got)
	}
	if got := gitDirOutputForTest(t, otherGitDir, "config", "--local", "--list"); got != otherConfig {
		t.Fatalf("other repository config changed:\nbefore:\n%s\nafter:\n%s", otherConfig, got)
	}
	gotIndex, err := os.ReadFile(filepath.Join(otherGitDir, "index"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotIndex, otherIndex) {
		t.Fatal("other repository index changed")
	}
}

func gitDirOutputForTest(t *testing.T, gitDir string, args ...string) string {
	t.Helper()
	command := exec.Command("git", append([]string{"--git-dir=" + gitDir}, args...)...)
	output, err := command.Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(output)
}

func newRevisionRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	if err := runGitTest(repo, "init", "-q"); err != nil {
		t.Fatal(err)
	}
	if err := runGitTest(repo, "config", "user.name", "Keystone Test"); err != nil {
		t.Fatal(err)
	}
	if err := runGitTest(repo, "config", "user.email", "keystone-test@example.invalid"); err != nil {
		t.Fatal(err)
	}
	return repo
}

func commitRevision(t *testing.T, repo, message string) string {
	t.Helper()
	path := filepath.Join(repo, "history.txt")
	contents, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	contents = append(contents, []byte(message+"\n")...)
	if err := os.WriteFile(path, contents, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runGitTest(repo, "add", "history.txt"); err != nil {
		t.Fatal(err)
	}
	if err := runGitTest(repo, "commit", "-q", "-m", message); err != nil {
		t.Fatal(err)
	}
	output, err := runGitOutputTest(repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(output)
}

func commitTreeWithParents(t *testing.T, repo, message string, parents ...string) string {
	t.Helper()
	tree, err := runGitOutputTest(repo, "write-tree")
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"commit-tree", strings.TrimSpace(tree)}
	for _, parent := range parents {
		args = append(args, "-p", parent)
	}
	args = append(args, "-m", message)
	commit, err := runGitOutputTest(repo, args...)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(commit)
}

func protectedRequest(target, head, release string, source *HistorySource) Request {
	return Request{
		RepositoryID:  "repo-1",
		GitDir:        filepath.Join(target, ".git"),
		HeadSHA:       head,
		HistorySource: source,
		Comparison: ProtectedBranchContext{
			Ref:             "refs/heads/main",
			ConfigurationID: "config-a",
			ReleaseEvidence: ReleaseEvidence{
				Status: ReleaseEvidenceAvailable,
				Snapshot: &ReleaseSnapshot{
					ReleaseID:       "release-1",
					RepositoryID:    "repo-1",
					Ref:             "refs/heads/main",
					ConfigurationID: "config-a",
					CommitSHA:       release,
					Authoritative:   true,
					Successful:      true,
				},
			},
		},
	}
}

type cancelOnFetchRunner struct {
	delegate GitRunner
	cancel   context.CancelFunc
	fetches  int
}

type recordingGitRunner struct {
	delegate GitRunner
	commands [][]string
}

type staticCommandRunner struct {
	result CommandResult
}

func (r staticCommandRunner) Run(context.Context, string, []string) CommandResult {
	return r.result
}

type proofDeadlineRunner struct {
	delegate GitRunner
}

type oversizedFetchRunner struct {
	delegate GitRunner
	planned  int64
	written  int64
}

func (r *oversizedFetchRunner) Run(ctx context.Context, gitDir string, args []string) CommandResult {
	if !containsGitCommand(args, "fetch") {
		return r.delegate.Run(ctx, gitDir, args)
	}
	file, err := os.OpenFile(filepath.Join(gitDir, "oversized.pack"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return CommandResult{ExitCode: -1, Err: err}
	}
	defer file.Close()
	chunk := bytes.Repeat([]byte{0x5a}, 1024)
	for r.written < r.planned {
		select {
		case <-ctx.Done():
			return CommandResult{ExitCode: -1, Err: ctx.Err()}
		default:
		}
		if _, err := file.Write(chunk); err != nil {
			return CommandResult{ExitCode: -1, Err: err}
		}
		r.written += int64(len(chunk))
		time.Sleep(time.Millisecond)
	}
	return CommandResult{ExitCode: 0}
}

func (r *proofDeadlineRunner) Run(ctx context.Context, gitDir string, args []string) CommandResult {
	return r.delegate.Run(ctx, gitDir, args)
}

type malformedMergeBaseRunner struct {
	delegate GitRunner
}

type ancestryFailureRunner struct {
	delegate GitRunner
}

func (r *ancestryFailureRunner) Run(ctx context.Context, gitDir string, args []string) CommandResult {
	if len(args) > 1 && args[0] == "merge-base" && args[1] == "--is-ancestor" {
		return CommandResult{ExitCode: 2, Err: errors.New("graph failure"), Stderr: []byte("malformed graph\n")}
	}
	return r.delegate.Run(ctx, gitDir, args)
}

func (r *malformedMergeBaseRunner) Run(ctx context.Context, gitDir string, args []string) CommandResult {
	if len(args) > 1 && args[0] == "merge-base" && args[1] == "--all" {
		return CommandResult{Stdout: []byte("not-an-object-id\n"), ExitCode: 0}
	}
	return r.delegate.Run(ctx, gitDir, args)
}

type headDisappearsAfterFetchRunner struct {
	delegate GitRunner
	head     string
	fetched  bool
}

func (r *headDisappearsAfterFetchRunner) Run(ctx context.Context, gitDir string, args []string) CommandResult {
	if containsGitCommand(args, "fetch") {
		result := r.delegate.Run(ctx, gitDir, args)
		r.fetched = true
		return result
	}
	if r.fetched && len(args) == 3 && args[0] == "cat-file" && args[1] == "-t" && args[2] == r.head {
		return CommandResult{ExitCode: 128, Err: errors.New("missing object")}
	}
	return r.delegate.Run(ctx, gitDir, args)
}

func (r *recordingGitRunner) Run(ctx context.Context, gitDir string, args []string) CommandResult {
	r.commands = append(r.commands, append([]string(nil), args...))
	return r.delegate.Run(ctx, gitDir, args)
}

func (r *cancelOnFetchRunner) Run(ctx context.Context, gitDir string, args []string) CommandResult {
	if containsGitCommand(args, "fetch") {
		r.fetches++
		r.cancel()
		return CommandResult{ExitCode: -1, Err: context.Canceled}
	}
	return r.delegate.Run(ctx, gitDir, args)
}

func containsGitCommand(args []string, command string) bool {
	for _, arg := range args {
		if arg == command {
			return true
		}
	}
	return false
}

func intStrings(values []int) []string {
	result := make([]string, len(values))
	for index, value := range values {
		result[index] = strconv.Itoa(value)
	}
	return result
}

func runGitTest(repo string, args ...string) error {
	command := exec.Command("git", append([]string{"-C", repo}, args...)...)
	command.Env = gitTestEnvironment()
	return command.Run()
}

func runGitOutputTest(repo string, args ...string) (string, error) {
	command := exec.Command("git", append([]string{"-C", repo}, args...)...)
	command.Env = gitTestEnvironment()
	var output bytes.Buffer
	command.Stdout = &output
	err := command.Run()
	return output.String(), err
}

// gitTestEnvironment drops inherited GIT_* variables, such as GIT_DIR and
// GIT_INDEX_FILE from a Git hook, so fixture commands cannot act on the
// repository that launched the test.
func gitTestEnvironment() []string {
	inherited := os.Environ()
	environment := make([]string, 0, len(inherited)+2)
	for _, entry := range inherited {
		if !strings.HasPrefix(entry, "GIT_") {
			environment = append(environment, entry)
		}
	}
	return append(environment, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
}
