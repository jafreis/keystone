package discovery

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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

func runGitTest(repo string, args ...string) error {
	command := exec.Command("git", append([]string{"-C", repo}, args...)...)
	command.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	return command.Run()
}

func runGitOutputTest(repo string, args ...string) (string, error) {
	command := exec.Command("git", append([]string{"-C", repo}, args...)...)
	command.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	var output bytes.Buffer
	command.Stdout = &output
	err := command.Run()
	return output.String(), err
}
