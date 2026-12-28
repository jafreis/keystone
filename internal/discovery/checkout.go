package discovery

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// checkoutFetchDepth is the shallow depth for a commit recovered from a history
// source. Target Determinator needs only the tree of each revision.
const checkoutFetchDepth = 1

// scratchLayout is the disposable state for one discovery run. Everything the
// run writes lives under Root, and the caller removes Root on every exit path.
type scratchLayout struct {
	Root      string
	Checkout  string
	Home      string
	Temp      string
	BazelRoot string
}

// newScratchLayout creates a fresh scratch root below parent. An empty parent
// selects the system temporary directory.
func newScratchLayout(parent string) (scratchLayout, error) {
	if parent == "" {
		parent = os.TempDir()
	}
	absolute, err := filepath.Abs(parent)
	if err != nil {
		return scratchLayout{}, err
	}
	root, err := os.MkdirTemp(absolute, "keystone-discovery-")
	if err != nil {
		return scratchLayout{}, fmt.Errorf("scratch storage is unavailable: %w", err)
	}
	layout := scratchLayout{
		Root:      root,
		Checkout:  filepath.Join(root, "checkout"),
		Home:      filepath.Join(root, "home"),
		Temp:      filepath.Join(root, "tmp"),
		BazelRoot: filepath.Join(root, "bazel"),
	}
	for _, directory := range []string{layout.Checkout, layout.Home, layout.Temp, layout.BazelRoot} {
		if err := os.Mkdir(directory, 0o700); err != nil {
			_ = removeReadOnlyTree(root)
			return scratchLayout{}, err
		}
	}
	return layout, nil
}

// removeReadOnlyTree deletes root. Bazel's output base contains read-only
// directories, so each directory is made writable before its children are read.
func removeReadOnlyTree(root string) error {
	if root == "" || root == string(filepath.Separator) {
		return errors.New("refusing to remove an empty or root scratch path")
	}
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil
	})
	return os.RemoveAll(root)
}

// checkout is a scratch repository with its own refs, index and configuration.
// Its objects are borrowed from the source repository through alternates, so
// the source is only read, never written.
type checkout struct {
	layout  scratchLayout
	gitDir  string
	format  objectFormat
	headSHA string
	source  *HistorySource
	policy  HistoryPolicy
}

type checkoutRequest struct {
	SourceGitDir  string
	HeadSHA       string
	HistorySource *HistorySource
	Layout        scratchLayout
	Policy        HistoryPolicy
}

// prepareCheckout creates a detached, clean scratch checkout at the pinned head.
// A missing head is fetched from the history source when one is configured.
// Failure here means the head is unreadable, so discovery cannot proceed.
func (r Resolver) prepareCheckout(ctx context.Context, req checkoutRequest) (checkout, error) {
	r = r.withCheckoutRunner(req.Layout.Temp)
	policy, err := defaultHistoryPolicy(req.Policy)
	if err != nil {
		return checkout{}, err
	}
	format, err := r.readObjectFormat(ctx, req.SourceGitDir)
	if err != nil {
		return checkout{}, err
	}
	if !validObjectID(req.HeadSHA, format.length) {
		return checkout{}, errors.New("head is not a full object ID")
	}
	objects, err := r.gitPath(ctx, req.SourceGitDir, "objects")
	if err != nil {
		return checkout{}, err
	}
	objects, err = filepath.Abs(objects)
	if err != nil {
		return checkout{}, err
	}
	if strings.ContainsAny(objects, "\r\n") {
		return checkout{}, errors.New("object directory path contains a line break")
	}
	if err := r.initScratchRepository(ctx, req.Layout, format); err != nil {
		return checkout{}, err
	}
	gitDir := filepath.Join(req.Layout.Checkout, ".git")
	alternates := filepath.Join(gitDir, "objects", "info", "alternates")
	if err := os.WriteFile(alternates, []byte(objects+"\n"), 0o600); err != nil {
		return checkout{}, err
	}
	if err := r.copyShallowMetadata(ctx, req.SourceGitDir, gitDir); err != nil {
		return checkout{}, err
	}
	co := checkout{
		layout:  req.Layout,
		gitDir:  gitDir,
		format:  format,
		headSHA: req.HeadSHA,
		source:  req.HistorySource,
		policy:  policy,
	}
	if err := r.ensureCommit(ctx, co, req.HeadSHA); err != nil {
		return checkout{}, fmt.Errorf("head is unavailable: %w", err)
	}
	if err := r.resetCheckout(ctx, co); err != nil {
		return checkout{}, err
	}
	return co, nil
}

// ensureBaseCommit makes base available in the scratch repository. A failure
// is reported separately from head failure, because it only widens selection.
func (r Resolver) ensureBaseCommit(ctx context.Context, co checkout, base string) error {
	if !validObjectID(base, co.format.length) {
		return errors.New("base is not a full object ID")
	}
	if err := r.ensureCommit(ctx, co, base); err != nil {
		return fmt.Errorf("base is unavailable: %w", err)
	}
	return nil
}

// checkHead reports whether HEAD is still detached at the pinned head. Target
// Determinator moves HEAD, so this is checked after every run.
func (r Resolver) checkHead(ctx context.Context, co checkout) error {
	symbolic := r.gitRunner().Run(ctx, co.gitDir, []string{"rev-parse", "--symbolic-full-name", "HEAD"})
	if symbolic.Err != nil || symbolic.ExitCode != 0 || symbolic.OutputTruncated {
		return commandFailure(symbolic, "head check")
	}
	if strings.TrimSpace(string(symbolic.Stdout)) != "HEAD" {
		return errors.New("checkout is not detached")
	}
	verified := r.gitRunner().Run(ctx, co.gitDir, []string{"rev-parse", "--verify", "HEAD"})
	if verified.Err != nil || verified.ExitCode != 0 || verified.OutputTruncated {
		return commandFailure(verified, "head check")
	}
	current, err := singleLine(verified.Stdout)
	if err != nil {
		return err
	}
	if current != co.headSHA {
		return errors.New("head is not restored to the pinned revision")
	}
	return nil
}

// resetCheckout returns the worktree to the pinned head and removes untracked
// and ignored files. Bazel can leave its workspace symlinks behind after the
// scope query, so this runs before Target Determinator, which treats a dirty
// checkout as a reason to create a worktree in the scratch HOME.
func (r Resolver) resetCheckout(ctx context.Context, co checkout) error {
	if _, err := r.runWorktreeGit(ctx, co, "checkout", "checkout", "--quiet", "--force", "--detach", co.headSHA); err != nil {
		return err
	}
	if _, err := r.runWorktreeGit(ctx, co, "clean", "clean", "-ffdx", "--quiet"); err != nil {
		return err
	}
	status, err := r.runWorktreeGit(ctx, co, "status", "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return err
	}
	if len(status.Stdout) != 0 {
		return errors.New("checkout is not clean after reset")
	}
	return nil
}

// treeEntry returns the Git tree entry for path at rev, or "" when the path is
// absent. Equal output means the same mode, type and object.
func (r Resolver) treeEntry(ctx context.Context, co checkout, rev, path string) (string, error) {
	result := r.gitRunner().Run(ctx, co.gitDir, []string{"ls-tree", rev, "--", path})
	if result.Err != nil || result.ExitCode != 0 || result.OutputTruncated {
		return "", commandFailure(result, "tree lookup")
	}
	return strings.TrimSuffix(string(result.Stdout), "\n"), nil
}

func (r Resolver) ensureCommit(ctx context.Context, co checkout, id string) error {
	present, err := r.verifyCommit(ctx, co.gitDir, id)
	if err != nil {
		return err
	}
	if present {
		return nil
	}
	if co.source == nil {
		return errors.New("commit is absent and no history source is configured")
	}
	if err := r.fetchHistory(ctx, Request{GitDir: co.gitDir, Policy: co.policy}, *co.source, []string{id}, checkoutFetchDepth); err != nil {
		return err
	}
	present, err = r.verifyCommit(ctx, co.gitDir, id)
	if err != nil {
		return err
	}
	if !present {
		return errors.New("commit is still absent after the history fetch")
	}
	return nil
}

func (r Resolver) initScratchRepository(ctx context.Context, layout scratchLayout, format objectFormat) error {
	binary := "git"
	if runner, ok := r.gitRunner().(ExecGitRunner); ok && runner.GitBinary != "" {
		binary = runner.GitBinary
	}
	result := runProcess(ctx, processSpec{
		Binary: binary,
		Args:   []string{"init", "--quiet", "--object-format=" + format.name, layout.Checkout},
		Env:    restrictedGitEnvironment(layout.Temp),
	})
	if result.Err != nil || result.ExitCode != 0 || result.OutputTruncated {
		return commandFailure(result, "scratch repository")
	}
	return nil
}

// runWorktreeGit runs a command that changes the scratch worktree. Only the
// scratch Git directory and worktree are named here, never the source.
func (r Resolver) runWorktreeGit(ctx context.Context, co checkout, operation string, args ...string) (CommandResult, error) {
	commandArgs := append([]string{"--work-tree=" + co.layout.Checkout}, args...)
	result := r.gitRunner().Run(ctx, co.gitDir, commandArgs)
	if result.Err != nil || result.ExitCode != 0 || result.OutputTruncated {
		return result, commandFailure(result, operation)
	}
	return result, nil
}

// withCheckoutRunner ensures the runner exists and sends its temporary files to
// the scratch directory. Runners that are not ExecGitRunner are used unchanged.
func (r Resolver) withCheckoutRunner(temp string) Resolver {
	if r.Runner == nil {
		r.Runner = ExecGitRunner{}
	}
	return r.withTempDir(temp)
}
