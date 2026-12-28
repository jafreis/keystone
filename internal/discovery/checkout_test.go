package discovery

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func checkoutTestLayout(t *testing.T) scratchLayout {
	t.Helper()
	layout, err := newScratchLayout(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = removeReadOnlyTree(layout.Root) })
	return layout
}

func checkoutTestRequest(t *testing.T, source, head string, history *HistorySource) checkoutRequest {
	t.Helper()
	return checkoutRequest{
		SourceGitDir:  source,
		HeadSHA:       head,
		HistorySource: history,
		Layout:        checkoutTestLayout(t),
		Policy:        mustDefaultPolicy(t),
	}
}

func mustDefaultPolicy(t *testing.T) HistoryPolicy {
	t.Helper()
	policy, err := defaultHistoryPolicy(HistoryPolicy{})
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

func TestCheckoutIsDetachedCleanAndAtHead(t *testing.T) {
	repo := newRevisionRepo(t)
	commitRevision(t, repo, "base")
	head := commitRevision(t, repo, "head")
	request := checkoutTestRequest(t, filepath.Join(repo, ".git"), head, nil)

	co, err := (Resolver{}).prepareCheckout(t.Context(), request)
	if err != nil {
		t.Fatalf("prepareCheckout() error = %v", err)
	}
	if err := (Resolver{}).checkHead(t.Context(), co); err != nil {
		t.Fatalf("checkHead() error = %v", err)
	}
	// commitRevision appends one line per commit, so the head tree holds both.
	contents, err := os.ReadFile(filepath.Join(co.layout.Checkout, "history.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != "base\nhead\n" {
		t.Fatalf("checkout history = %q, want head contents", contents)
	}
	status, err := runGitOutputTest(co.layout.Checkout, "--git-dir="+co.gitDir, "status", "--porcelain")
	if err != nil || status != "" {
		t.Fatalf("checkout status = %q, err = %v; want clean", status, err)
	}
}

func TestCheckoutLeavesSourceGitDirAndDirtyWorktreeUnchanged(t *testing.T) {
	repo := newRevisionRepo(t)
	commitRevision(t, repo, "base")
	head := commitRevision(t, repo, "head")
	// Dirty the source: unstaged edit, staged edit and an untracked file.
	if err := os.WriteFile(filepath.Join(repo, "history.txt"), []byte("local edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "untracked.txt"), []byte("scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := treeFingerprint(t, repo)
	request := checkoutTestRequest(t, filepath.Join(repo, ".git"), head, nil)

	if _, err := (Resolver{}).prepareCheckout(t.Context(), request); err != nil {
		t.Fatalf("prepareCheckout() error = %v", err)
	}
	if after := treeFingerprint(t, repo); after != before {
		t.Fatal("source repository or worktree changed during checkout")
	}
}

func treeFingerprint(t *testing.T, root string) string {
	t.Helper()
	hash := sha256.New()
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		hash.Write([]byte(path + "\x00" + info.Mode().String() + "\x00"))
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			hash.Write(data)
		}
		hash.Write([]byte{'\n'})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func TestCheckoutUsesLinkedWorktreeCommonDirectory(t *testing.T) {
	repo := newRevisionRepo(t)
	commitRevision(t, repo, "base")
	head := commitRevision(t, repo, "head")
	linked := filepath.Join(t.TempDir(), "linked")
	if err := runGitTest(repo, "worktree", "add", "--detach", linked, head); err != nil {
		t.Fatal(err)
	}
	common, err := runGitOutputTest(linked, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		t.Fatal(err)
	}
	request := checkoutTestRequest(t, strings.TrimSpace(common), head, nil)
	co, err := (Resolver{}).prepareCheckout(t.Context(), request)
	if err != nil {
		t.Fatalf("prepareCheckout() from common directory error = %v", err)
	}
	if err := (Resolver{}).checkHead(t.Context(), co); err != nil {
		t.Fatal(err)
	}
}

func TestCheckoutSupportsSHA256Sources(t *testing.T) {
	repo := t.TempDir()
	if err := runGitTest(repo, "init", "-q", "--object-format=sha256"); err != nil {
		t.Skipf("Git cannot create SHA-256 repositories here: %v", err)
	}
	if err := runGitTest(repo, "config", "user.name", "Keystone Test"); err != nil {
		t.Fatal(err)
	}
	if err := runGitTest(repo, "config", "user.email", "keystone-test@example.invalid"); err != nil {
		t.Fatal(err)
	}
	head := commitRevision(t, repo, "sha256 head")
	if len(head) != 64 {
		t.Fatalf("fixture head = %q, want a SHA-256 object ID", head)
	}
	co, err := (Resolver{}).prepareCheckout(t.Context(), checkoutTestRequest(t, filepath.Join(repo, ".git"), head, nil))
	if err != nil {
		t.Fatalf("prepareCheckout() error = %v", err)
	}
	if co.format.name != "sha256" {
		t.Fatalf("object format = %q", co.format.name)
	}
}

func TestCheckoutRecoversMissingHeadFromHistorySource(t *testing.T) {
	remote := newRevisionRepo(t)
	commitRevision(t, remote, "base")
	head := commitRevision(t, remote, "head")

	// The local source has the same history only through a different commit, so
	// the pinned head is absent from its object database.
	local := newRevisionRepo(t)
	commitRevision(t, local, "local")
	request := checkoutTestRequest(t, filepath.Join(local, ".git"), head, &HistorySource{Location: filepath.Join(remote, ".git")})

	co, err := (Resolver{}).prepareCheckout(t.Context(), request)
	if err != nil {
		t.Fatalf("prepareCheckout() error = %v", err)
	}
	if err := (Resolver{}).checkHead(t.Context(), co); err != nil {
		t.Fatalf("checkHead() error = %v", err)
	}
}

func TestCheckoutFailsWhenHeadIsUnavailable(t *testing.T) {
	local := newRevisionRepo(t)
	commitRevision(t, local, "local")
	missing := strings.Repeat("a", 40)
	if _, err := (Resolver{}).prepareCheckout(t.Context(), checkoutTestRequest(t, filepath.Join(local, ".git"), missing, nil)); err == nil {
		t.Fatal("prepareCheckout() succeeded for a head that no source provides")
	}
}

func TestCheckoutBaseFetchFailureIsReportedWithoutFailingHead(t *testing.T) {
	repo := newRevisionRepo(t)
	commitRevision(t, repo, "base")
	head := commitRevision(t, repo, "head")
	missingBase := strings.Repeat("b", 40)
	co, err := (Resolver{}).prepareCheckout(t.Context(), checkoutTestRequest(t, filepath.Join(repo, ".git"), head, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := (Resolver{}).ensureBaseCommit(t.Context(), co, missingBase); err == nil {
		t.Fatal("ensureBaseCommit() succeeded for an absent base without a history source")
	}
	if err := (Resolver{}).checkHead(t.Context(), co); err != nil {
		t.Fatalf("head checkout changed after base failure: %v", err)
	}
}

func TestRemoveReadOnlyScratchTreeDeletesEverything(t *testing.T) {
	root := t.TempDir()
	scratch := filepath.Join(root, "scratch")
	nested := filepath.Join(scratch, "output", "external")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "file"), []byte("x"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(nested, 0o555); err != nil {
		t.Fatal(err)
	}
	if err := removeReadOnlyTree(scratch); err != nil {
		t.Fatalf("removeReadOnlyTree() error = %v", err)
	}
	if _, err := os.Stat(scratch); !os.IsNotExist(err) {
		t.Fatalf("scratch still exists: %v", err)
	}
}

func TestRemoveReadOnlyScratchTreeRefusesEmptyPath(t *testing.T) {
	if err := removeReadOnlyTree(""); err == nil {
		t.Fatal("removeReadOnlyTree(\"\") succeeded")
	}
}
