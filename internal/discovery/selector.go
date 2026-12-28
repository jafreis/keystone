package discovery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/jafreis/keystone/internal/config"
)

// SelectLimits bounds each stage of a selection run. Shutdown applies to the
// Bazel server cleanup that runs after the others, even when the caller has
// canceled the run.
type SelectLimits struct {
	Checkout           time.Duration
	ScopeQuery         time.Duration
	TargetDeterminator time.Duration
	Shutdown           time.Duration
}

// DefaultSelectLimits returns the proposed limits. They can be tuned later.
func DefaultSelectLimits() SelectLimits {
	return SelectLimits{
		Checkout:           5 * time.Minute,
		ScopeQuery:         10 * time.Minute,
		TargetDeterminator: 30 * time.Minute,
		Shutdown:           30 * time.Second,
	}
}

// SelectRequest is one pull-request selection. The repository directory is
// read only to find Git's common directory. Everything else happens in scratch
// storage below ScratchParent, which is removed before Select returns.
type SelectRequest struct {
	RepositoryID           string
	RepositoryDir          string
	HeadSHA                string
	DestinationSHA         string
	HistorySource          *HistorySource
	Policy                 HistoryPolicy
	BazelPath              string
	TargetDeterminatorPath string
	ScratchParent          string
	Toolchain              Toolchain
	Limits                 SelectLimits
	// Resolved, when set, runs after the revisions are resolved and before any
	// tool runs. The CLI uses it to write the required stderr line.
	Resolved func(ResolutionResult)
	// FullScopeDiagnostic, when set, reports a sanitized diagnostic for a successful
	// full-scope selection that has one. The manifest carries only the reason.
	FullScopeDiagnostic func(reason SelectionReason, diagnostic string)

	// Warning, when set, reports a sanitized cleanup failure. The manifest is still
	// valid, so a cleanup failure never changes the result.
	Warning func(message string)
	// gitRunner, when set, replaces the Git process runner. Tests use it to stall a
	// step and check that it has a deadline.
	gitRunner GitRunner
}

// Select resolves the head and base, runs the pinned tools in a disposable
// checkout and returns a manifest. Expected full-scope and fallback outcomes
// return a manifest with a reason. Unreadable heads, unavailable tools, invalid
// configuration and unresolvable scopes return an error and no manifest.
// Caller cancellation returns an error that wraps the context error.
func Select(ctx context.Context, req SelectRequest) (result Manifest, err error) {
	if ctx == nil {
		return Manifest{}, errors.New("selection context is nil")
	}
	// Registered first, so it runs after every cleanup below. Bazel shutdown can
	// outlast the selection, and a cancel that arrives during it must still leave
	// no manifest.
	defer func() {
		if err == nil && ctx.Err() != nil {
			result, err = Manifest{}, canceledError(ctx.Err())
		}
	}()
	if err := validateSelectRequest(req); err != nil {
		return Manifest{}, err
	}
	limits := req.Limits
	if limits == (SelectLimits{}) {
		limits = DefaultSelectLimits()
	}
	if err := ctx.Err(); err != nil {
		return Manifest{}, canceledError(err)
	}
	layout, err := newScratchLayout(req.ScratchParent)
	if err != nil {
		return Manifest{}, err
	}
	warn := func(err error) {
		if req.Warning != nil {
			req.Warning("cleanup failed: " + sanitizeDiagnostic(err.Error()))
		}
	}
	defer func() {
		if err := removeReadOnlyTree(layout.Root); err != nil {
			warn(err)
		}
	}()

	var environment bazelEnvironment
	bazelStarted := false
	// Registered after the scratch removal, so it runs first. Shutdown must reach
	// the Bazel server before its output root is deleted, and it runs on every
	// path that started Bazel, including caller cancellation.
	defer func() {
		if bazelStarted {
			if err := shutdownBazel(context.WithoutCancel(ctx), environment, limits.Shutdown); err != nil {
				warn(err)
			}
		}
	}()

	commonContext, cancelCommon := context.WithTimeout(ctx, limits.Checkout)
	commonDirectory, err := commonGitDirectory(commonContext, req.RepositoryDir, layout)
	cancelCommon()
	if err != nil {
		return Manifest{}, cancelOr(ctx, err, "repository is not readable")
	}
	var runner GitRunner = ExecGitRunner{TempDir: layout.Temp}
	if req.gitRunner != nil {
		runner = req.gitRunner
	}
	resolver := Resolver{Runner: runner}
	policy := req.Policy
	policy.ScratchRoot = layout.Root
	resolveContext, cancelResolve := context.WithTimeout(ctx, limits.Checkout)
	resolution, err := resolver.Resolve(resolveContext, Request{
		RepositoryID:  req.RepositoryID,
		GitDir:        commonDirectory,
		HeadSHA:       req.HeadSHA,
		Comparison:    PullRequestContext{DestinationSHA: req.DestinationSHA},
		HistorySource: req.HistorySource,
		Policy:        policy,
	})
	cancelResolve()
	if err != nil {
		return Manifest{}, cancelOr(ctx, err, "revision resolution failed")
	}
	if resolution.Outcome == OutcomeCanceled {
		return Manifest{}, cancelOr(ctx, errors.New("revision resolution stopped"), "revision resolution")
	}
	if resolution.Outcome == OutcomeFailed {
		return Manifest{}, fmt.Errorf("discovery failed: %s: %s", resolution.Reason, resolution.Diagnostic)
	}
	if req.Resolved != nil {
		req.Resolved(resolution)
	}

	toolEnv := toolEnvironment(layout.Home, layout.Temp)
	bazelIdentity, err := verifyTool(ctx, req.BazelPath, req.Toolchain.Bazel, toolEnv)
	if err != nil {
		return Manifest{}, cancelOr(ctx, err, "tool verification failed")
	}
	targetIdentity, err := verifyTool(ctx, req.TargetDeterminatorPath, req.Toolchain.TargetDeterminator, toolEnv)
	if err != nil {
		return Manifest{}, cancelOr(ctx, err, "tool verification failed")
	}

	checkoutContext, cancelCheckout := context.WithTimeout(ctx, limits.Checkout)
	co, err := resolver.prepareCheckout(checkoutContext, checkoutRequest{
		SourceGitDir:  commonDirectory,
		HeadSHA:       req.HeadSHA,
		HistorySource: req.HistorySource,
		Layout:        layout,
		Policy:        policy,
	})
	cancelCheckout()
	if err != nil {
		return Manifest{}, cancelOr(ctx, err, "head checkout failed")
	}

	cfg, err := config.LoadDiscoveryConfig(co.layout.Checkout)
	if err != nil {
		return Manifest{}, cancelOr(ctx, err, "head configuration is invalid")
	}
	if cfg.Bazel.Version != req.Toolchain.Bazel.Version {
		return Manifest{}, fmt.Errorf("head configuration uses Bazel %s, but the pinned toolchain is %s", cfg.Bazel.Version, req.Toolchain.Bazel.Version)
	}
	configData, err := os.ReadFile(filepath.Join(co.layout.Checkout, "keystone.yaml"))
	if err != nil {
		return Manifest{}, fmt.Errorf("head configuration is unreadable: %w", err)
	}
	configSum := sha256.Sum256(configData)

	environment = bazelEnvironment{
		Binary:        req.BazelPath,
		Workspace:     filepath.Join(co.layout.Checkout, filepath.FromSlash(cfg.WorkspaceRoot)),
		OutputRoot:    layout.BazelRoot,
		Env:           toolEnv,
		Platform:      cfg.Bazel.Platform,
		AnalysisFlags: cfg.Bazel.AnalysisFlags,
	}
	bazelStarted = true
	scopeLabels, scopeSet, err := compatibleScope(ctx, environment, cfg.Discovery.Scope, limits.ScopeQuery)
	if err != nil {
		return Manifest{}, cancelOr(ctx, err, "scope resolution failed")
	}

	mode, reason, diagnostic := "full", resolution.Reason, resolution.Diagnostic
	selected := scopeLabels
	var baseSHA *string
	if resolution.Outcome == OutcomeUsableBase {
		base := resolution.BaseSHA
		baseSHA = &base
		fallback, labels, err := resolver.decideAffected(ctx, decision{
			checkout:    co,
			base:        base,
			environment: environment,
			scope:       cfg.Discovery.Scope,
			scopeLabels: scopeSet,
			targetPath:  req.TargetDeterminatorPath,
			timeout:     limits.TargetDeterminator,
			baseTimeout: limits.Checkout,
		})
		if err != nil {
			return Manifest{}, canceledOr(ctx, err)
		}
		if fallback.reason == "" {
			mode, reason, selected = "affected", resolution.Reason, labels
		} else {
			reason, diagnostic = fallback.reason, fallback.diagnostic
		}
	}

	manifest := Manifest{
		APIVersion:   manifestAPIVersion,
		Kind:         manifestKind,
		RepositoryID: req.RepositoryID,
		Comparison:   "pull_request",
		HeadSHA:      req.HeadSHA,
		BaseSHA:      baseSHA,
		Baseline: Baseline{
			Outcome: string(resolution.Outcome),
			Reason:  string(resolution.Reason),
		},
		Configuration: ConfigurationRecord{
			SHA256:        hex.EncodeToString(configSum[:]),
			WorkspaceRoot: cfg.WorkspaceRoot,
			Platform:      cfg.Bazel.Platform,
			AnalysisFlags: nonNilStrings(cfg.Bazel.AnalysisFlags),
			Scope:         cfg.Discovery.Scope,
		},
		Tools: ToolsRecord{
			Bazel:              ToolRecord{Version: bazelIdentity.Version, SHA256: bazelIdentity.SHA256},
			TargetDeterminator: ToolRecord{Version: targetIdentity.Version, SHA256: targetIdentity.SHA256},
		},
		Selection: SelectionRecord{
			Mode:       mode,
			Reason:     string(reason),
			ScopeCount: len(scopeLabels),
			Labels:     sortedLabels(nonNilStrings(selected)),
		},
	}
	if err := manifest.Validate(); err != nil {
		return Manifest{}, fmt.Errorf("discovery produced an invalid manifest: %w", err)
	}
	if mode == "full" && diagnostic != "" && req.FullScopeDiagnostic != nil {
		req.FullScopeDiagnostic(reason, diagnostic)
	}
	return manifest, nil
}

// decision carries the inputs to the affected-or-fallback choice. It is a
// struct so the call stays readable as the number of inputs grows.
type decision struct {
	checkout    checkout
	base        string
	environment bazelEnvironment
	scope       string
	scopeLabels map[string]struct{}
	targetPath  string
	timeout     time.Duration
	// baseTimeout bounds the base preparation, which runs before comparison.
	baseTimeout time.Duration
}

// fallbackOutcome is a full-scope reason with a sanitized diagnostic for the
// operator. The diagnostic never reaches the manifest. An empty reason means
// Target Determinator produced the affected labels.
type fallbackOutcome struct {
	reason     SelectionReason
	diagnostic string
}

// prepareBase makes the base available and checks the inputs that must match
// before comparing. It runs under its own deadline, so a stalled fetch or tree
// read becomes a fallback instead of a hang. Only caller cancellation is an error.
func (r Resolver) prepareBase(ctx context.Context, d decision) (fallbackOutcome, error) {
	baseContext, cancel := context.WithTimeout(ctx, d.baseTimeout)
	defer cancel()
	fail := func(reason SelectionReason, err error) (fallbackOutcome, error) {
		if ctx.Err() != nil {
			return fallbackOutcome{}, ctx.Err()
		}
		return fallbackOutcome{reason: reason, diagnostic: sanitizeDiagnostic(err.Error())}, nil
	}
	if err := r.ensureBaseCommit(baseContext, d.checkout, d.base); err != nil {
		return fail(ReasonBaseUnavailable, err)
	}
	headConfig, err := r.treeEntry(baseContext, d.checkout, d.checkout.headSHA, "keystone.yaml")
	if err != nil {
		return fail(ReasonBaseUnavailable, err)
	}
	baseConfig, err := r.treeEntry(baseContext, d.checkout, d.base, "keystone.yaml")
	if err != nil {
		return fail(ReasonBaseUnavailable, err)
	}
	if baseConfig == "" {
		return fallbackOutcome{reason: ReasonConfigurationChanged, diagnostic: "keystone.yaml is absent at the base"}, nil
	}
	if baseConfig != headConfig {
		return fallbackOutcome{reason: ReasonConfigurationChanged, diagnostic: "keystone.yaml differs between base and head"}, nil
	}
	for _, revision := range []string{d.base, d.checkout.headSHA} {
		entry, err := r.treeEntry(baseContext, d.checkout, revision, ".gitmodules")
		if err != nil {
			return fail(ReasonBaseUnavailable, err)
		}
		if entry != "" {
			return fallbackOutcome{reason: ReasonSubmodulesUnsupported, diagnostic: ".gitmodules is present at the base or head"}, nil
		}
	}
	if err := r.resetCheckout(baseContext, d.checkout); err != nil {
		return fail(ReasonComparisonFailed, err)
	}
	return fallbackOutcome{}, nil
}

// decideAffected returns a fallback outcome, or the affected labels when Target
// Determinator succeeded. Only caller cancellation is an error.
func (r Resolver) decideAffected(ctx context.Context, d decision) (fallbackOutcome, []string, error) {
	fallback, err := r.prepareBase(ctx, d)
	if err != nil || fallback.reason != "" {
		return fallback, nil, err
	}
	result, err := r.runComparison(ctx, d.checkout, comparisonSpec{
		TargetDeterminator: d.targetPath,
		Environment:        d.environment,
		WorkingDirectory:   d.environment.Workspace,
		Scope:              d.scope,
		BaseSHA:            d.base,
		Timeout:            d.timeout,
		ScopeLabels:        d.scopeLabels,
	})
	if err != nil {
		return fallbackOutcome{}, nil, err
	}
	if result.Reason != "" {
		return fallbackOutcome{reason: result.Reason, diagnostic: result.Diagnostic}, nil, nil
	}
	return fallbackOutcome{}, result.Labels, nil
}

func validateSelectRequest(req SelectRequest) error {
	if err := ValidateRepositoryID(req.RepositoryID); err != nil {
		return err
	}
	if req.RepositoryDir == "" {
		return errors.New("repository directory is required")
	}
	if !validFullObjectID(req.HeadSHA) || !validFullObjectID(req.DestinationSHA) {
		return errors.New("head and destination must be full lowercase object IDs")
	}
	if !filepath.IsAbs(req.BazelPath) || !filepath.IsAbs(req.TargetDeterminatorPath) {
		return errors.New("tool paths must be absolute")
	}
	return nil
}

// commonGitDirectory returns Git's common directory, which holds the objects and
// shallow metadata for a linked worktree as well as for the main worktree. It
// runs read-only in the caller's repository.
func commonGitDirectory(ctx context.Context, repository string, layout scratchLayout) (string, error) {
	result := runProcess(ctx, processSpec{
		Binary:    "git",
		Args:      []string{"rev-parse", "--path-format=absolute", "--git-common-dir"},
		Dir:       repository,
		Env:       restrictedGitEnvironment(layout.Temp),
		MaxStdout: 4096,
		MaxStderr: 4096,
	})
	if result.Err != nil || result.ExitCode != 0 || result.OutputTruncated {
		return "", commandFailure(result, "repository directory")
	}
	line, err := singleLine(result.Stdout)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(line) {
		return "", errors.New("Git common directory is not absolute")
	}
	return filepath.Clean(line), nil
}

func canceledError(err error) error {
	if err == nil {
		err = context.Canceled
	}
	return fmt.Errorf("discovery canceled: %w", err)
}

// cancelOr reports the caller's cancellation when it caused err. Otherwise it
// reports the failed stage with a sanitized diagnostic.
func cancelOr(ctx context.Context, err error, stage string) error {
	if ctx.Err() != nil {
		return canceledError(ctx.Err())
	}
	return fmt.Errorf("discovery failed: %s: %s", stage, sanitizeDiagnostic(err.Error()))
}

func canceledOr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return canceledError(ctx.Err())
	}
	return fmt.Errorf("discovery failed: %s", sanitizeDiagnostic(err.Error()))
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}
