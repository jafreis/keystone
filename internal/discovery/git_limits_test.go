package discovery

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fastImportLinearHistory adds count commits to refs/heads/main in repo. It
// writes one stream, which is much faster than one commit-tree process per
// commit.
func fastImportLinearHistory(t *testing.T, repo string, count int) {
	t.Helper()
	var stream strings.Builder
	for index := 1; index <= count; index++ {
		fmt.Fprintf(&stream, "commit refs/heads/main\nmark :%d\n", index)
		fmt.Fprintf(&stream, "committer Keystone Test <keystone-test@example.invalid> %d +0000\n", 1700000000+index)
		stream.WriteString("data 6\ncommit\n")
		if index > 1 {
			fmt.Fprintf(&stream, "from :%d\n", index-1)
		}
		stream.WriteString("M 644 inline history.txt\ndata 2\nx\n\n")
	}
	command := exec.Command("git", "-C", repo, "fast-import", "--quiet")
	command.Env = gitTestEnvironment()
	command.Stdin = strings.NewReader(stream.String())
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("fast-import: %v\n%s", err, output)
	}
	if err := runGitTest(repo, "symbolic-ref", "HEAD", "refs/heads/main"); err != nil {
		t.Fatal(err)
	}
}

// TestReachableHistoryCheckHandlesLongShallowHistory covers a shallow clone whose
// reachable history lists more than the default 64 KiB of revision output. The
// listing must not be truncated into a failure, and the boundary must still be
// found.
func TestReachableHistoryCheckHandlesLongShallowHistory(t *testing.T) {
	source := newRevisionRepo(t)
	fastImportLinearHistory(t, source, 2000)
	head, err := runGitOutputTest(source, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	head = strings.TrimSpace(head)
	clone := filepath.Join(t.TempDir(), "clone")
	if output, err := exec.Command("git", "clone", "--quiet", "--no-local", "--depth=1700", "file://"+source, clone).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v\n%s", err, output)
	}
	complete, err := (Resolver{}).reachableHistoryComplete(t.Context(), filepath.Join(clone, ".git"), head, objectFormat{name: "sha1", length: 40})
	if err != nil {
		t.Fatalf("reachableHistoryComplete() error = %v; a long shallow history must not truncate the check", err)
	}
	if complete {
		t.Fatal("reachableHistoryComplete() = true for a shallow clone whose boundary is reachable")
	}
}
